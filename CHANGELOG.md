# Changelog

本文件按 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/) 与 [Semantic Versioning](https://semver.org/lang/zh-CN/) 维护。

## [0.2.3] - 2026-12-24

- 抬 `requires_kore` 上界至 `<0.3.0`，兼容内核 0.2.0；按 RELEASE.md §1 因 `info.json` 改变 dist sha 做 patch bump。

## [0.2.2] - 2026-12-07

- fix(info): **修正 `requires_root` 为 true**——本仓自 6b3c9a7 起声明了 6 条 `root_actions`
  （systemctl start/stop/restart/reload/enable/disable），但 `requires_root` 仍是 false。
  内核校验 `len(root_actions)>0 && !requires_root` 即判 `E_INVALID`，导致**从商店安装直接失败**：
  `安装失败: info.json 校验失败：声明了 root_actions 必须同时设置 requires_root:true`。
  这是装不上的硬阻断，不是体验问题。
- chore: 版本 bump 0.2.1 → 0.2.2；`info.json` / `manifest.json` 同步。

## 0.2.1 (2026-12-07)

- feat(info): 补 `presets` 预置操作清单——启动/重启/停止服务、开机自启、查看日志共 5 条。
  本字段无运行时消费者（非协议字段），但属商店与预设编辑器的可用性元数据（G-33 A2）。

## [0.2.0] - 2026-12-04

### Added

- **解除服务启停写能力的结构性阻塞**：`service.start` / `stop` / `restart` / `reload` /
  `enable` / `disable` 落地——低权进程经内核 root-action 通道（`systemctl <verb>` +
  unit 走 ADR-0073 受控 Tail）执行；root 直跑时同路径。
- **执行后回读校验**：写动作返回 `applied` 与回读的 `active_state` / `enabled`；
  命令退出 0 但状态未变时返回 `E_UPSTREAM`（`ErrNotApplied`），不伪成功。
- **受保护单元二次确认**：命中保护名单（kore / systemd-* / dbus* / ssh* / polkit 等）
  且未带 `danger_ack=true` 时返回 `E_CONFIRM_REQUIRED`，不把危险操作交给下游。
- `info.json` 声明 6 条 `root_actions`（`systemctl-start` … `systemctl-disable`）并申请
  `system:admin`；`requires_kore` 收紧为 `>=0.1.15 <0.2.0`（Tail 形状随该版本发布）。
- `rootaction_client.go`：UDS + bearer 的 root-action 客户端（与 firewall / dns 同口径）。
- 测试：`internal/svcop/control_test.go` 覆盖成功/回读不符/受保护缺确认/无通道四类路径；
  `env_test.go` 改为按通道注入判定 `can_control`。

### Changed

- `service.environment` 的 `can_control` 不再是常量 `false`：按「root 直跑或内核通道可用」
  运行期判定；不可用时仍给出原因与替代路径。

### Security

- 插件仍永不自行提权；写动作只经内核受控形状（受保护 unit 在形状层拒绝）。
- `config.set`（systemd drop-in 写入）仍无内核受控写类别，继续 `E_UNSUPPORTED`。

## [0.1.1] - 2026-12-02

### Fixed

- **保护名单双保险缺口**：`internal/svcop/unit.go` 的族级前缀补 `dbus` / `ssh` / `sshd`（此前只有 `dbus-` / 具名 `ssh.service`/`sshd.service`），使 `dbus.socket`、`ssh.socket`、`sshd@eth0.service` 等形态在插件层与内核 ADR-0073 §3.3 形状层保护名单（`kore.service`/`systemd-*`/`dbus*`/`ssh*`/`sshd*`）逐字对齐，不再漏判。
- **不可用原因精确化**：`service.start`/`stop`/`restart`/`reload`/`enable`/`disable` 的 `error.detail.reason` 不再复用「形状表只开放只读子命令」的过期口径，改为如实说明 ADR-0073 已开放写动词、但当前钉住的 SDK（`pkg/pluginapi` v0.1.4）未含该扩展且写动词形状无追加面（unit 无法在运行期传入）；`service.config.set` 的错误信息明确指向 ADR-0073 §3.4/§6 的后续计划（systemd drop-in 写类别 + `daemon-reload` 形状）。

### Added

- `tests/fault/control_test.go`：`KORE_REAL_FAULT=1` 门控的**真实** unit 控制面注入——自建 user scope sleep 服务，`start` → `is-active=active` → `stop` → `is-active=inactive` → `enable`/`disable` 自启状态翻转；前置条件不满足时 `t.Skip` 并打印精确原因（不伪成功）。
- `internal/svcop/unit_test.go` 补内核保护名单 socket / 实例形态的成对断言（`dbus.socket`、`ssh.socket`、`sshd@eth0.service` 等）。

### Security

- 本版本**未**解除任何写能力：6 个 `systemctl` 写方法与 `config.set` 仍返回 `E_UNSUPPORTED` + `available=false` + 可操作提示。内核形状表虽已开放写动词，但存在结构性阻塞（无 Tail 追加面 ⇒ unit 只能写死在安装期声明；无已发布 SDK 含 ADR-0073），详见 `kore/.agents/verify/svc-unblock.md`。

## [0.1.0] - 2026-12-01

### Added

- `service.list`：列出宿主 systemd `.service` 单元，字段显式（name/description/load_state/active_state/sub_state/enabled/main_pid/memory_bytes），支持 `all`/`running`/`stopped`/`failed` 四档过滤；PID/内存用一次 `systemctl show '*.service'` 批量补齐，不逐单元 exec。
- `service.status`：单服务详情（ActiveState/SubState/MainPID/内存/启动时间/重启次数/unit 文件路径/Requires/Wants/保护等级）。
- `service.logs`：`journalctl -u <unit>` 只读尾部，`limit` 上限 2000、`since` 时间窗白名单（-1h/-6h/-24h/-7d/-30d）。
- `service.config.get`：`systemctl cat` 只读展示 unit 文件与 drop-in 来源。
- `service.startup.list`：开机启动项总览（enabled 单元 + 是否 failed）。
- `service.protected`：危险单元保护名单（kore 自身 / systemd-* / dbus* / ssh / 数据库 / 容器运行时等 + 前缀族）。
- `service.environment`：环境探测（systemd 可用性 / journalctl 可用性 / 写能力）。
- 写方法 `start`/`stop`/`restart`/`reload`/`enable`/`disable`/`config.set`：按 ADR-0018 返回 `E_UNSUPPORTED` + `available=false` + 可操作 hint，**不伪成功**（内核 systemctl 形状表只开放只读子命令）。
- 四类真实故障注入：kill -9 / 超时 / 磁盘满（/dev/full 真实 ENOSPC）/ cgroup 超限（systemd user scope MemoryMax=32M 真实内核 OOM）。

### Security

- unit 名白名单 `^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$`，拒绝 glob/路径/空白/命令拼接/`$()`/反引号/管道/换行。
- 命令 argv 直传不经 shell，固定绝对路径候选不读 PATH。
- 时间窗与行数上限双白名单，任意字符串不得拼进 `journalctl` 参数。
