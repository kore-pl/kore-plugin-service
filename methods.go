package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pengtang1024/kore-plugin-service/internal/svcop"
	"github.com/pengtang1024/kore/pkg/pluginapi"
)

// callTimeout 是单次业务方法的内部预算（内核 15s 上限内的保守值）。
const callTimeout = 13 * time.Second

// businessVerbs 是 service 插件的业务方法清单：info.json 的 method_capabilities、
// 方法分发与一致性测试共用这一份事实来源。新增方法必须同步实现、info.json 与测试。
var businessVerbs = []string{
	"list", "status", "start", "stop", "restart", "reload",
	"enable", "disable", "logs", "config.get", "config.set",
	"startup.list", "protected", "environment",
}

// writeVerbs 是需要宿主 root 的写动作。它们在本版本**不可用**：内核受控命令形状表
// 对 systemctl 只开放只读子命令，root_actions 在安装期会被 ValidateRootAction 拒绝，
// 因此插件没有可用的提权通道（ADR-0018）。这里保留方法名是为了给前端稳定契约，
// 调用一律返回 E_UNSUPPORTED + 可操作提示，绝不伪成功。
var writeVerbs = map[string]string{
	"start":      "启动",
	"stop":       "停止",
	"restart":    "重启",
	"reload":     "重载",
	"enable":     "开启开机自启",
	"disable":    "关闭开机自启",
	"config.set": "写入服务配置",
}

// dispatch 把请求分发为响应帧；第二个返回值表示收到 kore.shutdown。
func dispatch(request *pluginapi.Request, cfg config, ops *svcop.Service, logger *slog.Logger) (*pluginapi.Response, bool) {
	response := &pluginapi.Response{Type: pluginapi.TypeResponse, ID: request.ID, ReqID: request.ReqID}
	switch request.Method {
	case "kore.shutdown":
		response.Result = json.RawMessage(`{"ok":true}`)
		logger.Info("收到 kore.shutdown，优雅退出")
		return response, true
	case "kore.ping":
		response.Result = pingResult(cfg)
		return response, false
	case "kore.reload":
		response.Result = json.RawMessage(`{"ok":true,"config_digest":""}`)
		return response, false
	}
	verb, ok := normalizeMethod(request.Method, cfg.id)
	if !ok {
		response.Error = methodError(pluginapi.E_NOTFOUND, "未知方法："+request.Method)
		return response, false
	}
	result, perr := callVerb(verb, request.Params, ops, logger)
	if perr != nil {
		response.Error = perr
		response.Result = nil
		return response, false
	}
	response.Result = result
	return response, false
}

// normalizeMethod 把 <id>.<verb> 或裸 <verb> 归一为动词名。
func normalizeMethod(method, id string) (string, bool) {
	verb := strings.TrimPrefix(method, id+".")
	for _, candidate := range businessVerbs {
		if verb == candidate {
			return verb, true
		}
	}
	return "", false
}

// callVerb 执行一个业务动词。
func callVerb(verb string, raw json.RawMessage, ops *svcop.Service, logger *slog.Logger) (json.RawMessage, *pluginapi.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	// 写动词先于任何执行判断：它们的不可用是结构性事实，不是参数错误。
	if label, isWrite := writeVerbs[verb]; isWrite {
		return nil, unsupportedWrite(label, verb)
	}
	switch verb {
	case "environment":
		env := ops.Environment(ctx)
		return marshal(env, verb)
	case "protected":
		return marshal(protectedResult{Units: toProtectedViews(svcop.ProtectedUnits())}, verb)
	case "list":
		var params listParams
		if perr := decodeParams(raw, &params, verb); perr != nil {
			return nil, perr
		}
		items, env, err := ops.List(ctx, params.Filter)
		if err != nil {
			return nil, mapError(err, verb)
		}
		return marshal(listResult{Items: toItemViews(items), Total: len(items), Available: env.Available,
			Error: env.Reason, Hint: env.Hint, Filter: normalizedFilter(params.Filter)}, verb)
	case "status":
		var params unitParams
		if perr := decodeParams(raw, &params, verb); perr != nil {
			return nil, perr
		}
		detail, _, err := ops.Status(ctx, params.Unit)
		if err != nil {
			return nil, mapError(err, verb)
		}
		return marshal(detail, verb)
	case "logs":
		var params logsParams
		if perr := decodeParams(raw, &params, verb); perr != nil {
			return nil, perr
		}
		lines, applied, env, err := ops.Logs(ctx, params.Unit, svcop.LogOptions{Limit: params.Limit, Since: params.Since})
		if err != nil {
			return nil, mapError(err, verb)
		}
		return marshal(logsResult{Unit: params.Unit, Lines: lines, Total: len(lines),
			Limit: applied.Limit, Since: applied.Since, Available: env.Available,
			Error: env.Reason, Hint: env.Hint}, verb)
	case "config.get":
		var params unitParams
		if perr := decodeParams(raw, &params, verb); perr != nil {
			return nil, perr
		}
		config, _, err := ops.Config(ctx, params.Unit)
		if err != nil {
			return nil, mapError(err, verb)
		}
		return marshal(config, verb)
	case "startup.list":
		entries, env, err := ops.StartupList(ctx)
		if err != nil {
			return nil, mapError(err, verb)
		}
		failed := 0
		for _, entry := range entries {
			if entry.Failed {
				failed++
			}
		}
		return marshal(startupResult{Items: toStartupViews(entries), Total: len(entries), Failed: failed,
			Available: env.Available, Error: env.Reason, Hint: env.Hint}, verb)
	default:
		return nil, methodError(pluginapi.E_NOTFOUND, "未知方法："+verb)
	}
}

