# AI write tools and the `ai` declaration (issue #44 phase 2)

This file is the written record of the rules the in-app AI's changing tools
follow. It is not compiled; the enforcement lives in `internal/opstools` and
`internal/ai`.

## Plan-first, one execution path

Every write tool in `internal/ai` (`tools_system_write.go`,
`tools_firewall_write.go`, `tools_image_write.go`,
`tools_container_ops_write.go`, `tools_resource_write.go`,
`tools_compose_create.go`) is plan-first:

- without `confirm=true` and `dry_run=false` it returns the exact command and
  the plan, and changes nothing (a dry run may send read-only guards: the
  backend probe, `compose ls`, `ps -a`, `inspect`);
- the real run is an ordinary `proto.OpExec` with `Source=ai` and
  `RequireApproval=true` through `runContainerCommand`; the daemon's policy,
  approval gate and audit trail remain the single path.

Commands are always built by the exported builders of `internal/systemd`,
`internal/cronjobs`, `internal/firewall` and `internal/container` — the same
functions the window's confirmation strip uses — so validation and quoting
cannot drift between the GUI and the model. No new `proto` Op, no bypass.

## The three-state AI participation

`ai: allow | ask | deny` may be declared on a scene (`checks.Meta.AI`, embedded
in packs, profiles and runbooks, top-level JSON key `ai`) and on a runbook step
(`runbook.Step.AI`). Empty means "not declared".

Resolution: a step's `ai` overrides the runbook-level one; the steps combine so
the strictest declaration wins — any deny is deny, else any ask is ask, else
allow — and with no declaration at all the global setting applies
(`ai.policy.participation`, default `ask`). The resolver is
`runbook.AIMode(rb, global)` / `checks.EffectiveAIMode(declared, global)`.

The global value lives in the vault config (`ai.policy.participation`, set on
the AI settings page) and is read through one function,
`opstools.AIParticipation()`, installed by `ai.NewEngineWithMCP` and by the
window when the config loads. `opstools.DecideWrite` turns the effective mode
into a verdict:

- `allow`: dry run allowed; real run allowed (still with `RequireApproval=true`).
- `ask`: dry run allowed; `confirm=true && dry_run=false` refused — a human
  executes it in the window.
- `deny`: refused, dry run or not.

Enforcement points: `opstools.RunbookRun` (shared by the in-app AI and the MCP
server) and every write tool above. Read-only tools (`facts_get`, `check_run`,
`runbook_list`/`runbook_show`, the read-only system/container/k8s tools) are
not restricted.

The MCP process is the thin credential-free proxy and never opens the vault, so
it reads the same function with its default value `ask` unless the host hands it
the configured value in the environment: `HUFU_AI_PARTICIPATION=allow|ask|deny`
(case-insensitive), applied by `mcpcmd.go` before the server starts. The MCP
config the window copies (`复制 MCP 配置`) already carries
`"HUFU_AI_PARTICIPATION": "<current ai.policy.participation>"`; while the vault
is locked the snippet carries `ask`. An unset variable leaves the default `ask`,
and an unknown value is logged on stderr and ignored (the installed mode stays)
— so a typo can never widen the AI's reach. A `runbook_run` with
`dry_run=false` from an external MCP client is therefore refused under `ask`,
allowed under `allow` (still with `RequireApproval`) and refused entirely under
`deny`.

## Hard-coded deny (no declaration can lift it)

These are refused at every entry regardless of any `ai` declaration or the
global setting:

- **critical system services** — `systemd.IsCritical` (`ssh`/`sshd`, the
  network stack, `systemd-logind`/`journald`/`udevd`/`timesyncd`, `dbus`,
  the host firewall, `auditd`): `systemd.WriteCommand` refuses them, and the
  AI service tools and timer tools refuse them before building any command;
- **the vault, secrets and key material** — no AI tool may read or write the
  vault payload, `api_key` values, password refs or private keys, and no such
  tool exists or may be added;
- **audit logs and security policy files** — the audit log, the daemon's
  policy and approval configuration, and the window's command-policy settings
  are never written by an AI tool; no tool may be added for them.

A new AI write tool must go through `aiWriteExecute` (the participation gate)
and `writeRun` (`RequireApproval=true`), and must build its command from an
exported builder rather than a string of its own.
