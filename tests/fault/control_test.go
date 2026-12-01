//go:build linux

// Package fault 的 service 控制面真实注入：自建 user scope sleep unit，
// 走 start → is-active=active → stop → is-active=inactive → enable/disable 自启翻转。
//
// 纪律（ADR-0018 / ADR-0073）：
//   - 本测试**不**宣称插件的写方法已解冻。当前 6 个写动词仍是 E_UNSUPPORTED
//     （无 root-action 客户端），这是诚实边界，详见 kore/.agents/verify/svc-unblock.md。
//   - 这里用 `systemctl --user` 直接驱动一个测试 unit，验证「宿主侧真实状态迁移」
//     与插件所依赖的 active/enabled 判据确实是 systemd 的真值，而不是桩。
//   - 插件的 svcop.Service 探测的是 **system** scope（/run/systemd/system），
//     user unit 不在它的查询面内，因此本测试的 status 断言直接用 `systemctl --user`，
//     不冒用插件的 Status 读 user unit。
//   - 任一前置条件不满足就 t.Skip 并打印精确原因，绝不伪造成功。
package fault

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// controlUnit 是本测试自建的 user scope sleep 服务；名字避开内核/插件保护名单。
const controlUnit = "kore-svc-fault-probe.service"

// controlUnitBody 带 [Install] 段，enable/disable 才有意义。
const controlUnitBody = "[Unit]\nDescription=kore service plugin fault-injection probe\n" +
	"[Service]\nType=simple\nExecStart=/usr/bin/sleep 3600\n" +
	"[Install]\nWantedBy=default.target\n"

// probeControlPrereqs 逐项检查真实注入前置条件，返回不满足的原因（空串=可执行）。
func probeControlPrereqs() string {
	if os.Getenv("KORE_REAL_FAULT") != "1" {
		return "KORE_REAL_FAULT!=1（默认只跑静态断言；置 1 才尝试真实 unit 注入）"
	}
	for _, bin := range []string{"systemctl", "sleep"} {
		if _, err := exec.LookPath(bin); err != nil {
			return "找不到 " + bin
		}
	}
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		return "缺少 XDG_RUNTIME_DIR（user systemd bus 不可用）"
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, "bus")); err != nil {
		return "user systemd bus 不存在: " + filepath.Join(runtimeDir, "bus")
	}
	if out, err := userCtl("is-system-running"); err != nil || !strings.Contains(out, "running") {
		return "user systemd 未处于 running: out=" + out + " err=" + fmt.Sprint(err)
	}
	return ""
}

// userCtl 执行一条 `systemctl --user <args>`，返回去尾空白的合并输出。
func userCtl(args ...string) (string, error) {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// userState 读取 is-active / is-enabled 的**状态值**。
//
// `systemctl is-active` / `is-enabled` 对「未激活 / 未启用」以退出码 3 表示——那是
// 状态查询的正常回答，不是命令失败。因此这里只把「输出为空」视为真失败，状态值本身
// 由调用方断言，避免把 inactive/disabled 误判成错误。
func userState(query, unit string) (string, error) {
	out, err := userCtl(query, unit)
	if out == "" {
		return "", fmt.Errorf("systemctl --user %s %s 无输出: %w", query, unit, err)
	}
	return out, nil
}

// TestRealUnitControlFlow 在条件齐备时执行
// start → is-active=active → stop → is-active=inactive → enable/disable 状态翻转；
// 不满足时 skip 并打印原因。测试数据写在 $HOME/.config/systemd/user/，结束即清理。
func TestRealUnitControlFlow(t *testing.T) {
	if reason := probeControlPrereqs(); reason != "" {
		t.Skipf("跳过真实控制面注入：%s", reason)
	}
	if os.Geteuid() == 0 {
		t.Skip("跳过：以 root 运行；本测试刻意验证低权 user scope 路径")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("跳过：无法确定 HOME: %v", err)
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unitPath := filepath.Join(unitDir, controlUnit)
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Skipf("跳过：无法建 user unit 目录 %s: %v", unitDir, err)
	}
	if _, err := os.Stat(unitPath); err == nil {
		t.Skipf("跳过：测试 unit 已存在，拒绝覆盖他人文件: %s", unitPath)
	}
	if err := os.WriteFile(unitPath, []byte(controlUnitBody), 0o644); err != nil {
		t.Skipf("跳过：无法写测试 unit: %v", err)
	}
	cleanup := func() {
		_, _ = userCtl("disable", controlUnit)
		_, _ = userCtl("stop", controlUnit)
		_ = os.Remove(unitPath)
		_, _ = userCtl("daemon-reload")
	}
	defer cleanup()
	if out, err := userCtl("daemon-reload"); err != nil {
		t.Skipf("跳过：user daemon-reload 失败: %v, out=%s", err, out)
	}

	// ① start → active。
	if out, err := userCtl("start", controlUnit); err != nil {
		t.Fatalf("start %s 失败: %v, out=%s", controlUnit, err, out)
	}
	active, err := userState("is-active", controlUnit)
	if err != nil || active != "active" {
		t.Fatalf("start 后期望 is-active=active，实际 %q err=%v", active, err)
	}
	t.Logf("真实 start 证据：unit=%s is-active=%s", controlUnit, active)

	// ② stop → inactive。
	if out, err := userCtl("stop", controlUnit); err != nil {
		t.Fatalf("stop 失败: %v, out=%s", err, out)
	}
	inactive, err := userState("is-active", controlUnit)
	if err != nil || inactive != "inactive" {
		t.Fatalf("stop 后期望 is-active=inactive，实际 %q err=%v", inactive, err)
	}
	t.Logf("真实 stop 证据：unit=%s is-active=%s", controlUnit, inactive)

	// ③ enable / disable 自启状态翻转。
	if out, err := userCtl("enable", controlUnit); err != nil {
		t.Fatalf("enable 失败: %v, out=%s", err, out)
	}
	enabled, err := userState("is-enabled", controlUnit)
	if err != nil || enabled != "enabled" {
		t.Fatalf("enable 后期望 is-enabled=enabled，实际 %q err=%v", enabled, err)
	}
	t.Logf("真实 enable 证据：unit=%s is-enabled=%s", controlUnit, enabled)

	if out, err := userCtl("disable", controlUnit); err != nil {
		t.Fatalf("disable 失败: %v, out=%s", err, out)
	}
	disabled, err := userState("is-enabled", controlUnit)
	if err != nil || disabled != "disabled" {
		t.Fatalf("disable 后期望 is-enabled=disabled，实际 %q err=%v", disabled, err)
	}
	t.Logf("真实 disable 证据：unit=%s is-enabled=%s", controlUnit, disabled)

	// 注意：以上证明的是「宿主 systemd 真实状态迁移 + 判据取值」，
	// 不是插件写方法已解冻——6 个写动词仍为 E_UNSUPPORTED（见本报告残余）。
}
