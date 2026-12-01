package main

import (
	"encoding/json"
	"testing"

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

// TestWriteVerbsRejected 是 ADR-0018 的核心断言：所有写动词必须返回
// E_UNSUPPORTED + available=false + 非空 hint，**绝不能**伪装成成功。
func TestWriteVerbsRejected(t *testing.T) {
	for verb := range writeVerbs {
		result, perr := callVerb(verb, json.RawMessage(`{"unit":"nginx.service"}`), nil, nil)
		if perr == nil {
			t.Fatalf("写动词 %q 必须返回错误，绝不允许伪成功", verb)
		}
		if perr.Code != pluginapi.E_UNSUPPORTED {
			t.Fatalf("写动词 %q 错误码=%q 期望 E_UNSUPPORTED", verb, perr.Code)
		}
		if result != nil {
			t.Fatalf("写动词 %q 不得返回结果体", verb)
		}
		if perr.Message == "" {
			t.Fatalf("写动词 %q 必须有可读原因", verb)
		}
		var detail writeUnavailable
		if err := json.Unmarshal(perr.Detail, &detail); err != nil {
			t.Fatalf("写动词 %q 的 detail 必须是结构化 JSON: %v", verb, err)
		}
		if detail.Available {
			t.Fatalf("写动词 %q 的 detail.available 必须为 false", verb)
		}
		if detail.Hint == "" {
			t.Fatalf("写动词 %q 必须给可操作 hint", verb)
		}
		if detail.Action != verb {
			t.Fatalf("写动词 %q 的 detail.action=%q 不一致", verb, detail.Action)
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
		if _, isWrite := writeVerbs[verb]; isWrite {
			t.Fatalf("写方法 %q 不应声明 method_capabilities：它不执行 admin 动作，只回 E_UNSUPPORTED", verb)
		}
		declared[verb] = capability
	}
	readVerbs := 0
	for _, verb := range businessVerbs {
		if _, isWrite := writeVerbs[verb]; isWrite {
			continue
		}
		readVerbs++
		capability, ok := declared[verb]
		if !ok {
			t.Fatalf("只读方法 %q 在实现里存在但 info.json 未声明 method_capabilities", verb)
		}
		if capability != "system:read" {
			t.Fatalf("只读方法 %q 的能力是 %q，应为 system:read", verb, capability)
		}
	}
	if len(declared) != readVerbs {
		t.Fatalf("info.json 声明 %d 个只读方法，实现有 %d 个", len(declared), readVerbs)
	}
	// 最小权限：只读插件不得声明写能力。
	for _, capability := range info.Capabilities {
		if capability != "system:read" {
			t.Fatalf("本插件不执行任何 admin 动作，capabilities 不应含 %q", capability)
		}
	}
}
