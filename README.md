# kore-plugin-service

kore 的**服务管理插件**（id `service`，深度等级 `production`）：面向宿主 systemd 单元的
列表 / 详情 / 日志 / 配置查看，外加开机启动项总览与危险单元保护名单。

> **权限口径先看清楚（ADR-0018 / ADR-0073）**：插件以低权用户运行，**永不自行提权**。
> ADR-0073 已在内核形状表开放 `systemctl` 的 6 个写动词
> （`start`/`stop`/`restart`/`reload`/`enable`/`disable` + `<unit>`，保护名单在形状层拒绝），
> 但当前存在**结构性阻塞**：写动词形状没有 Tail 追加面，unit 只能写死在安装期声明 argv 里
> （无法接受运行时选定的服务名）；且本插件钉住的 `pkg/pluginapi` v0.1.4 尚未包含 ADR-0073。
> 因此 6 个写方法与 `config.set` **仍一律返回 `E_UNSUPPORTED` + `available=false` + 可操作提示**，
> 不会返回「成功」。这是诚实边界，不是缺陷；完整证据与解冻条件见
> `kore/.agents/verify/svc-unblock.md`。

## 做什么

| 能力 | 方法 | 状态 |
| --- | --- | --- |
| 服务列表（状态/自启/PID/内存 + 四档过滤） | `service.list` | ✅ 可用 |
| 单服务详情（状态/PID/内存/启动时间/重启次数/unit 文件/依赖） | `service.status` | ✅ 可用 |
| 日志尾部（行数上限 + 时间窗白名单） | `service.logs` | ✅ 可用 |
| unit 配置只读展示（含 drop-in 来源） | `service.config.get` | ✅ 可用 |
| 开机启动项总览（enabled + 是否失败） | `service.startup.list` | ✅ 可用 |
| 危险单元保护名单 | `service.protected` | ✅ 可用 |
| 环境探测（systemd 是否可用 / 日志是否可用 / 写是否可用） | `service.environment` | ✅ 可用 |
| 启动 / 停止 / 重启 / 重载 | `service.start` `.stop` `.restart` `.reload` | ⛔ `E_UNSUPPORTED` |
| 开机自启开关 | `service.enable` `.disable` | ⛔ `E_UNSUPPORTED` |
| 写入 drop-in | `service.config.set` | ⛔ `E_UNSUPPORTED` |

## 协议方法（kore.plugin.v1）

| 方法 | 入参 | 结果 |
| --- | --- | --- |
| `kore.ping` | `{}` | `{status,uptime_s,goroutines,rss_kb}` |
| `kore.reload` | `{}` | `{ok:true,config_digest:""}`（无状态，空操作） |
| `kore.shutdown` | `{}` | `{ok:true}`，随后优雅退出 |
| `service.list` | `{filter?}` | `{items[],total,filter,available,error,hint}` |
| `service.status` | `{unit}` | `{name,description,...,protection,can_control,control_reason}` |
| `service.logs` | `{unit,limit?,since?}` | `{unit,lines[],total,limit,since,available,error,hint}` |
| `service.config.get` | `{unit}` | `{name,unit_file,content,can_write,write_reason}` |
| `service.startup.list` | `{}` | `{items[],total,failed,available,error,hint}` |
| `service.protected` | `{}` | `{units[]}` |
| `service.environment` | `{}` | `{available,reason,hint,has_journal,can_control,control_reason,control_hint}` |
| `service.start`/`stop`/`restart`/`reload`/`enable`/`disable`/`config.set` | — | `E_UNSUPPORTED`（见上） |

### service.list

- `filter ∈ all|running|stopped|failed`，缺省 `all`；**非法值报 `E_INVALID`**，不静默当 `all`。
- 行字段：`name / description / load_state / active_state / sub_state / enabled /
  main_pid / memory_bytes`。`memory_bytes = -1` 表示不可得（渲染成「—」，不显示 0）。
- `enabled` 归一为 `enabled|disabled|static|masked|unknown`（systemd 的 `UnitFileState`
  有 `static`/`indirect`/`generated`/`alias` 等十余种取值，不归一前端没法做开关）。
- PID / 内存用一次 `systemctl show '*.service'` 批量补，不是逐单元 exec。

### service.status

`name / description / load_state / active_state / sub_state / enabled / main_pid /
memory_bytes / started_at / uptime_s / n_restarts / unit_file / log_lines /
requires[] / wants[] / protection / can_control / control_reason`。

`started_at` 解析 `ActiveEnterTimestamp`；解析不出来返回空串 + `uptime_s=-1`，
**不用当前时间冒充**。`log_lines` 是最近 24h 行数（上限 1 万），`-1` 表示未取。

### service.logs

- `limit` 缺省 200、上限 **2000**（超限报 `E_INVALID`，不静默截断）。
- `since` **只接受白名单** `-1h` / `-6h` / `-24h` / `-7d` / `-30d`，其余一律拒绝——
  任意字符串拼进 `journalctl` 参数就是注入面。

