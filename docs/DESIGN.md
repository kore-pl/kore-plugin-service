> 状态: accepted · 归属: implementer · 更新: 2026-12-01 · 里程碑: v1.0

# service 插件设计说明

## 1. 能力面与边界

本插件把宿主 systemd 单元的管理面拆成**读**与**写**两半，并诚实地只交付读。

| 能力 | 方法 | 交付 |
| --- | --- | --- |
| 服务列表（四档过滤 + 状态/PID/内存） | `service.list` | ✅ |
| 单服务详情 | `service.status` | ✅ |
| 日志尾部（限额 + 时间窗白名单） | `service.logs` | ✅ |
| unit 配置只读 | `service.config.get` | ✅ |
| 开机启动项 | `service.startup.list` | ✅ |
| 危险单元清单 | `service.protected` | ✅ |
| 环境探测 | `service.environment` | ✅ |
| 启停 / 自启 | `start`/`stop`/`restart`/`reload`/`enable`/`disable` | ✅（ADR-0073 形状，见 §2） |
| drop-in 写 | `config.set` | ⛔ `E_UNSUPPORTED`（内核无 file_write 类别与 daemon-reload 形状） |

## 2. 写动作的权限路径（2026-12-02 起已打通 6 个 systemctl 动词）

三条事实叠在一起，构成结构性阻塞：

1. **插件低权**（ADR-0018 §决策 1）：`kored` 以 root 启动时插件降到 `kore-<id>`；非 root 启动时插件与内核同 uid。插件**永不自行提权**，也不得 exec `sudo` / 写 `/etc`。
2. **root 动作只能经内核代理**（ADR-0018 §决策 2）：插件声明 `root_actions[{id,argv,...}]`，内核校验 schema 后执行固定 argv。
3. **`systemctl` 形状表只读**（ADR-0022 §决策 5 + `pkg/pluginapi/rootpolicy.go`）：受控形状只有 `is-active` / `is-enabled` / `status` / `show` / `cat` / `list-units` / `list-unit-files` / `--version`。`restart`/`stop`/`start`/`enable`/`disable`/`daemon-reload` **不在表内**，且 `rootpolicy_test.go` 有断言 `systemctl restart sshd` 必须被拒绝。ADR-0022 原文：「写规则、重启单元、`docker run|exec`、写 crontab 等于通用提权或 DoS，等有真实消费者时再按形状补齐并更新本 ADR」。

因此若在 `info.json` 里声明 `argv: ["systemctl","restart","x.service"]`，会在**安装期**被
`registry/validate.go` 的 `validateRootActions → privilege.ValidateAction → ValidateRootAction`
直接拒绝（`E_INVALID`），插件根本装不上。

**结论（已随 ADR-0073 改变）**：上述阻塞在 2026-12-02 由 **ADR-0073** 解除——形状表新增
「固定动词 + unit 走受控 Tail」一组（`start`/`stop`/`restart`/`reload`/`enable`/`disable`
后接 `shapeWritableServiceUnit`），受保护单元（`kore.service`、`systemd-*`、`dbus*`、`ssh*`、
`sshd*`）在**形状层**照样拒绝，普通业务单元放行并由插件做 `danger_ack` 二次确认。

因此本仓 6 个写动词已可用：经内核 root-action 通道执行固定 argv + 运行期追加 unit，
执行后回读 `ActiveState` / `UnitFileState` 校验，不符即失败——不把「命令退出 0」当生效。
`config.set` 仍返回 `E_UNSUPPORTED`：内核尚无对应的 `file_write` 类别与 `daemon-reload` 形状，
按 ADR-0073 §3.4 口径如实拒绝，不做伪成功。

## 3. 读路径怎么实现

| 数据 | 命令 | 备注 |
| --- | --- | --- |
| 单元列表 | `systemctl list-units --type=service --all --output=json` | 结构化 JSON，不解析人类表格 |
| 自启状态 | `systemctl list-unit-files --type=service --output=json` | 与上表按 unit 名 join |
| PID / 内存 | `systemctl show '*.service' -p Id -p MainPID -p MemoryCurrent` | **一次批量**，不逐单元 exec |
| 详情 | `systemctl show <unit> -p <13 个属性>` | 一次取全 |
| 配置 | `systemctl cat <unit>` | 含 drop-in，正文上限 64 KiB |
| 日志 | `journalctl -u <unit> -n <limit> --since <window> -o short-iso --quiet` | 行数 ≤2000、窗口白名单 |

**非 root 可用性已实测**（本机 uid=1000）：

```text
systemctl list-units --type=service --all --output=json   → exit 0
systemctl show ssh.service -p ...                          → exit 0
journalctl -u ssh.service -n 2                             → exit 0
systemctl cat ssh.service                                  → exit 0
```

因此读能力**不依赖 root**，是真正可交付的部分。

## 4. 安全设计

1. **唯一输入面是 unit 名**，正则 `^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$`、≤256 字符。
   拒绝 glob / 路径分隔符 / 空白 / `..` / `$()` / 反引号 / 管道 / 换行 / 选项注入（`--all`、`-H`）。
2. **argv 直传不经 shell**：所有调用都是 `exec.CommandContext(path, args...)`，用户输入只作为单个 argv 元素。
3. **不读 PATH**：命令走固定候选 `/usr/bin` `/bin` `/usr/sbin` `/sbin`，防 PATH 注入（与内核 `selfCtlCandidates` 同口径）。
4. **参数白名单**：`since` 只接受 5 个固定值；`limit` 有上限；`filter` 只接受 4 个值。任一非法一律 `E_INVALID`，不静默兜底。
5. **危险单元保护**：精确名单 + 前缀族 + 模板实例基础名推导（防 `getty@` 类绕过）。
6. **降级必须结构化**：无 systemd ⇒ `available=false` + `reason` + `hint`；**禁止**返回空列表冒充「没有服务」。

## 5. 资源与生命周期

- `lifecycle: lazy`：按需冷启、空闲退出。进程内**无 ticker、无后台轮询**（G-19），所有采集都在方法调用内完成。
- `resources`: `memory_mb 6` / `cpu_quota 15%` / `pids_max 16`（一次调用最多 2 个子进程）。
- 探测结果在进程生命周期内缓存一次，避免每次调用都跑 `systemctl --version`。

## 6. 残余风险（必须披露）

1. ~~**写能力缺失**~~ → **已解除（ADR-0073，2026-12-02）**：6 个 `systemctl` 写动词经内核 root-action 执行并回读校验，受保护单元在形状层就拒绝、业务单元需 `danger_ack` 二次确认。仍缺的是 `config.set`（写 drop-in）：内核没有对应的 `file_write` 类别与 `daemon-reload` 形状，按 ADR-0073 §3.4 如实返回 `E_UNSUPPORTED`，UI 需显式说明补齐路径而不是灰按钮不说话。
2. **内存读数精度**：`MemoryCurrent` 对部分单元回报 `[not set]`，此时返回 `-1`（UI 显示「—」），不是 0。
3. **日志行数**：详情页的 `log_lines` 是最近 24h 的统计（上限 1 万行），不是全量历史。
4. **模板单元的自启状态**：`list-unit-files` 对模板单元（`getty@.service`）报的是模板本身的状态，实例（`getty@tty1.service`）可能不同；本版本按文件报，未做实例级展开。
5. **cgroup 真实注入依赖 cgroup v2 委派**：无委派环境（部分容器）会 skip，此时该类的真实性证据只到「映射断言」——已在 `tests/fault/cgroup_test.go` 显式 skip 并写明复现条件，不伪装通过。
