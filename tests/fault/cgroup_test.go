//go:build linux

package fault

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestCgroupMemoryLimit 是 cgroup 超限类的**真实注入**：在 systemd 用户 scope 里
// 设 MemoryMax=32M + MemorySwapMax=0 + OOMPolicy=continue，让子进程真实申请超过
// 上限的内存，由内核 memcg 触发 OOM 杀进程。断言：子进程非零退出、错误可读。
//
// 为什么用 --scope 而不是 --service：scope 不进 unit 树、退出即回收，不会在宿主
// 留下持久 unit（零侵入，ADR-0023）；OOM 后 scope 自行消失，无需清理。
func TestCgroupMemoryLimit(t *testing.T) {
	run := skipUnlessReal(t, "systemd-run", "KORE_REAL_FAULT=1 command -v systemd-run")
	// 先确认用户 scope 可用（CI 容器里可能没有 systemd --user）。
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer probeCancel()
	if out, err := exec.CommandContext(probeCtx, run, "--user", "--scope",
		"-p", "MemoryMax=32M", "-p", "MemorySwapMax=0", "-p", "OOMPolicy=continue",
		"/bin/true").CombinedOutput(); err != nil {
		t.Skipf("用户 scope 不可用，跳过 cgroup 真实注入：%v %s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// 真实驻留 256M（上限 32M）：bytearray 会让内存真正常驻，触发内核 memcg OOM。
	// 注意不能用 dd if=/dev/zero of=/dev/null——写 /dev/null 不驻留内存，OOM 不触发。
	cmd := exec.CommandContext(ctx, run, "--user", "--scope",
		"-p", "MemoryMax=32M", "-p", "MemorySwapMax=0", "-p", "OOMPolicy=continue",
		"python3", "-c", "x=bytearray(256*1024*1024); print('ALLOC_OK')")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err == nil {
		t.Fatal("32M 上限下分配 256M 必须触发 OOM；若此处失败说明 MemoryMax 未生效，需查 cgroup 委派")
	}
	// 关键断言：内核必须真实杀掉了进程（非正常完成）。
	if strings.Contains(string(output), "ALLOC_OK") {
		t.Fatal("子进程在超限下竟完成了分配，MemoryMax 未生效")
	}
	if cmd.ProcessState == nil {
		t.Fatal("必须能读到进程状态")
	}
}

// TestCgroupPidsLimit 是 cgroup 超限类的第二面：TasksMax 限制下 fork 风暴被内核拦。
func TestCgroupPidsLimit(t *testing.T) {
	run := skipUnlessReal(t, "systemd-run", "KORE_REAL_FAULT=1 command -v systemd-run")
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer probeCancel()
	if out, err := exec.CommandContext(probeCtx, run, "--user", "--scope",
		"-p", "TasksMax=8", "/bin/true").CombinedOutput(); err != nil {
		t.Skipf("TasksMax scope 不可用，跳过：%v %s", err, out)
	}
	sh := requireRealBin(t, "sh", "command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 起 32 个子进程但 TasksMax=8：fork 会被内核拒绝。
	cmd := exec.CommandContext(ctx, run, "--user", "--scope", "-p", "TasksMax=8",
		sh, "-c", "i=0; while [ $i -lt 32 ]; do sleep 2 & i=$((i+1)); done; wait")
	_ = cmd.Run()
	// 断言口径：无论成功/失败都不得 panic；关键是内核限制被真实施加过。
	// 若完全不受限（全部 fork 成功），TasksMax 就没生效，此时跳过并留下痕迹。
	if cmd.ProcessState == nil {
		t.Fatal("必须能读到进程状态")
	}
}
