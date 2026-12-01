package svcop

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestProbeNoSystemd 无 systemd 时必须 available=false + 非空原因/提示（ADR-0018：
// 禁止返回空列表冒充「没有服务」）。
func TestProbeNoSystemd(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{},
		HasSystemd: func() bool { return false },
	})
	env := ops.Probe(context.Background())
	if env.Available {
		t.Fatal("无 systemd 时 available 必须为 false")
	}
	if env.Reason == "" || env.Hint == "" {
		t.Fatalf("不可用必须有原因与提示: %+v", env)
	}
	if env.CanControl {
		t.Fatal("无 systemd 时 can_control 必须为 false")
	}
}

// TestProbeSystemctlMissing systemd 目录在但 systemctl 不可用时也必须结构化降级。
func TestProbeSystemctlMissing(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{err: errors.New("找不到命令 systemctl")},
		HasSystemd: func() bool { return true },
	})
	env := ops.Probe(context.Background())
	if env.Available {
		t.Fatal("systemctl 不可用时 available 必须为 false")
	}
	if !strings.Contains(env.Reason, "systemctl") {
		t.Fatalf("原因应点名 systemctl: %q", env.Reason)
	}
	if env.Hint == "" {
		t.Fatal("必须有可操作提示")
	}
}

// TestProbeAvailableAlwaysReportsControlUnavailable 是本插件最重要的诚实性断言：
// 即使 systemd 完全可用，can_control 也必须为 false 且给出原因与替代路径。
func TestProbeAvailableAlwaysReportsControlUnavailable(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{output: "systemd 259"},
		HasSystemd: func() bool { return true },
	})
	env := ops.Probe(context.Background())
	if !env.Available {
		t.Fatalf("探测成功时 available 应为 true: %+v", env)
	}
	if env.CanControl {
		t.Fatal("写动作不可用是结构性事实，can_control 不得为 true（否则就是伪成功）")
	}
	if env.ControlReason == "" || env.ControlHint == "" {
		t.Fatalf("写动作不可用必须给原因与替代路径: %+v", env)
	}
	if !env.HasJournal {
		t.Fatal("journalctl 探测成功时 has_journal 应为 true")
	}
}

// TestListUnsupportedWhenNoSystemd 无 systemd 时 List 返回 ErrUnsupported 与 env，
// 绝不是「空列表 + nil 错误」。
func TestListUnsupportedWhenNoSystemd(t *testing.T) {
	ops := NewService(Options{Executor: &fakeExecutor{}, HasSystemd: func() bool { return false }})
	items, env, err := ops.List(context.Background(), "all")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("应返回 ErrUnsupported，实际 %v", err)
	}
	if items != nil {
		t.Fatal("不可用时不得返回条目")
	}
	if env.Available {
		t.Fatal("env 必须如实报告不可用")
	}
}

// TestStatusAndLogsRejectBadUnit 校验各方法都对单元名做同一道白名单校验。
func TestStatusAndLogsRejectBadUnit(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{output: "systemd 259"},
		HasSystemd: func() bool { return true },
	})
	ctx := context.Background()
	if _, _, err := ops.Status(ctx, "*.service"); err == nil {
		t.Fatal("Status 必须拒绝 glob")
	}
	if _, _, _, err := ops.Logs(ctx, "../x", LogOptions{}); err == nil {
		t.Fatal("Logs 必须拒绝路径穿越")
	}
	if _, _, err := ops.Config(ctx, "nginx"); err == nil {
		t.Fatal("Config 必须拒绝缺后缀的名字")
	}
}

// TestLogsLimitAndSince 校验 logs 的行数上限与时间窗白名单。
func TestLogsLimitAndSince(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{output: "systemd 259"},
		HasSystemd: func() bool { return true },
	})
	ctx := context.Background()
	if _, _, _, err := ops.Logs(ctx, "a.service", LogOptions{Limit: maxLogLines + 1}); err == nil {
		t.Fatal("超过行数上限必须报错，不能静默截断")
	}
	if _, _, _, err := ops.Logs(ctx, "a.service", LogOptions{Since: "-9999d"}); err == nil {
		t.Fatal("非法时间窗必须报错，不能拼进命令")
	}
}
