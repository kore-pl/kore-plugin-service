package svcop

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// scriptedExecutor 按 argv[1]（systemctl 子命令）返回不同输出：
// 探测（--version）成功，show 返回预置的单元状态。
type scriptedExecutor struct {
	active  string
	enabled string
	ran     [][]string
}

func (e *scriptedExecutor) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	e.ran = append(e.ran, append([]string{name}, args...))
	if len(args) >= 1 && args[0] == "--version" {
		return []byte("systemd 259"), nil
	}
	if len(args) >= 2 && args[0] == "show" {
		return []byte("ActiveState=" + e.active + "\nUnitFileState=" + e.enabled + "\n"), nil
	}
	return nil, errors.New("未预期的命令：" + name)
}

func (e *scriptedExecutor) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }

// TestControlProtectedUnitRequiresAck：受保护单元缺二次确认时必须先拒绝，且不执行。
func TestControlProtectedUnitRequiresAck(t *testing.T) {
	exec := &scriptedExecutor{active: "active", enabled: "enabled"}
	ops := NewService(Options{Executor: exec, HasSystemd: func() bool { return true },
		Root: func() bool { return true }})
	_, _, err := ops.Control(context.Background(), "stop", "sshd.service", false)
	if !errors.Is(err, ErrConfirmRequired) {
		t.Fatalf("期望 ErrConfirmRequired，实际 %v", err)
	}
	for _, argv := range exec.ran {
		if len(argv) >= 2 && argv[1] == "stop" {
			t.Fatalf("拒绝时不得执行 stop: %v", exec.ran)
		}
	}
}

// TestControlViaChannelAppliesAndVerifies：通道执行成功且回读一致时返回 applied。
func TestControlViaChannelAppliesAndVerifies(t *testing.T) {
	exec := &scriptedExecutor{active: "active", enabled: "enabled"}
	var called string
	var gotArgs []string
	ops := NewService(Options{
		Executor: exec, HasSystemd: func() bool { return true },
		Root: func() bool { return false },
		RootAction: func(actionID string, args []string) ([]byte, int, error) {
			called, gotArgs = actionID, args
			return []byte("ok"), 0, nil
		},
	})
	result, _, err := ops.Control(context.Background(), "start", "nginx.service", true)
	if err != nil {
		t.Fatalf("期望成功，实际 %v", err)
	}
	if !result.Applied || result.ActiveState != "active" {
		t.Fatalf("结果应 applied 且 active: %+v", result)
	}
	if called != "systemctl-start" || len(gotArgs) != 1 || gotArgs[0] != "nginx.service" {
		t.Fatalf("通道调用不符：action=%q args=%v", called, gotArgs)
	}
}

// TestControlReadbackMismatchFails：命令返回成功但回读未生效时报 ErrNotApplied。
func TestControlReadbackMismatchFails(t *testing.T) {
	exec := &scriptedExecutor{active: "inactive", enabled: "disabled"}
	ops := NewService(Options{
		Executor: exec, HasSystemd: func() bool { return true },
		Root: func() bool { return false },
		RootAction: func(string, []string) ([]byte, int, error) {
			return nil, 0, nil
		},
	})
	_, _, err := ops.Control(context.Background(), "start", "demo.service", false)
	if !errors.Is(err, ErrNotApplied) {
		t.Fatalf("期望 ErrNotApplied，实际 %v", err)
	}
}

// TestControlWithoutChannelFails：非 root 且无通道时必须 fail-closed。
func TestControlWithoutChannelFails(t *testing.T) {
	exec := &scriptedExecutor{active: "inactive", enabled: "disabled"}
	ops := NewService(Options{Executor: exec, HasSystemd: func() bool { return true },
		Root: func() bool { return false }})
	_, _, err := ops.Control(context.Background(), "start", "demo.service", false)
	if !errors.Is(err, ErrNoChannel) {
		t.Fatalf("期望 ErrNoChannel，实际 %v", err)
	}
}

// TestControlRejectsBadUnit：非法单元名在执行前即拒绝（不依赖下游）。
func TestControlRejectsBadUnit(t *testing.T) {
	exec := &scriptedExecutor{active: "active", enabled: "enabled"}
	ops := NewService(Options{Executor: exec, HasSystemd: func() bool { return true },
		Root: func() bool { return true }})
	_, _, err := ops.Control(context.Background(), "start", "../etc/passwd", false)
	if err == nil || !strings.Contains(err.Error(), "服务名不合法") {
		t.Fatalf("非法单元名应被拒绝，实际 %v", err)
	}
}
