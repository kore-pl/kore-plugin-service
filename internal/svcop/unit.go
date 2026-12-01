// Package svcop 实现 service 插件的 systemd 单元读取与受控写入口。
//
// 边界（G-01 / ADR-0018）：插件以低权用户运行，**永不自行提权**；需要宿主 root
// 的动作只能经内核 root-action 通道（固定 argv）。本包只做参数校验、只读采集与
// 结构化降级，不解释任何内核业务语义、不 import kore/internal。
package svcop

import (
	"regexp"
	"sort"
	"strings"
)

// unitNamePattern 是合法 unit 名的唯一形状（协议要求：只允许 服务/定时器/socket）。
// 刻意不接受 glob（`*`）、路径分隔符、空白与 `..`——它们能把一次调用变成批量操作
// 或目录穿越。`@` 与 `:` 必须保留：模板单元（`getty@tty1.service`）与
// 实例名（`systemd-fsck@dev-disk-by\x2duuid-...`）都合法。
var unitNamePattern = regexp.MustCompile(`^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$`)

// maxUnitNameLen 是 systemd 单元名上限（含后缀），超过一律拒绝。
const maxUnitNameLen = 256

// protectedUnits 是**危险单元保护名单**：这些单元被停止/禁用会让宿主不可用、
// 失去远程入口或让面板自身消失。对它们的写操作要求显式 secondary 确认
// （confirm + danger_ack=true），并且永远不允许在无确认时静默执行。
//
// 命名口径：精确名 + 前缀族（见 isProtected）。
var protectedUnits = map[string]string{
	"kore.service":              "面板自身：停止会让控制台直接离线",
	"systemd-journald.service":  "系统日志服务：停止后无法再查看任何日志",
	"systemd-logind.service":    "登录会话管理：停止会中断所有登录会话",
	"systemd-udevd.service":     "设备管理：停止后新设备无法识别",
	"systemd-resolved.service":  "域名解析：停止后全机 DNS 可能失效",
	"systemd-networkd.service":  "网络管理：停止可能断开所有网络",
	"dbus.service":              "系统总线：停止后大量服务失去 IPC 通道",
	"dbus-broker.service":       "系统总线（broker）：停止后大量服务失去 IPC 通道",
	"polkit.service":            "授权服务：停止后所有提权路径失效",
	"ssh.service":               "SSH 远程登录：停止会断开远程运维通道",
	"sshd.service":              "SSH 远程登录：停止会断开远程运维通道",
	"sshd.socket":               "SSH socket 激活：停用会断开远程运维通道",
	"cron.service":              "计划任务：停止后所有定时任务不再执行",
	"crond.service":             "计划任务：停止后所有定时任务不再执行",
	"nginx.service":             "宿主机 Web 服务：停止会让所有站点 502",
	"mysql.service":             "数据库服务：停止会让依赖它的站点/应用报错",
	"mariadb.service":           "数据库服务：停止会让依赖它的站点/应用报错",
	"postgresql.service":        "数据库服务：停止会让依赖它的站点/应用报错",
	"redis.service":             "缓存服务：停止会让依赖它的应用报错",
	"docker.service":            "容器运行时：停止会带走全部容器",
	"containerd.service":        "容器运行时：停止会带走全部容器",
	"NetworkManager.service":    "网络管理：停止可能断开所有网络",
	"networking.service":        "网络管理：停止可能断开所有网络",
	"systemd-networkd.socket":   "网络管理套接字：停用可能断开网络",
	"systemd-timesyncd.service": "时间同步：停止后时钟可能漂移",
}

// protectedPrefixes 是「族」级保护：内核 ADR-0073 §3.3 的形状层保护名单
// （kore.service / systemd-* / dbus* / ssh* / sshd*）在此逐字对齐，另加本插件
// 自主认定的 polkit / 业务高风险族。逐个枚举既易漏又会随版本漂移，按前缀再拦一道。
//
// 注意 dbus 与 ssh 用**裸前缀**（不是 dbus-/ssh-）：`dbus.socket` / `ssh.socket`
// 这类 socket 单元同样受内核保护，漏掉就会在插件层出现双保险缺口。
var protectedPrefixes = []string{"systemd-", "dbus", "ssh", "sshd", "polkit"}

// ValidateUnitName 校验 unit 名形状；不合法返回可操作的中文原因。
//
// 这是**所有**方法的共同入口：任何进入 systemctl / journalctl 的单元名都必须先过
// 这里，命令参数永远不拼接用户输入（argv 数组直传，不经 shell）。
func ValidateUnitName(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", "请填写服务名，例如 nginx.service"
	}
	if len(name) > maxUnitNameLen {
		return "", "服务名过长（超过 256 个字符），请填写规范的单元名"
	}
	if !unitNamePattern.MatchString(name) {
		return "", "服务名不合法：只允许字母、数字与 : _ . @ - ，且必须以 .service / .timer / .socket 结尾，例如 nginx.service"
	}
	return name, ""
}

// Protection 描述一个单元的危险等级。
type Protection struct {
	// Protected 表示该单元在保护名单内（或其前缀族受保护）。
	Protected bool `json:"protected"`
	// Reason 是保护原因（人话），未受保护时为空。
	Reason string `json:"reason"`
	// RequiresAck 表示该单元的写操作必须带 danger_ack=true 二次确认。
	RequiresAck bool `json:"requires_ack"`
}

// CheckProtection 判定单元是否受保护，并给出原因。
func CheckProtection(unit string) Protection {
	if reason, ok := protectedUnits[unit]; ok {
		return Protection{Protected: true, Reason: reason, RequiresAck: true}
	}
	// 模板单元（`getty@tty1.service`）按基础名再判一次，避免用实例名绕过。
	base := unit
	if at := strings.IndexByte(base, '@'); at > 0 {
		base = base[:at] + ".service"
		if reason, ok := protectedUnits[base]; ok {
			return Protection{Protected: true, Reason: reason, RequiresAck: true}
		}
	}
	for _, prefix := range protectedPrefixes {
		if strings.HasPrefix(unit, prefix) {
			return Protection{Protected: true,
				Reason: "属于系统核心组件（" + prefix + "*）：操作后可能导致整机不可用", RequiresAck: true}
		}
	}
	return Protection{}
}

// ProtectedUnits 返回保护名单的稳定快照（按名字排序），供 UI 展示「受保护」清单。
func ProtectedUnits() []ProtectedEntry {
	out := make([]ProtectedEntry, 0, len(protectedUnits))
	for name, reason := range protectedUnits {
		out = append(out, ProtectedEntry{Unit: name, Reason: reason})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Unit < out[j].Unit })
	return out
}

// ProtectedEntry 是保护名单的一行。
type ProtectedEntry struct {
	// Unit 是受保护的单元名。
	Unit string `json:"unit"`
	// Reason 是保护原因。
	Reason string `json:"reason"`
}

// NormalizeFilter 归一化列表过滤条件：all / running / stopped / failed。
func NormalizeFilter(raw string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return "all", ""
	case "running":
		return "running", ""
	case "stopped":
		return "stopped", ""
	case "failed":
		return "failed", ""
	default:
		return "", "过滤条件只支持 all / running / stopped / failed，请重新选择"
	}
}