### service.config.set 为什么不可用

写 drop-in 要改 `/etc/systemd/system/<unit>.d/` 再 `daemon-reload`，两件事都要 root。
内核既没开放 `daemon-reload` 形状，`file_write` 的类别表里也没有 systemd 目录
（ADR-0052 的类别是 nginx / sshd 那几个，新增类别属扩内核写面，要走 ADR-0028 §7#1）。
插件不得绕道自己写 `/etc`（ADR-0023 零侵入 / ADR-0018）。所以这里只读展示。

## 安全护栏

1. **unit 名白名单**：`^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$`，长度 ≤256。
   拒绝 glob（`*`）、路径分隔符、空白、`..`、`$(...)`、反引号、管道、换行。
   这是唯一用户输入面，所有方法共用同一道校验。
2. **命令参数不拼接**：`systemctl` / `journalctl` 全部 argv 直传，**不经 shell**；
   命令走固定绝对路径候选（`/usr/bin` `/bin` `/usr/sbin` `/sbin`），**不读 PATH**。
3. **危险单元保护名单**：`kore.service`（面板自身）、`systemd-*` 与 `dbus*` / `polkit`
   前缀族、`ssh`/`sshd`、`nginx`/`mysql`/`mariadb`/`postgresql`/`redis`、`docker`/`containerd`、
   `NetworkManager`/`networking`、`cron`/`crond`。模板实例（`getty@tty1.service`）按基础名
   再判一次，防止用实例名绕过。`service.protected` 可查完整清单与原因。
4. **结构化降级**：无 systemd / 无 `systemctl` / 无 `journalctl` 时返回
   `available=false` + 非空 `error` + 可操作 `hint`，**绝不返回空列表冒充「没有服务」**。
5. **只读优先**：本版本未解冻任何宿主写路径；6 个写方法与 `config.set` 只保留方法名给前端稳定契约，调用一律 `E_UNSUPPORTED`。详细阻塞原因见 `kore/.agents/verify/svc-unblock.md`。

## 能力声明

插件级 `capabilities = ["system:read"]`——**只有只读**。写方法不声明 `system:admin`：
它们不执行任何 admin 动作，只返回 `E_UNSUPPORTED`；若声明 admin，非 admin 会话会先吃
401 再看到「不可用」，那是夸大权限面。最小权限优先。

| 方法组 | 方法级能力 |
| --- | --- |
| `list` / `status` / `logs` / `config.get` / `startup.list` / `protected` / `environment` | `system:read` |
| `start` / `stop` / `restart` / `reload` / `enable` / `disable` / `config.set` | 不声明（回退 `system:read`；方法体直接 `E_UNSUPPORTED`） |

`main_test.go` 的 `TestBusinessVerbsCoverInfo` 是声明与实现的双向一致性门禁。

## 构建与验证

```bash
make build     # 静态单二进制 → bin/service
make check     # gofmt → go vet → go test → race（tests/boundary）
make dist      # 确定性打包 → dist/service-<ver>.tar.gz + .sha256
KORE_REAL_FAULT=1 go test ./tests/fault/...   # 四类真实故障注入
```

构建基线（G-16）：`CGO_ENABLED=0` + `GOWORK=off` + `GOAMD64=v1` + `-trimpath -buildvcs=false -ldflags="-s -w"`。

## 测试

| 层 | 位置 | 覆盖 |
| --- | --- | --- |
| 单元 | `main_test.go` / `*_test.go` / `internal/svcop/*_test.go` | 方法归一、写动词必须 E_UNSUPPORTED、info.json 一致性、unit 名矩阵、show 解析、时间戳、自启归一、过滤判定 |
| 边界 | `tests/boundary/` | 异常输入（注入矩阵）/ 并发校验（-race）/ 权限不足结构化 / 资源上限 |
| 故障 | `tests/fault/` | **四类真实注入**：kill -9 / 超时 / 磁盘满（/dev/full 真实 ENOSPC）/ cgroup 超限（systemd user scope MemoryMax=32M 真实内核 OOM） |

<!-- oss:begin -->
## 开源与贡献

[![CI](https://github.com/kore-pl/kore-plugin-service/actions/workflows/ci.yml/badge.svg)](https://github.com/kore-pl/kore-plugin-service/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)

本仓库是 **kore** 的 `服务管理插件`（id `service`），独立仓库、独立版本线、独立 CI：GitHub Actions 只手动触发（`workflow_dispatch`），按版本 tag 自动触发在 Gitea Actions（`.gitea/workflows/ci.yml`，push `v*` + 手动）。内核与协议见 [kore](https://github.com/kore-pl/kore)。

- **许可**：MIT（inbound = outbound，不要求 CLA）；提交用 `git commit -s` 签 DCO。
- **贡献**：[CONTRIBUTING.md](CONTRIBUTING.md)（构建、门禁、发版、边界）。
- **安全**：[SECURITY.md](SECURITY.md)——漏洞不要开公开 issue。
- **行为准则**：[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。
<!-- oss:end -->