// normalizedFilter 回显归一后的过滤条件（前端据此保持筛选态）。
func normalizedFilter(raw string) string {
	if norm, msg := svcop.NormalizeFilter(raw); msg == "" {
		return norm
	}
	return "all"
}

// unsupportedWrite 构造写动作的结构化不可用响应（ADR-0018：禁止伪成功）。
//
// 6 个 systemctl 写动词与 config.set 的阻塞原因**不同**，错误信息按类型分叉：
//   - systemctl 写动词：ADR-0073 已在形状表开放，但当前 SDK/内核尚未具备可消费的
//     run-time unit 参数形态（无 Tail），且本插件钉住的 SDK 未含该变更——见报告
//     kore/.agents/verify/svc-unblock.md；不是「形状表没开」的旧口径。
//   - config.set：ADR-0073 §3.4 明确不落 systemd drop-in 写类别，指向后续计划。
func unsupportedWrite(label, verb string) *pluginapi.Error {
	reason, hint, message := writeUnavailableDetail(label, verb)
	detail, _ := json.Marshal(writeUnavailable{
		Available: false,
		Action:    verb,
		Label:     label,
		Reason:    reason,
		Hint:      hint,
	})
	return &pluginapi.Error{Code: pluginapi.E_UNSUPPORTED, Message: message, Detail: detail}
}

// writeUnavailableDetail 返回按动词分类的不可用原因/提示/摘要。
func writeUnavailableDetail(label, verb string) (reason, hint, message string) {
	if verb == "config.set" {
		return "service.config.set 需要写 /etc/systemd/system/<unit>.d/ 并执行 daemon-reload。ADR-0073 §3.4 明确本轮不落 systemd drop-in 的 file_write 类别，daemon-reload 也未进受控命令形状表；按 ADR-0073 §6 复审条件 3，需先扩内核 file_write 的文件模型（单文件/受控块合并 + 块级回滚）并单独出 ADR 后才能实现。",
			"当前只能只读查看配置（service.config.get）。后续计划见 kore/docs/DECISIONS/0073-host-admin-root-surface.md §3.4/§6；在宿主终端手工编辑 drop-in 后执行 systemctl daemon-reload 是临时替代路径。",
			"service.config.set 尚未实现：等待 ADR-0073 后续卡（systemd drop-in 写类别 + daemon-reload 形状），当前只读可用"
	}
	return "服务" + label + "需要宿主 root 权限。ADR-0073 已在内核形状表开放 systemctl 写动词，但当前钉住的 SDK（pkg/pluginapi v0.1.4，github.com/pengtang1024/kore）尚未含该扩展；且写动词形状没有 Tail 追加面、unit 只能写死在声明 argv 里，无法接受运行时选定的服务名。按 ADR-0018 插件不得自行提权，因此在 SDK 形态与内核内核版本满足前保持诚实拒绝，详见 kore/.agents/verify/svc-unblock.md。",
		"请在宿主终端执行 systemctl " + systemctlVerb(verb) + " <服务名>；本页仍可查看状态、日志与配置。我们不会伪造成功。",
		"该操作在当前版本不可用：服务" + label + "等待 ADR-0073 写动词的可消费 SDK 形态与内核升级"
}

// systemctlVerb 把业务动词映射成对应的 systemctl 子命令（供提示文案使用）。
func systemctlVerb(verb string) string {
	switch verb {
	case "config.set":
		return "edit"
	default:
		return verb
	}
}

// mapError 把执行面错误翻成协议错误码（结构化，不吞错）。
func mapError(err error, verb string) *pluginapi.Error {
	if err == svcop.ErrUnsupported {
		// 环境不可用的具体原因由调用方拼装（list/status 等已带 env），
		// 走到这里说明调用方没带 env，给一条通用可读提示。
		return methodError(pluginapi.E_UNSUPPORTED,
			"当前宿主不支持服务管理：未检测到可用的 systemd。容器或 Alpine 等环境请改用「进程管理」插件")
	}
	msg := err.Error()
	// 参数类错误（单元名/过滤/上限/时间窗）统一 E_INVALID，便于前端提示「怎么办」。
	if strings.Contains(msg, "请") || strings.Contains(msg, "不合法") ||
		strings.Contains(msg, "上限") || strings.Contains(msg, "只支持") {
		return methodError(pluginapi.E_INVALID, msg)
	}
	return methodError(pluginapi.E_UPSTREAM, "读取服务信息失败："+msg)
}

// decodeParams 解码参数；空参数按零值处理（预设优先：不填也能成功）。
func decodeParams(raw json.RawMessage, target any, verb string) *pluginapi.Error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return methodError(pluginapi.E_INVALID, fmt.Sprintf("参数格式不正确（%s）：请检查请求体是否为 JSON 对象", verb))
	}
	return nil
}

// marshal 序列化结果；失败属内部错误。
func marshal(value any, verb string) (json.RawMessage, *pluginapi.Error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, methodError(pluginapi.E_INTERNAL, "结果序列化失败："+verb)
	}
	return encoded, nil
}

// methodError 构造协议错误体。
func methodError(code, message string) *pluginapi.Error {
	return &pluginapi.Error{Code: code, Message: message}
}
