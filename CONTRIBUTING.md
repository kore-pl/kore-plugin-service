# 贡献指南（CONTRIBUTING）

本仓库是 **kore** 的「服务管理插件」：id `service`，生命周期 `lazy`，深度等级 `production`，
协议 `kore.plugin.v1`，`requires_kore` 为 `>=0.1.0 <0.2.0`。它独立成仓：独立版本线、独立 CI。
日常验证用本地 `make check`；发布前跑两次 `make dist` 核对 sha 一致。内核与协议仓库 `kore` 的改动不在本仓做。

## 1. 能改与不能改

**能改**：本插件实现（Go 源码、`info.json` 声明值）、本仓文档与 `CHANGELOG.md`。

**不能改**：

- **不 import `kore/internal/*`**：内核内部包不对外，编译期即被拒绝；插件只允许 `github.com/pengtang1024/kore/pkg/pluginapi`。
- **不引入第三方依赖**：本仓只依赖 `kore/pkg/pluginapi` + 标准库。需要新依赖须先在 `kore` 仓提 ADR 进白名单（G-02）。
- **不提交 `go.work` / `go.work.sum` 与跨仓 `replace`**：`replace => ../kore/...` 或绝对路径禁止入库（G-17）。
- **不改 `LICENSE`**：MIT 全文与 `kore` 仓逐字相同。

## 2. 权限口径是硬约束（改之前必读）

本插件的写动作（`start`/`stop`/`restart`/`reload`/`enable`/`disable`/`config.set`）
**结构性不可用**，必须始终返回 `E_UNSUPPORTED` + `available=false` + 可操作 `hint`。

原因：ADR-0018 规定插件低权、root 动作只能经内核代理执行固定 argv；而内核的受控命令形状表
（`pkg/pluginapi/rootpolicy.go`）对 `systemctl` 只开放只读子命令，`registry/validate.go` 会在
**安装期**用 `ValidateRootAction` 逐条拒绝 `start`/`stop`/`restart`/`enable`/`disable`/`daemon-reload`。
所以这些动作连声明都过不了，不存在可用的提权通道。

**禁止**：
- 把写方法改成返回 `ok:true` 或空结果（伪成功比功能缺失严重得多，属 P0）。
- 绕道自己写 `/etc/systemd/system/` 或调 `sudo` / `setuid`（违反 ADR-0018 / ADR-0023）。
- 改判据让它「看起来可用」（例如把 `available` 写死 true）。

要真正开放写能力，正确路径是**先在 `kore` 仓走 ADR** 扩 `systemctl` 形状表（或开 `daemon-reload`），
然后本仓才能声明 `root_actions` 并调用内核通道。

## 3. 开发环境

- Go 1.26（`go.mod` 声明 `go 1.26`）。
- 构建基线固定：`CGO_ENABLED=0`、`GOWORK=off`、`GOAMD64=v1`；产物是静态单二进制（G-16）。
- 只有本地跨仓联调才用 `go.work`（`go work init ../kore .`），**不提交**。

## 4. 构建与验证

| 命令 | 作用 |
| --- | --- |
| `make build` | 静态构建 → `bin/service` |
| `make check` | gofmt → vet → test → race（`tests/boundary`） |
| `make dist` | 确定性打包 → `dist/service-<ver>.tar.gz` + `.sha256` |
| `KORE_REAL_FAULT=1 go test ./tests/fault/...` | 四类真实故障注入（kill -9 / 超时 / ENOSPC / cgroup OOM） |

**提交前必须全绿**：`gofmt -l .` 无输出、`go vet ./...` exit 0、`go test ./...` exit 0。

## 5. 新增方法

新增一个 `service.<action>` 要同步四件事（缺一不可，`main_test.go` 有一致性断言）：

1. `methods.go` 的 `businessVerbs` 加动词；
2. `callVerb` 加分支（读方法走 `svcop`，写方法进 `writeVerbs` 返回 `E_UNSUPPORTED`）；
3. `info.json` 的 `method_capabilities` 加条目——**只读方法**才加 `system:read`；
   **写方法不加**（它只返回 `E_UNSUPPORTED`，声明 admin 属夸大权限面）；
4. `README.md` 的方法表加行。

结果形状**必须显式**：在 `types.go` 声明字段（G-24 禁止 `object` / `any` / `map[string]any`）。

## 6. 提交与发版

- 精确 `git add <file>`，禁止 `git add .`。
- 提交格式：`type(scope): 中文描述`，type ∈ feat/fix/perf/refactor/docs/test/chore/build。
- 版本 bump 同步 `info.json` + `manifest.json`，`CHANGELOG.md` 记条目；`make dist` 两打核对 sha 一致。
- **同 `id@version` 只允许一个 sha**：任何改变 dist sha 的改动必须 bump 版本。

## 7. 安全

漏洞走 [SECURITY.md](SECURITY.md)，**不要开公开 issue**。不写明文口令 / token，不提交密钥。
