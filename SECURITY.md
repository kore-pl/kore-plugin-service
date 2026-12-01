# 安全漏洞披露

本文件是**本插件仓（`kore-plugin-service`）的漏洞披露流程**，不是安全设计文档。

## 范围

覆盖：`服务管理插件`（id `service`）的实现、`info.json` 的能力声明、`make dist` 产物。

不覆盖：内核与协议问题——请按 [kore SECURITY.md](https://github.com/kore-pl/kore/blob/main/SECURITY.md) 报告；systemd 自身的漏洞请反馈上游。

## 支持版本

| 版本 | 支持状态 | 说明 |
| --- | --- | --- |
| `0.1.x`（当前） | ✅ 接收并修复 | 只对最新补丁版本提供安全修复 |

## 本仓攻击面

- **RPC 方法**：`service.*` 全部方法。**唯一用户输入面是 unit 名**（`^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$`）；绕过白名单把任意字符串送进 `systemctl` / `journalctl` 属严重漏洞。
- **命令执行面**：所有 systemctl / journalctl 调用均为 argv 直传、**不经 shell**；命令用固定绝对路径候选（不读 PATH）。任何形式的参数拼接都是漏洞。
- **权限面**：本插件声明 `system:read`，写方法（start/stop/restart/enable/disable/config.set）**结构性不可用**，返回 `E_UNSUPPORTED`。若发现任一写方法真的改动了宿主状态，即为**最高优先级漏洞**（伪成功比功能缺失严重得多）。
- **journalctl 参数**：`since` 只接受白名单值（`-1h`/`-6h`/`-24h`/`-7d`/`-30d`），`limit` 上限 2000。注入任意 journalctl 选项属漏洞。
- **前端**：`web/` 在独立 origin iframe 内运行，通过 postMessage 与主壳通信；XSS、消息伪造或跨插件数据读取都属安全边界问题。

## 报告

1. **优先 GitHub Security Advisory**：本仓 Security 页 → "Report a vulnerability"（私密渠道，不产生公开 issue）。
2. **备用邮箱**：`pengtang1024@users.noreply.github.com`，主题 `[kore security] service`。
3. **不要开公开 issue、不要在讨论区或 PR 里贴 PoC。**
4. 报告请包含：受影响版本、复现步骤或 PoC、影响面判断、是否已公开、署名偏好。

## 时限与披露

- **72 小时内**确认收到并给初判；复杂问题同步排查计划。
- 修复后协调披露，默认 **90 天**窗口；若已被实际利用需要提前披露，请先沟通。
- 修复发布后在 `CHANGELOG.md` 记安全修复（不写利用细节）。

## 已知设计取舍（不是漏洞）

- **写动作不可用**：不是缺陷而是 ADR-0018 的权限模型结果——内核受控命令形状表只开放 `systemctl` 只读子命令，插件不得自行提权。请勿把「启动服务返回 E_UNSUPPORTED」当漏洞报告；要改这条需先在 `kore` 仓走 ADR 扩形状表。
- **受保护单元清单**：`kore.service`、`systemd-*`、`dbus*`、`ssh/sshd`、数据库与容器运行时等被列入保护名单，写操作需二次确认。清单是产品策略，不是安全边界（真正的边界是写动作本就不存在）。
