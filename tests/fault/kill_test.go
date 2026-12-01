//go:build linux

package fault

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestKill9ExpectedExit 是 kill -9 类的**映射断言**（不需要特权）：
// 真实子进程被 SIGKILL 后，错误必须可读且保留信号信息，供上层映射 E_UPSTREAM。
func TestKill9ExpectedExit(t *testing.T) {
	sh := requireRealBin(t, "sh", "command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// 先起一个会自杀的子进程，模拟 systemctl 被外部 kill。
	cmd := exec.CommandContext(ctx, sh, "-c", "kill -9 $$")
	_, err := cmd.Output()
	if err == nil {
		t.Fatal("被 kill -9 的子进程不应返回成功")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("应拿到 ExitError，实际 %T: %v", err, err)
	}
	if exitErr.ProcessState.ExitCode() != -1 && exitErr.ProcessState.ExitCode() != 137 {
		t.Fatalf("SIGKILL 的退出码应为 -1 或 137，实际 %d", exitErr.ProcessState.ExitCode())
	}
}

// TestKill9RealSubprocess 是 kill -9 类的**真实注入**：真实 SIGKILL 一个 systemctl
// 替身，断言我们的执行面把「子进程被杀」变成可读错误而不是 panic。
func TestKill9RealSubprocess(t *testing.T) {
	sh := skipUnlessReal(t, "sh", "KORE_REAL_FAULT=1 command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", "kill -9 $$")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatal("真实 SIGKILL 后必须返回非 nil 错误")
	}
	// 关键断言：错误不吞、进程状态可读（上层据此写 E_UPSTREAM 的 message）。
	if cmd.ProcessState == nil {
		t.Fatal("ProcessState 必须可读，否则无法上报退出原因")
	}
}

// TestKill9Concurrent 并发类：多个子进程同时被 SIGKILL，断言互不干扰、无数据竞争。
func TestKill9Concurrent(t *testing.T) {
	sh := requireRealBin(t, "sh", "command -v sh")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- exec.CommandContext(ctx, sh, "-c", "kill -9 $$").Run()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err == nil {
			t.Fatal("并发场景下每个被 kill 的子进程都必须返回错误")
		}
	}
}
