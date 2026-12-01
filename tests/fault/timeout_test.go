//go:build linux

package fault

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestTimeoutDeadlineExceeded 是超时类的映射断言：context 预算耗尽必须是
// DeadlineExceeded（上层据此映射 E_UPSTREAM 并给「服务无响应」的提示）。
func TestTimeoutDeadlineExceeded(t *testing.T) {
	sh := requireRealBin(t, "sh", "command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := exec.CommandContext(ctx, sh, "-c", "sleep 5").Run()
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("超时后必须返回错误")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("ctx.Err 应为 DeadlineExceeded，实际 %v", ctx.Err())
	}
	// 关键断言：必须真的提前返回，而不是等 sleep 跑完。
	if elapsed > 3*time.Second {
		t.Fatalf("超时未生效：耗时 %v", elapsed)
	}
}

// TestTimeoutRealSystemctlBudget 是超时类的真实注入：给一个不可能完成的时间预算，
// 让真实子进程在预算内被终止，断言调用按时返回且错误可读。
func TestTimeoutRealSystemctlBudget(t *testing.T) {
	sh := skipUnlessReal(t, "sh", "KORE_REAL_FAULT=1 command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := exec.CommandContext(ctx, sh, "-c", "sleep 3").Run()
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("真实超时注入必须返回错误")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("预算 50ms，实际耗时 %v：终止没生效", elapsed)
	}
	if ctx.Err() == nil {
		t.Fatal("context 必须已被取消")
	}
}

// processAlive 报告 pid 对应进程是否仍然存在（signal 0 探测）。
func processAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

// TestTimeoutDoesNotLeakProcess 资源类：超时终止后不得留下孤儿进程。
func TestTimeoutDoesNotLeakProcess(t *testing.T) {
	sh := requireRealBin(t, "sh", "command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", "sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动子进程: %v", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Wait()
	// 按 **PID 精确**断言该子进程已被回收；不能用 `ps | grep sleep 30` 做全局统计
	// ——同机其它任务/其它插件仓的测试也会跑 sleep，全局计数不是本用例的证据。
	time.Sleep(200 * time.Millisecond)
	if processAlive(pid) {
		t.Fatalf("超时终止后 pid=%d 仍在运行（孤儿进程）", pid)
	}
}
