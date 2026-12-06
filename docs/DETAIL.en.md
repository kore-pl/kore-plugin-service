# Service Management Plugin (service)

> Version 0.2.0 · depth level **production** · `lifecycle: lazy` · `protocol: kore.plugin.v1`

## What it does

Covers the second layer of "manage the server": systemd units. Which units are running, who is using
memory, why a service failed, what its log tail says, whether it starts on boot — previously a chain
of `systemctl list-units` / `journalctl -u` commands.

Both the read and write surfaces are exposed, with every action labelled by whether it needs a second
confirmation and which units may never be touched.

## Capability status

| Layer | Methods | Status |
| --- | --- | --- |
| Read-only | `list` `status` `logs` `config.get` `startup.list` `protected` `environment` | **Fully working** — `is-active` / `show` / `cat` / `list-units` need no root, so it works on a demoted plugin |
| Write | `start` `stop` `restart` `reload` `enable` `disable` | **Working since 0.2.0 (ADR-0073)** — executed via the kernel root-action channel or direct root, then reads back `ActiveState` / `UnitFileState`; a mismatch returns `E_UPSTREAM` |
| Write | `config.set` | ⛔ `E_UNSUPPORTED` — the kernel has no `file_write` class for systemd drop-ins and no `daemon-reload` shape |

## How writes are authorized

ADR-0018 forbids plugins from obtaining root. Root-needing actions are declared as `root_actions`
and proxied by the kernel under **controlled command shapes**. ADR-0073 added the "fixed head +
controlled tail" form for `systemctl <verb>` so the unit name can be appended legitimately while
protected units are still rejected **at the shape layer**.

The write path has four fixed steps:

1. **Input validation** (`E_INVALID`): the unit name must match
   `^[a-zA-Z0-9:_.@-]+\.(service|timer|socket)$` and stay within 256 characters.
2. **Protected-unit rejection**: `kore.service`, `systemd-*`, `dbus*`, `ssh*`/`sshd*` are refused by
   `shapeWritableServiceUnit` in `pkg/pluginapi` — a plugin cannot bypass it even with `danger_ack`.
3. **Execution**: through the kernel root-action channel when demoted (`E_NEED_ROOT` with an
   actionable hint when unavailable).
4. **Read-back verification**: `ActiveState` / `UnitFileState` are re-read; a mismatch fails with
   `E_UPSTREAM` — exit code 0 is never treated as success.

Business-critical units (nginx, databases) are not in the protected family but require
`danger_ack: true`. That is a plugin-level decision, not a kernel shape check.

## Why `config.set` is still unavailable

Writing a systemd drop-in needs two kernel capabilities that do not exist yet: a `file_write` class
for `/etc/systemd/system/<unit>.d/` and a `daemon-reload` shape. Without both, the file would be
written but never picked up — so the plugin returns `E_UNSUPPORTED` with the exact remediation path
instead of faking success.

## Security

- **Single input surface**: the unit name, validated against a strict pattern with a length cap;
  globs, path separators, whitespace, `..`, `$()`, backticks, pipes, newlines and option injection
  (`--all`, `-H`) are all rejected.
- **argv, never shell**: every call is `exec.CommandContext(path, args...)`; user input is one argv element.
- **No PATH lookup**: fixed candidates under `/usr/bin`, `/bin`, `/usr/sbin`, `/sbin`.
- **No fake success**: a missing systemd returns `available=false` + `reason` + `hint`, never an empty list.

## Tests

```
internal/svcop/       unit-name validation / state parsing / protected list / Control execution and readback
tests/boundary/       concurrency (-race target) / malformed unit names / injection / option injection
tests/fault/          four classes: kill -9 / timeout / disk full / cgroup pressure
```

See [DETAIL.md](DETAIL.md) (Simplified Chinese) for the full design.
