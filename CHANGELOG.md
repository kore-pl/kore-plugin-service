# Changelog

本文件按 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/) 与 [Semantic Versioning](https://semver.org/lang/zh-CN/) 维护。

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
