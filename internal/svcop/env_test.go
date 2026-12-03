package svcop

import (
	"context"
	"errors"
	"strings"
	"sync"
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

// TestProbeWithoutChannelReportsControlUnavailable：非 root 且未注入 root-action
// 通道时，can_control 必须为 false 且给出原因与替代路径。
func TestProbeWithoutChannelReportsControlUnavailable(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{output: "systemd 259"},
		HasSystemd: func() bool { return true },
		Root:       func() bool { return false },
	})
	env := ops.Probe(context.Background())
	if !env.Available {
		t.Fatalf("探测成功时 available 应为 true: %+v", env)
	}
	if env.CanControl {
		t.Fatal("非 root 且无通道时 can_control 不得为 true")
	}
	if env.ControlReason == "" || env.ControlHint == "" {
		t.Fatalf("写动作不可用必须给原因与替代路径: %+v", env)
	}
	if !env.HasJournal {
		t.Fatal("journalctl 探测成功时 has_journal 应为 true")
	}
}

// TestProbeWithChannelReportsControlAvailable：注入 root-action 通道后写动作可用，
// 且不需要原因/替代路径（避免前端显示「不可用」）。
func TestProbeWithChannelReportsControlAvailable(t *testing.T) {
	ops := NewService(Options{
		Executor:   &fakeExecutor{output: "systemd 259"},
		HasSystemd: func() bool { return true },
		Root:       func() bool { return false },
		RootAction: func(string, []string) ([]byte, int, error) { return nil, 0, nil },
	})
	env := ops.Probe(context.Background())
	if !env.Available || !env.CanControl {
		t.Fatalf("通道可用时 can_control 应为 true: %+v", env)
	}
	if env.ControlReason != "" || env.ControlHint != "" {
		t.Fatalf("可用时不应带不可用原因: %+v", env)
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

// TestProbeConcurrentSafe 并发探测必须只执行一次且零数据竞争（-race 下验证）。
//
// 判据有两侧：① 所有 goroutine 拿到同一份一致快照（不能有半初始化的 env）；
// ② 探测只真正跑一次——用计数执行器证明 16 个并发调用没有触发 16 次 exec。
// 这条用例锁的是 ADR-0018「Environment 是只读共享状态」的并发前提。
func TestProbeConcurrentSafe(t *testing.T) {
	exec := &countingExecutor{output: "systemd 259"}
	ops := NewService(Options{Executor: exec, HasSystemd: func() bool { return true }})

	const workers = 16
	results := make([]Environment, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			results[slot] = ops.Probe(context.Background())
		}(i)
	}
	wg.Wait()

	for i, env := range results {
		if !env.Available || !env.HasJournal {
			t.Fatalf("第 %d 个并发调用拿到不完整快照: %+v", i, env)
		}
	}
	// systemctl --version + journalctl --version = 2 次；并发不得放大成 2×workers。
	if got := exec.calls(); got != 2 {
		t.Fatalf("探测应只执行一次（2 条探针命令），实际执行 %d 次", got)
	}
}

// countingExecutor 统计 Run 调用次数（并发安全），用于断言探测只跑一次。
type countingExecutor struct {
	mu     sync.Mutex
	n      int
	output string
}

func (c *countingExecutor) Run(context.Context, string, ...string) ([]byte, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return []byte(c.output), nil
}

func (c *countingExecutor) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }

func (c *countingExecutor) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}
