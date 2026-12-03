package main

import (
	"encoding/json"
	"testing"

	"github.com/pengtang1024/kore-plugin-service/internal/svcop"
	"github.com/pengtang1024/kore/pkg/pluginapi"
)

// TestManifestMatchesInfo 校验内嵌 manifest.json 与 info.json 的握手字段一致
// （漂移会让内核登记版本与进程自报版本分叉）。
func TestManifestMatchesInfo(t *testing.T) {
	var embedded manifest
	if err := json.Unmarshal(embeddedInfo, &embedded); err != nil {
		t.Fatalf("解析内嵌 manifest.json: %v", err)
	}
	if embedded.ID != "service" {
		t.Fatalf("manifest id=%q 期望 service", embedded.ID)
	}
	if embedded.Protocol != pluginapi.Protocol {
		t.Fatalf("manifest protocol=%q 与 SDK %q 不一致", embedded.Protocol, pluginapi.Protocol)
	}
	if embedded.RequiresKore == "" {
		t.Fatal("manifest 缺 requires_kore")
	}
	if len(embedded.Capabilities) == 0 {
		t.Fatal("manifest 缺 capabilities")
	}
}

// TestNormalizeMethod 校验方法归一：完整限定名与裸动词都指向同一动词。
func TestNormalizeMethod(t *testing.T) {
	for _, method := range []string{"service.list", "list", "service.config.get", "config.get"} {
		if _, ok := normalizeMethod(method, "service"); !ok {
			t.Fatalf("方法 %q 应被识别为业务方法", method)
		}
	}
	for _, method := range []string{"service.unknown", "kore.nope", "service.", ""} {
		if _, ok := normalizeMethod(method, "service"); ok {
			t.Fatalf("方法 %q 不应被识别为业务方法", method)
		}
	}
}

// TestConfigSetStillUnsupported 是 ADR-0073 §3.4 的诚实断言：drop-in 写入没有
// 内核受控写类别，必须返回 E_UNSUPPORTED + available=false + 非空 hint。
func TestConfigSetStillUnsupported(t *testing.T) {
	result, perr := callVerb("config.set", json.RawMessage(`{"unit":"nginx.service"}`), nil, nil)
	if perr == nil {
		t.Fatal("config.set 必须返回错误，绝不允许伪成功")
	}
	if perr.Code != pluginapi.E_UNSUPPORTED {
		t.Fatalf("config.set 错误码=%q 期望 E_UNSUPPORTED", perr.Code)
	}
	if result != nil {
		t.Fatal("config.set 不得返回结果体")
	}
	var detail writeUnavailable
	if err := json.Unmarshal(perr.Detail, &detail); err != nil {
		t.Fatalf("detail 必须是结构化 JSON: %v", err)
	}
	if detail.Available || detail.Hint == "" || detail.Action != "config.set" {
		t.Fatalf("detail 字段不符: %+v", detail)
	}
}

// TestControlFailsClosedWithoutHost 无 systemd 时必须 fail-closed，不返回成功。
func TestControlFailsClosedWithoutHost(t *testing.T) {
	ops := svcop.NewService(svcop.Options{HasSystemd: func() bool { return false }})
	for _, verb := range []string{"start", "stop", "restart", "reload", "enable", "disable"} {
		result, perr := callVerb(verb, json.RawMessage(`{"unit":"demo.service"}`), ops, nil)
		if perr == nil || result != nil {
			t.Fatalf("%s 在无 systemd 时必须返回错误且无结果体", verb)
		}
		if perr.Code != pluginapi.E_UNSUPPORTED {
			t.Fatalf("%s 错误码=%q 期望 E_UNSUPPORTED", verb, perr.Code)
		}
	}
}

// TestBusinessVerbsCoverInfo 校验 info.json 的 method_capabilities 与实现一致：
//
//   - 每个**只读**方法都必须声明方法级能力（否则回退插件级，审计口径会漂）；
//   - 每个**写**方法都**不得**声明：它们不执行任何 admin 动作，一律在授权后
//     立即返回 E_UNSUPPORTED；声明 system:admin 只会让非 admin 会话先吃 401，
//     属于夸大权限面（最小权限原则）；
//   - 声明的每个方法都必须在实现里真实存在（防幽灵方法）。
func TestBusinessVerbsCoverInfo(t *testing.T) {
	var info struct {
		Capabilities       []string          `json:"capabilities"`
		MethodCapabilities map[string]string `json:"method_capabilities"`
	}
	if err := json.Unmarshal(readInfoFile(t), &info); err != nil {
		t.Fatalf("解析 info.json: %v", err)
	}
	declared := make(map[string]string, len(info.MethodCapabilities))
	for method, capability := range info.MethodCapabilities {
		verb, ok := normalizeMethod(method, "service")
		if !ok {
			t.Fatalf("info.json 声明了未实现的方法 %q", method)
		}
		declared[verb] = capability
	}
	// config.set 仍不可用：不得声明（声明 system:admin 会让非 admin 会话先吃 401）。
	if _, ok := declared["config.set"]; ok {
		t.Fatal("config.set 仍无受控通道，不应声明 method_capabilities")
	}
	readVerbs, controlVerbs := 0, 0
	for _, verb := range businessVerbs {
		if verb == "config.set" {
			continue
		}
		capability, ok := declared[verb]
		if !ok {
			t.Fatalf("方法 %q 在实现里存在但 info.json 未声明 method_capabilities", verb)
		}
		if _, isWrite := writeVerbs[verb]; isWrite {
			controlVerbs++
			if capability != "system:admin" {
				t.Fatalf("写方法 %q 的能力是 %q，应为 system:admin", verb, capability)
			}
			continue
		}
		readVerbs++
		if capability != "system:read" {
			t.Fatalf("只读方法 %q 的能力是 %q，应为 system:read", verb, capability)
		}
	}
	if len(declared) != readVerbs+controlVerbs {
		t.Fatalf("info.json 声明 %d 个方法，实现有 %d 个", len(declared), readVerbs+controlVerbs)
	}
	hasRead, hasAdmin := false, false
	for _, capability := range info.Capabilities {
		switch capability {
		case "system:read":
			hasRead = true
		case "system:admin":
			hasAdmin = true
		default:
			t.Fatalf("capabilities 含未预期能力 %q", capability)
		}
	}
	if !hasRead || !hasAdmin {
		t.Fatalf("capabilities 必须同时含 system:read 与 system:admin: %v", info.Capabilities)
	}
}
