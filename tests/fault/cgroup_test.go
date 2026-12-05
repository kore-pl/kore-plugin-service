//go:build linux

package fault

// cgroup 类真实注入（软限口径）：资源红线是目标，不是斩杀线。
//
// 旧实现用 systemd 用户 scope 施加 MemoryMax=32M 让内核 memcg OOM 杀进程，
// 与「被动被杀在任何情况下都不允许」冲突。现在统一改为 memory.high 软限：
//  1. 在当前进程所属 cgroup 的可写祖先上直接建委派子树（不经 systemd-run），
//     memory.max / memory.swap.max 显式钉在 max——内核没有可执行的斩杀线；
//  2. 启动器先把自身（$$）登记进子树，再把软限设为「当前用量 + 4 MiB」，然后
//     exec python3，保证被测进程从启动起就在软限内；
//  3. 观测到 memory.events.high ≥ 1 后把软限升到 64 MiB（仍无硬限），让分配正常
//     完成；
//  4. 断言 high ≥ 1、oom / oom_kill 恒为 0，进程正常 exit 0（绝不被信号杀），
//     子树无残留 pid。
//
// 依赖 cgroup v2 + 已委派 memory 控制器的祖先；环境不具备时 skip 并打印原因。
// 真实注入仍由 KORE_REAL_FAULT=1 门控。

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pengtang1024/kore-plugin-service/internal/svcop"
)

const (
	// cgroupSoftHeadroom 是软限余量：python 解释器启动就会越过它，必然触发高水位
	// 节流，但 memory.high 不会杀进程。
	cgroupSoftHeadroom = 4 << 20
	// cgroupRelaxedHigh 是观测到高水位后放开到的软限：给分配足够空间正常完成。
	cgroupRelaxedHigh = 64 << 20
)

// TestCgroupMemoryLimit 是 cgroup 类的真实注入（软限口径）：委派子树内先收紧
// memory.high，让 python 的真实驻留内存越过软限触发内核节流，再放开；断言节流
// 真实发生、无任何 OOM 斩杀，且进程正常完成。
func TestCgroupMemoryLimit(t *testing.T) {
	python3 := skipUnlessReal(t, "python3", "KORE_REAL_FAULT=1 command -v python3")
	cgroupDir := createFaultCgroup(t, "service")

	work := t.TempDir()
	launcher := writeSoftLimitLauncher(t, work, cgroupDir, python3)

	cmd := exec.Command(launcher)
	var logs strings.Builder
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动软限探针失败: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// 内核必须先节流（high 事件），而不是直接斩杀。
	events := waitCgroupHigh(t, cgroupDir, 1, 30*time.Second)
	requireProcessAlive(t, cmd.Process.Pid, logs.String())
	// 观测到节流后放宽软限（仍无硬限），让分配正常完成。
	writeMemoryHigh(t, cgroupDir, cgroupRelaxedHigh)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("软限只节流、不应失败：%v；输出=%s", err, logs.String())
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("放宽软限后进程仍未在预算内完成；输出=%s", logs.String())
	}

	// 正常完成：exit 0、非信号退出、分配真正做完。
	if cmd.ProcessState == nil {
		t.Fatal("必须能读到进程状态")
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		t.Fatalf("进程被信号 %v 杀死：违反资源红线；输出=%s", ws.Signal(), logs.String())
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("进程退出码 %d，期望 0；输出=%s", code, logs.String())
	}
	if !strings.Contains(logs.String(), "ALLOC_OK") {
		t.Fatalf("进程未打印 ALLOC_OK（分配未完成）；输出=%s", logs.String())
	}

	// 内核事实：高水位节流真实发生，且没有任何 OOM。
	events = readCgroupEvents(t, cgroupDir)
	if events.High < 1 {
		t.Fatalf("memory.events high=%d，期望 ≥1（软限未触发，用例没有验证到节流）\n%s",
			events.High, events.raw)
	}
	if events.OOM != 0 || events.OOMKill != 0 {
		t.Fatalf("软限期间出现 OOM 事件（违反资源红线）：oom=%d oom_kill=%d\n%s",
			events.OOM, events.OOMKill, events.raw)
	}

	// 硬限必须始终是 max：内核没有斩杀线。
	for _, file := range []string{"memory.max", "memory.swap.max"} {
		got, err := os.ReadFile(filepath.Join(cgroupDir, file))
		if err != nil || strings.TrimSpace(string(got)) != "max" {
			t.Fatalf("%s 未保持 max：got=%q err=%v", file, strings.TrimSpace(string(got)), err)
		}
	}

	if pids := cgroupPids(cgroupDir); len(pids) != 0 {
		t.Fatalf("进程结束后子树仍有残留 pid：%v", pids)
	}
	t.Logf("软限事实：memory.high=%s high=%d（节流次数）oom=%d oom_kill=%d；输出含 ALLOC_OK，子树无残留",
		readSmallFile(filepath.Join(cgroupDir, "memory.high")), events.High, events.OOM, events.OOMKill)
}

