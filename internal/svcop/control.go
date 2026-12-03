package svcop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// 本文件实现 systemctl 写动作（start / stop / restart / reload / enable / disable）。
//
// 边界（ADR-0018 / ADR-0073）：
//   - 插件进程永不自行提权；非 root 时只能经内核 root-action 通道执行；
//   - 动作 argv 在内核形状表里是「固定动词 + unit 走受控 Tail」，
//     unit 由本插件在运行期给出，内核按 shapeWritableServiceUnit 逐位校验；
//   - 受保护单元（kore / systemd-* / ssh* / dbus* 等）必须带 danger_ack，
//     否则在插件层先拒绝，不把危险操作交给下游；
//   - 「命令退出 0」不等于生效：执行后必须回读 ActiveState / UnitFileState，
//     回读与预期不符时返回错误，绝不伪成功（ADR-0018）。

// RootActionFunc 是内核 root-action 通道的调用面（由 main 在
// KORE_KERNEL_SOCK + KORE_PLUGIN_TOKEN 齐备时注入；nil 表示通道不可用）。
type RootActionFunc func(actionID string, args []string) (stdout []byte, exitCode int, err error)

// 写动作的稳定错误分类：调用方按类型映射协议错误码。
var (
	// ErrConfirmRequired 表示受保护单元缺少 danger_ack 二次确认。
	ErrConfirmRequired = errors.New("受保护单元需要二次确认")
	// ErrNoChannel 表示非 root 且内核 root-action 通道未注入。
	ErrNoChannel = errors.New("缺少提权通道")
	// ErrNotApplied 表示命令返回成功但回读未生效。
	ErrNotApplied = errors.New("回读未生效")
)

// controlTimeout 是单次写动作的执行预算（内核动作 timeout_s=30 之内）。
const controlTimeout = 30 * time.Second

// controlVerbs 是允许的写动词集合（闭集；未知动词一律拒绝）。
var controlVerbs = map[string]struct{}{
	"start": {}, "stop": {}, "restart": {}, "reload": {}, "enable": {}, "disable": {},
}

// ControlResult 是一次受控写动作的结果（字段显式，G-24）。
type ControlResult struct {
	// Unit 是单元名。
	Unit string `json:"unit"`
	// Verb 是生效的 systemctl 子命令。
	Verb string `json:"verb"`
	// Applied 表示命令已执行且回读确认生效。
	Applied bool `json:"applied"`
	// ActiveState 是回读的 ActiveState。
	ActiveState string `json:"active_state"`
	// Enabled 是回读的 UnitFileState（归一后）。
	Enabled string `json:"enabled"`
	// Output 是命令输出的前 512 字符（便于排障，不返回整屏）。
	Output string `json:"output,omitempty"`
}

// Control 执行一次 systemctl 写动作并回读校验。
//
// 返回值：结果、环境快照、错误。错误类型可被 main 的 mapError 识别。
func (s *Service) Control(ctx context.Context, verb, rawUnit string, ack bool) (ControlResult, Environment, error) {
	env := s.Probe(ctx)
	if _, ok := controlVerbs[verb]; !ok {
		return ControlResult{}, env, fmt.Errorf("不支持的服务动作：%s", verb)
	}
	name, msg := ValidateUnitName(rawUnit)
	if msg != "" {
		return ControlResult{}, env, fmt.Errorf("%s", msg)
	}
	if protection := CheckProtection(name); protection.Protected && !ack {
		return ControlResult{}, env, fmt.Errorf("%w：%s（%s）。请确认风险后带 danger_ack=true 重试",
			ErrConfirmRequired, name, protection.Reason)
	}
	if !env.Available {
		return ControlResult{}, env, ErrUnsupported
	}

	runCtx, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()

	var output []byte
	switch {
	case s.isRoot():
		out, err := s.exec.Run(runCtx, "systemctl", verb, name)
		if err != nil {
			return ControlResult{}, env, err
		}
		output = out
	case s.rootAction != nil:
		out, code, err := s.rootAction("systemctl-"+verb, []string{name})
		if err != nil {
			return ControlResult{}, env, fmt.Errorf("%w：%v", ErrNoChannel, err)
		}
		if code != 0 {
			text := strings.TrimSpace(string(out))
			if text == "" {
				text = "无输出"
			}
			return ControlResult{}, env, fmt.Errorf("systemctl %s %s 退出码 %d：%s", verb, name, code, truncate(text, 512))
		}
		output = out
	default:
		return ControlResult{}, env, fmt.Errorf("%w：当前进程非 root 且内核未注入 root-action 通道", ErrNoChannel)
	}

	state, err := s.readState(ctx, name)
	if err != nil {
		return ControlResult{}, env, fmt.Errorf("%w：命令已提交但回读失败：%v", ErrNotApplied, err)
	}
	if msg := verifyApplied(verb, state); msg != "" {
		return ControlResult{Unit: name, Verb: verb, ActiveState: state.active, Enabled: state.enabled}, env,
			fmt.Errorf("%w：%s", ErrNotApplied, msg)
	}
	return ControlResult{
		Unit: name, Verb: verb, Applied: true,
		ActiveState: state.active, Enabled: state.enabled,
		Output: truncate(strings.TrimSpace(string(output)), 512),
	}, env, nil
}

// unitState 是回读得到的最小状态集合。
type unitState struct {
	active  string
	enabled string
}

// readState 用 systemctl show 回读单元状态（低权即可，不经提权通道）。
func (s *Service) readState(ctx context.Context, unit string) (unitState, error) {
	readCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	raw, err := s.exec.Run(readCtx, "systemctl", "show", unit, "--no-pager",
		"-p", "ActiveState", "-p", "UnitFileState")
	if err != nil {
		return unitState{}, err
	}
	props := parseShow(string(raw))
	return unitState{
		active:  props.String("ActiveState"),
		enabled: normalizeEnabled(props.String("UnitFileState")),
	}, nil
}

// verifyApplied 按动词判定回读是否生效；返回空串表示通过。
func verifyApplied(verb string, state unitState) string {
	switch verb {
	case "start", "restart", "reload":
		if state.active != "active" {
			return "期望 active，实际 " + fallback(state.active)
		}
	case "stop":
		if state.active == "active" || state.active == "activating" {
			return "期望已停止，实际 " + fallback(state.active)
		}
	case "enable":
		if state.enabled != "enabled" && state.enabled != "static" {
			return "期望 enabled，实际 " + fallback(state.enabled)
		}
	case "disable":
		if state.enabled == "enabled" {
			return "期望 disabled，实际 enabled"
		}
	}
	return ""
}

// fallback 避免空状态在提示里显示为空白。
func fallback(value string) string {
	if strings.TrimSpace(value) == "" {
		return "未知"
	}
	return value
}

// truncate 按字符截断（不切坏 UTF-8）。
func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// isRoot 报告当前进程是否以 uid 0 运行（Options.Root 可覆盖，供测试注入）。
func (s *Service) isRoot() bool {
	if s.root != nil {
		return s.root()
	}
	return os.Geteuid() == 0
}
