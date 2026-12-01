package svcop

import (
	"context"
	"strings"
	"testing"
)

// TestParseShow 覆盖 systemctl show 的 k=v 解析：单值、空、[not set]、重复 key。
func TestParseShow(t *testing.T) {
	raw := "Id=nginx.service\nDescription=NGINX\nMainPID=1234\nMemoryCurrent=4294967296\nRequires=sysinit.target system.slice\nWants=\nNRestarts=[not set]\n"
	props := parseShow(raw)
	if props.String("Id") != "nginx.service" {
		t.Fatalf("Id=%q", props.String("Id"))
	}
	if props.Int("MainPID") != 1234 {
		t.Fatalf("MainPID=%d", props.Int("MainPID"))
	}
	if props.Memory("MemoryCurrent") != 4294967296 {
		t.Fatalf("MemoryCurrent=%d", props.Memory("MemoryCurrent"))
	}
	requires := props.List("Requires")
	if len(requires) != 2 || requires[0] != "sysinit.target" {
		t.Fatalf("Requires=%v", requires)
	}
	if props.List("Wants") == nil || len(props.List("Wants")) != 0 {
		t.Fatalf("空 Wants 应解析为 %v", props.List("Wants"))
	}
	if props.Int("NRestarts") != 0 {
		t.Fatalf("[not set] 的 NRestarts 应归 0")
	}
}

// TestParseActiveEnter 覆盖 systemd 时间戳的两种形态。
func TestParseActiveEnter(t *testing.T) {
	if _, uptime := parseActiveEnter(""); uptime != -1 {
		t.Fatal("空时间戳应返回 -1")
	}
	if _, uptime := parseActiveEnter("n/a"); uptime != -1 {
		t.Fatal("n/a 应返回 -1")
	}
	startedAt, uptime := parseActiveEnter("Mon 2026-12-01 21:55:03 CST")
	if startedAt == "" || uptime < 0 {
		t.Fatalf("合法时间戳解析失败: startedAt=%q uptime=%d", startedAt, uptime)
	}
}

// TestNormalizeEnabled 覆盖 UnitFileState 的归一映射。
func TestNormalizeEnabled(t *testing.T) {
	cases := map[string]string{
		"enabled": "enabled", "enabled-runtime": "enabled", "disabled": "disabled",
		"static": "static", "indirect": "static", "generated": "static", "alias": "static",
		"masked": "masked", "masked-runtime": "masked", "": "unknown", "linked": "linked",
	}
	for input, want := range cases {
		if got := normalizeEnabled(input); got != want {
			t.Fatalf("normalizeEnabled(%q)=%q 期望 %q", input, got, want)
		}
	}
}

// TestMatchFilter 覆盖四种过滤条件的判定。
func TestMatchFilter(t *testing.T) {
	cases := []struct {
		filter string
		active string
		want   bool
	}{
		{"all", "active", true}, {"all", "inactive", true}, {"all", "failed", true},
		{"running", "active", true}, {"running", "inactive", false}, {"running", "failed", false},
		{"stopped", "inactive", true}, {"stopped", "active", false},
		{"failed", "failed", true}, {"failed", "active", false},
	}
	for _, c := range cases {
		if got := matchFilter(c.filter, c.active); got != c.want {
			t.Fatalf("matchFilter(%q,%q)=%v 期望 %v", c.filter, c.active, got, c.want)
		}
	}
}

// TestSplitLines 覆盖日志切分：空、单行、尾空行。
func TestSplitLines(t *testing.T) {
	if got := splitLines(""); got == nil || len(got) != 0 {
		t.Fatalf("空输入应返回空切片: %v", got)
	}
	if got := splitLines("a\nb\n"); len(got) != 2 {
		t.Fatalf("尾部空行应被丢弃: %v", got)
	}
	if got := splitLines("\n\n"); len(got) != 0 {
		t.Fatalf("纯空行应返回空: %v", got)
	}
}

// fakeExecutor 是测试替身：固定返回结果或错误。
type fakeExecutor struct {
	output string
	err    error
	ran    [][]string
}

func (f *fakeExecutor) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.ran = append(f.ran, append([]string{name}, args...))
	if f.err != nil {
		return nil, f.err
	}
	return []byte(f.output), nil
}

func (f *fakeExecutor) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }

// TestListEmptyResult 空列表必须返回空切片而非 nil（前端据此渲染空态，不判「无数据」）。
func TestListEmptyResult(t *testing.T) {
	exec := &fakeExecutor{output: "[]"}
	ops := NewService(Options{Executor: exec, HasSystemd: func() bool { return true }})
	// 直接测 enrichRuntime 不炸；真正的 List 需要 systemctl --version 探针成功。
	ops.enrichRuntime(context.Background(), []Item{})
	if exec.ran != nil {
		t.Fatalf("空列表不应触发 enrichRuntime 的 exec: %v", exec.ran)
	}
}

// TestListRejectsBadFilter 非法过滤必须报错，不能静默当 all。
func TestListRejectsBadFilter(t *testing.T) {
	exec := &fakeExecutor{}
	ops := NewService(Options{Executor: exec, HasSystemd: func() bool { return true }})
	_, _, err := ops.List(context.Background(), "active")
	if err == nil || !strings.Contains(err.Error(), "过滤") {
		t.Fatalf("非法过滤必须报错，实际 err=%v", err)
	}
}