// writeSoftLimitLauncher 生成启动器：先把自己登记进委派子树，再把软限设为
// 「当前用量 + 4 MiB」（仅当仍是 max 时），最后 exec python3 跑负载。
func writeSoftLimitLauncher(t *testing.T, dir, cgroupDir, python3 string) string {
	t.Helper()
	payload := writeSoftLimitPayload(t, dir)
	body := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$$" > %s
if [ "$(cat %s)" = "max" ]; then
  cur=$(cat %s)
  echo $((cur + %d)) > %s
fi
exec %s %s
`,
		quoteShPath(filepath.Join(cgroupDir, "cgroup.procs")),
		quoteShPath(filepath.Join(cgroupDir, "memory.high")),
		quoteShPath(filepath.Join(cgroupDir, "memory.current")),
		cgroupSoftHeadroom,
		quoteShPath(filepath.Join(cgroupDir, "memory.high")),
		quoteShPath(python3),
		quoteShPath(payload))
	path := filepath.Join(dir, "soft-limit-launcher.sh")
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("写启动器失败: %v", err)
	}
	return path
}

// writeSoftLimitPayload 生成负载脚本：分配并逐页触碰约 8 MiB（真正常驻），
// 打印 ALLOC_OK 后 sleep 2 秒再正常退出。
func writeSoftLimitPayload(t *testing.T, dir string) string {
	t.Helper()
	body := `import time

size = 8 * 1024 * 1024
buf = bytearray(size)
for offset in range(0, size, 4096):
    buf[offset] = 1
print("ALLOC_OK", flush=True)
time.sleep(2)
`
	path := filepath.Join(dir, "soft-limit-payload.py")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写负载脚本失败: %v", err)
	}
	return path
}

// quoteShPath 把路径单引号转义，嵌入 sh 命令时保持字面量。
func quoteShPath(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// readSmallFile 读取小文本文件并去空白（失败返回空串，仅用于日志）。
func readSmallFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// TestCgroupPidsLimit 是 pids 控制器类真实注入：
// pids.max 不是斩杀线，只会让新的 fork/clone 返回 EAGAIN。这里把插件进程（当前
// 测试进程承载 svcop 生产读路径）移入委派子树，把 pids.max 收到当前任务数，
// 断言生产 List 返回可读的 fork 失败而不是 panic/伪成功；插件进程保持存活；
// 解除限制后同一调用恢复正常。
func TestCgroupPidsLimit(t *testing.T) {
	skipUnlessReal(t, "systemctl", "KORE_REAL_FAULT=1 command -v systemctl")

	cgroupDir := createFaultCgroup(t, "service-pids")
	pidsMax := filepath.Join(cgroupDir, "pids.max")
	currentPath := filepath.Join(cgroupDir, "pids.current")
	if _, err := os.Stat(pidsMax); err != nil {
		t.Skipf("委派子树未启用 pids 控制器（%v），跳过 pids 软限用例", err)
	}

	// 最初所属 cgroup：本用例把自身移入子树，结束时必须移回，清理函数才不会
	// 把测试进程自己当成残留 pid 杀掉。
	original := filepath.Join("/sys/fs/cgroup", selfCgroupPath(t))
	movePidInto(t, cgroupDir, os.Getpid())
	t.Cleanup(func() {
		if err := os.WriteFile(filepath.Join(original, "cgroup.procs"),
			[]byte(strconv.Itoa(os.Getpid())), 0); err != nil {
			t.Logf("移回原 cgroup 失败（残留检查会暴露）: %v", err)
		}
	})

	restore := func() {
		if err := os.WriteFile(pidsMax, []byte("max"), 0); err != nil {
			t.Logf("恢复 pids.max=max 失败: %v", err)
		}
	}
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	svc := svcop.NewService(svcop.Options{})
	if env := svc.Probe(ctx); !env.Available {
		t.Skipf("生产探测判定 systemd 不可用（%s），跳过 pids 软限用例", env.Reason)
	}

	// 收紧到当前任务数：现有线程不受影响，但任何新 fork/clone 都会 EAGAIN。
	rawCurrent, err := os.ReadFile(currentPath)
	if err != nil {
		t.Skipf("读取 pids.current 失败（%v），跳过 pids 软限用例", err)
	}
	limit := strings.TrimSpace(string(rawCurrent))
	if _, err := strconv.Atoi(limit); err != nil {
		t.Skipf("pids.current=%q 不是整数，跳过 pids 软限用例", limit)
	}
	if err := os.WriteFile(pidsMax, []byte(limit), 0); err != nil {
		t.Skipf("写 pids.max=%s 失败（%v），跳过 pids 软限用例", limit, err)
	}

	// 生产读路径真实 fork systemctl：pids.max 已满，fork 必须失败且原因可读。
	_, _, forkErr := svc.List(ctx, "failed")
	if forkErr == nil {
		t.Fatal("pids.max 收紧后生产 List 仍成功，说明没有真实触发 fork 失败")
	}
	if !isForkRefusal(forkErr.Error()) {
		t.Fatalf("fork 失败应返回可读内核原因（EAGAIN/ENOMEM），实际: %v", forkErr)
	}
	t.Logf("pids 软限事实：pids.max=%s；生产 List 返回可读错误: %v", limit, forkErr)

	// 插件进程本身存活，且纯计算路径仍可用。
	if err := syscall.Kill(os.Getpid(), 0); err != nil {
		t.Fatalf("pids 收紧后插件进程应存活，kill(pid,0)=%v", err)
	}
	if _, msg := svcop.ValidateUnitName("nginx.service"); msg != "" {
		t.Fatalf("插件进程存活但纯计算路径异常: %s", msg)
	}

	// 解除限制后同一生产调用必须恢复。
	restore()
	items, env, err := svc.List(ctx, "failed")
	if err != nil {
		t.Fatalf("解除 pids.max 后生产 List 未恢复: %v", err)
	}
	if !env.Available {
		t.Fatal("解除限制后环境快照应仍可用")
	}
	t.Logf("pids 限制解除后生产 List 恢复正常（failed 单元 %d 个）", len(items))
}

// isForkRefusal 识别 pids.max 打满时内核给出的真实 fork 失败原因。
func isForkRefusal(msg string) bool {
	lower := strings.ToLower(msg)
	for _, marker := range []string{"resource temporarily unavailable", "cannot allocate memory", "fork/exec"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
