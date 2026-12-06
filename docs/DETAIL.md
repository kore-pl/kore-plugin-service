# 服务管理插件（service）详细说明

> 版本 0.2.0 · 深度等级 **production** · `lifecycle: lazy` · `protocol: kore.plugin.v1`

## 1. 这个插件解决什么问题

面板要能管服务器，第二层就是**系统服务**：哪些单元在跑、谁占了内存、某个服务为什么起不来、
它的日志末尾写了什么、开机自启开没开。此前这些要 `systemctl list-units` / `journalctl -u` 一条条敲。

本插件把 systemd 单元的读面与写面都收进面板，并且如实标注哪些动作需要二次确认、哪些单元永远不许碰。

## 2. 能力现状

### 2.1 只读：全部可用

| 方法 | 返回什么 | 数据来源 |
| --- | --- | --- |
| `list` | 单元清单（四档过滤：全部/运行中/已失败/自启），含状态、PID、内存 | `systemctl list-units` / `list-unit-files` |
| `status` | 单服务详情：ActiveState / SubState / UnitFileState / MainPID / 描述 | `systemctl show <unit>` |
| `logs` | 日志尾部，条数与时间窗白名单 | `journalctl -u <unit>` |
| `config.get` | unit 文件内容只读 | `systemctl cat <unit>` |
| `startup.list` | 开机启动项及其启用态 | `systemctl list-unit-files` |
| `protected` | 受保护单元清单（不可启停） | 插件内置名单 |
| `environment` | 有无 systemd、版本、容器痕迹 | `systemctl --version` / `/proc/1/comm` |

**只读路径不需要 root**：`is-active` / `show` / `cat` / `list-units` 都是非特权命令，
低权插件在普通用户下即可完成采集。这也是它在降权部署下仍然「装好就能看到东西」的原因。

### 2.2 写入：6 个 systemctl 动词真实可用

| 方法 | 语义 | 校验 |
| --- | --- | --- |
| `start` / `stop` / `restart` / `reload` | 启停与重载单元 | 执行后回读 `ActiveState`，不符即 `E_UPSTREAM` |
| `enable` / `disable` | 开机自启开关 | 执行后回读 `UnitFileState`，不符即 `E_UPSTREAM` |
| `config.set` | 写 systemd drop-in | ⛔ `E_UNSUPPORTED`（见 §2.3） |

写动作的处理顺序固定为四步：

1. **参数校验**（`E_INVALID`）：unit 名必须匹配 `^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$`、≤256 字符。
2. **受保护单元拦截**：`kore.service`、`systemd-*`、`dbus*`、`ssh*`/`sshd*` 等**在形状层**就被拒绝，
   连 `danger_ack` 都不给机会——这是内核 `pkg/pluginapi` 的 `shapeWritableServiceUnit` 决定的，
   插件无法绕过。
3. **执行**：低权时经内核 root-action 通道（`systemctl <verb>` + 运行期追加 unit）；
   内核不可用时返回 `E_NEED_ROOT` 并给可操作提示。
4. **回读校验**：重读 `ActiveState` / `UnitFileState`，与期望不符即 `E_UPSTREAM`，不把「命令退出 0」当生效。

业务级危险单元（nginx、数据库等）不属于受保护族，但需要 `danger_ack: true` 显式二次确认——
这是插件层的判断，不是内核形状层的拦截。

### 2.3 `config.set` 为什么仍不可用（诚实边界）

写 systemd drop-in 需要两样内核能力，目前都还没有：

1. **`file_write` 类目**：`/etc/systemd/system/<unit>.d/` 需要一个新的受控文件类别（目录 + `.conf` 后缀 +
   内容策略），当前 `FileWritePrefixClasses` 未收录。
2. **`daemon-reload` 形状**：写完 drop-in 必须 `systemctl daemon-reload` 才生效，该动词不在
   `RootCommandPolicies` 的 `systemctl` 形状表里。

两条都缺时写 drop-in 只会「写进去但系统不认」。因此本插件选择**如实返回 `E_UNSUPPORTED`** 并给补齐路径，
不写占位实现、不做伪成功。要启用需先在 `kore` 仓走 ADR 扩形状表（ADR-0073 §3.4 已列复审条件）。

## 3. 安全设计

| 面 | 措施 |
| --- | --- |
| 输入面 | 唯一输入是 unit 名，正则白名单 + 长度上限；拒绝 glob / 路径分隔符 / 空白 / `..` / `$()` / 反引号 / 管道 / 换行 / 选项注入（`--all`、`-H`） |
| argv | 全部 `exec.CommandContext(path, args...)` 直传，不经 shell；用户输入只作单个 argv 元素 |
| PATH | 不读环境 PATH，走固定候选 `/usr/bin` `/bin` `/usr/sbin` `/sbin`，防 PATH 注入 |
| 分页参数 | `since` 只接受 5 个固定值；`limit` 有上限；`filter` 只接受 4 个值；非法一律 `E_INVALID`，不静默兜底 |
| 危险单元 | 精确名单 + 前缀族 + 模板实例基础名推导（防 `getty@` 类绕过） |
| 降级 | 无 systemd ⇒ `available=false` + `reason` + `hint`；**禁止**返回空列表冒充「没有服务」 |

## 4. 资源与生命周期

- `lifecycle: lazy`：按需冷启、空闲退出；进程内**无 ticker、无后台轮询**（G-19），所有采集在方法调用内完成。
- `resources`: `memory_mb 6` / `cpu_quota 15%` / `pids_max 16`——一次调用最多 2 个子进程。
- `systemctl --version` 的探测结果在进程生命周期内缓存一次，避免每次调用都重跑。

## 5. 测试布局

```
internal/svcop/       单元名校验 / 状态解析 / 保护名单 / Control 执行与回读（fixture 驱动）
tests/boundary/       并发（-race 目标）/ 畸形 unit 名 / 注入尝试 / 选项注入
tests/fault/          四类：kill -9 / 超时 / 磁盘满 / cgroup 压力
```

`Control` 的四个关键断言：受保护单元缺 `danger_ack` 必须先拒且不执行、通道模式下执行并回读、
回读不一致即失败、无通道时结构化失败而非静默成功。

## 6. 已知限制

1. **`config.set` 不可用**（见 §2.3）：内核缺 `file_write` 类别与 `daemon-reload` 形状。
2. **内存读数精度**：部分单元 `MemoryCurrent` 报 `[not set]`，此时返回 `-1`（UI 显示「—」），不是 0。
3. **日志行数**：详情页 `log_lines` 是最近 24h 统计（上限 1 万行），不是全量历史。
4. **模板单元自启态**：`list-unit-files` 对模板单元报模板本身状态，实例状态可能不同；本版按文件报，未做实例级展开。
5. **cgroup 真实注入依赖 cgroup v2 委派**：无委派环境（部分容器）会 skip 并写明复现条件，不伪装通过。
6. **非 Linux**：显式 `E_UNSUPPORTED`（无 systemd 的等价能力未验证，不做静默降级）。
