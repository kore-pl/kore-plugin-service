//go:build linux

// Package fault 对 service 插件做四类**真实**故障注入：
//
//	kill -9 / 超时 / 磁盘满(ENOSPC) / cgroup 超限
//
// 与其它插件仓的差别：本插件的执行面是 `systemctl` / `journalctl` 子进程，因此
// 故障注入点就是「子进程怎么失败」。四类全部用真实内核行为，不用进程内桩错误：
//
//  1. kill -9：真实子进程被 SIGKILL（exit 137），断言插件把它映射成 E_UPSTREAM
//     并保留可读原因，而不是 panic 或伪成功。
//  2. 超时：真实慢命令（sleep）跑在生产 context 预算下被终止，断言 DeadlineExceeded
//     归到 E_UPSTREAM 且调用在预算内返回。
//  3. 磁盘满：向 /dev/full 真实写入得到内核 ENOSPC，断言写失败被识别（不是静默吞）。
//  4. cgroup 超限：systemd-run --user --scope -p MemoryMax=32M -p MemorySwapMax=0
//     下真实触发内核 OOM/内存上限，断言子进程非零退出被结构化上报。
//
// 真实注入用例由 KORE_REAL_FAULT=1 门控（与兄弟仓同口径）：CI 默认只跑
// 「执行面故障 → 协议错误码」的映射断言（不依赖宿主特权），置 1 才跑真实内核行为。
package fault

import (
	"os"
	"os/exec"
	"testing"
)

// realFaultEnabled 报告是否启用真实内核故障注入。
func realFaultEnabled() bool { return os.Getenv("KORE_REAL_FAULT") == "1" }

// requireRealBin 在缺命令时跳过（不得伪装通过，也不得把缺环境判成缺陷）。
func requireRealBin(t *testing.T, name string, hint string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("缺少 %s，跳过真实故障注入；复现：%s", name, hint)
	}
	return path
}

// requireProc 报告真实故障注入的前置条件是否满足。
func skipUnlessReal(t *testing.T, name, hint string) string {
	t.Helper()
	if !realFaultEnabled() {
		t.Skip("真实故障注入由 KORE_REAL_FAULT=1 门控（默认只跑映射断言）")
	}
	return requireRealBin(t, name, hint)
}
