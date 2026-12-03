# AGENTS — 本仓给 AI / agent 贡献者的约定

- 只改本仓（`kore-plugin-service`）；内核与协议仓库 `kore` 不在本仓改。
- 协议与门禁以 `kore` 仓为准：[docs/PLUGIN-PROTOCOL.md](https://github.com/kore-pl/kore/blob/main/docs/PLUGIN-PROTOCOL.md)、[AGENTS.md](https://github.com/kore-pl/kore/blob/main/AGENTS.md)、[ADR-0018 提权模型](https://github.com/kore-pl/kore/blob/main/docs/DECISIONS/0018-privilege-model.md)。
- 验证命令：`make check`（gofmt → vet → test → race）、`make build`；发版产物用 `make dist`。
- 只依赖 `kore/pkg/pluginapi` 与标准库；不 import `kore/internal/*`，不提交 `go.work` 与跨仓 `replace`。
- 精确 `git add <file>`，禁止 `git add .`。提交格式：`type(scope): 中文描述`。
- **权限口径是硬约束**：插件低权运行，写动作只能经内核 root-action 通道（ADR-0018 / ADR-0073），执行后必须回读校验；无通道时返回 `E_NEED_ROOT`/`E_UNSUPPORTED`，**禁止伪成功**。`config.set` 仍无受控写类别，保持 `E_UNSUPPORTED`。改这块前先读 `internal/svcop/control.go` 与 `internal/svcop/systemd.go` 的注释。
- 安全与凭据：漏洞走 [SECURITY.md](SECURITY.md)，不开公开 issue。
- 能力声明按真实实现写；不为未实现的能力写文档或占位承诺。
