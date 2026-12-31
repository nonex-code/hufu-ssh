# Hufu (hufu-ssh)

[English](README.en.md) | [中文](README.md)

<img src="internal/gui/assets/logo.svg" width="112" height="112" alt="Hufu: a paper tiger tally on ink, split by an interlocking seam">

**The tallies match; the credentials stay here.**

hufu-ssh — Hufu, the tiger tally — is a single-binary SSH client: a desktop
window, an embedded AI Copilot, a script-facing CLI, an MCP server and the
server (`hufu-ssh serve`) are one program. A tiger tally only worked when its two
halves matched; here the AI side gets nothing but policy-checked limited
operations, while the master password, private keys, login passwords and sudo
passwords live only in the server process and in an Argon2id + AES-256-GCM
encrypted vault. The desktop window is itself a mux client of the server and
holds no credentials: local IPC, remote TLS and the browser WebSocket all send
the same wire frames (hello + NDJSON mux) and use the same op table.

> Pre-1.0. The CLI's JSON shapes and exit codes are already treated as a
> stable contract.

## Features

- **Embedded AI Copilot**: a page tab of the main window (which can also dock
  as the sidebar on the right of the sessions) chats with a configurable model,
  feeds it the current session and host state, lists the commands it ran on its
  own tab, and keeps the conversation across turns; everything it may do is
  bounded by host policy and approvals.
- **One binary**: no arguments opens the window; arguments run the CLI, MCP or
  the server (`serve`).
- **Credentials live only in the server**: the desktop window, CLI, MCP and
  browser are all clients of the server and never read the master password or a
  private key.
- **One protocol, three connections**: local IPC (unix socket / named pipe),
  remote TLS and the browser WebSocket (`serve --web`) send the same wire frames
  and use the same op table; the window starts the embedded server on demand
  when nothing answers on the local endpoint.
- **Real terminal**: the GUI embeds Ghostty's libghostty-vt with alternate
  screen, mouse reporting, bracketed paste, hyperlinks, IME, zoom and
  scrollback. Every release embeds the native library for its platform.
- **Desktop workflow**: draggable tabs that can also be torn out into windows
  of their own, page tabs (settings / server / assets / script library / command policy /
  audit / command completion / approval inbox / monitoring / help / AI Copilot), session groups, local shells
  (PowerShell / cmd / WSL / Git Bash / `$SHELL`), dual-pane SFTP, port
  forwarding and a host monitor.
- **Auditable**: actions and results go to an audit log; AI actions can require
  an approval window.
- **Updates**: manual and automatic checks against GitHub Releases, with
  SHA256 verification before replacing the executable.
- **Bilingual UI**: Chinese, English, or follow the system.

## Install

Download the archive for your platform from
[GitHub Releases](https://github.com/nonex-code/hufu-ssh/releases):

| Platform | File | After extraction |
|---|---|---|
| Windows | `hufu-ssh-<version>-windows-amd64.zip` | `hufu-ssh.exe` + `logo.ico` |
| Linux | `hufu-ssh-<version>-linux-{amd64,arm64}.tar.gz` | `hufu-ssh` + desktop files |
| macOS | `hufu-ssh-<version>-darwin-arm64.tar.gz` | `hufu-ssh.app` + a raw `hufu-ssh` |

Windows: unzip and double-click `hufu-ssh.exe`. Linux: extract and run
`./hufu-ssh`; run `install-icons.sh` for an application-menu icon. macOS: extract
`hufu-ssh.app`; the first open may need Finder → right-click → Open because the
bundle is not signed or notarized. The Windows binary uses the `windowsgui`
subsystem, so double-clicking does not open a console.

## Build

Go 1.27+ (see `go.mod`) and Git. Linux builds need no cgo.

```bash
make build          # build/hufu-ssh(.exe): GUI subsystem, self-contained (embedded terminal library); same as make desktop
make desktop        # same as make build: the window (Windows: GUI subsystem, double-click opens it, no console)
make cli            # build/hufu-ssh-cli(.exe): console subsystem, for the CLI / MCP / serve (same embedded terminal library)
make build-dev      # fast build; terminal library is fetched at runtime
make run            # build and run
make test           # unit + in-process SSH/SFTP e2e + headless UI tests
make vet
make wasm           # browser front end (wasm, ~11.6 MiB gzipped), embedded in the binary
```

`make build` downloads and embeds libghostty-vt for the target platform on the
first run (`MYGO_MIRROR=https://ghproxy.net` if GitHub is blocked).

The program comes in two forms: **`make build` (= `make desktop`) is the GUI
subsystem** (on Windows: double-click opens the window, no console), and
**`make cli` is the console subsystem** (`build/hufu-ssh-cli(.exe)`; stdout/stderr and the master
passphrase prompt work in cmd / PowerShell / mintty, and it embeds the terminal
library too) — use it for the CLI, MCP and `serve`. On other platforms the two
are the same program under a different file name.

`make wasm` compiles the program for `GOOS=js GOARCH=wasm` and, with Go's own
`wasm_exec.js`, gzips both into `internal/webui/dist/` (wasm 45.96 MiB raw /
11.58 MiB gzipped; ~11.59 MiB with `wasm_exec.js`, embedded in the binary);
`hufu-ssh serve --web` is what serves that page to a browser. A
checkout that has not run `make wasm` still builds and runs — the page then says
the front end was not built.

## CLI

```bash
hufu-ssh                      # open the desktop window (same as hufu-ssh gui)
hufu-ssh gui [--vault PATH] [--endpoint ADDR]
hufu-ssh mcp                  # MCP on stdin/stdout, no credentials
hufu-ssh mcp --flat-tools     # flat tool surface: the old 113 separate tools
hufu-ssh serve [--vault PATH] [--endpoint ADDR] [--idle-lock 30m] [--no-idle-lock]
               [--listen ADDR [--allow-remote]] [--web [--web-addr ADDR] [--allow-remote]]
                              # server form: foreground, holds the vault (same as the old daemon)
                              # --listen adds TLS 1.3; --web adds the browser entry (127.0.0.1:7444 by default)
hufu-ssh server embedded [--vault PATH] [--endpoint ADDR] [--idle-lock 30m]
                              # embedded server: zero-config single machine, started on demand
hufu-ssh daemon               # alias (= serve), old scripts keep working
hufu-ssh agent --auto         # alias (= server embedded), what an older client still spawns
hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]
                              # device side: check the pin, then redeem; writes device.key / servers.json (0600)
hufu-ssh server pair --device NAME --kind desktop|cli|mcp|ai|agent
                              --caps a,b --addr HOST:PORT [--data-dir DIR]
                              # server side: issue a one-time pairing URL (10 minute expiry)
hufu-ssh server web-token --device NAME --kind desktop|cli|agent|ai|mcp --caps a,b
                              [--data-dir DIR] [--vault PATH] [--json]
                              # server side: issue a browser bearer token (only its SHA-256 is stored; re-issuing for the same device rotates it)
hufu-ssh server device list | revoke <id> [--data-dir DIR]
                              # server side: the device ledger / revoke one device (live at its next handshake)
hufu-ssh server --print-unit systemd|launchd|windows [--vault PATH] [--endpoint ADDR]
                              # print the service unit text only (systemd / launchd / Windows)
hufu-ssh server backup --out FILE [--data-dir DIR] [--no-ai-sessions] [--no-facts] [--monitor-days N]
                              # server side: pack the data directory (vault ciphertext, server.json, audit, policies, runbooks, scheduler, sessions, facts, monitor)
hufu-ssh server restore FILE --data-dir DIR [--force]
                              # server side: verify against the MANIFEST, then restore (0700/0600); the reply carries the server_key note
hufu-ssh init [--vault PATH] [--force]
hufu-ssh passwd [--vault PATH] [--endpoint ADDR]
hufu-ssh config show|edit|import
hufu-ssh audit query [--since S] [--until S] [--host H] [--actor A] [--source S]
                     [--op O] [--tool T] [--session S] [--result ok|failed|denied]
                     [--device D] [--format json|jsonl|csv] [--limit N] [--cursor C]
                     [--audit-log PATH] [--out FILE]
                              # read the local audit trail (no vault unlock, no daemon); csv is 19 columns
hufu-ssh doctor [--json] [--strict]
                              # self-check: version, paths, endpoint, audit/log rotation, webhook state (always unknown today)
                              # --strict exits 1 only when a check failed; the default stays 0
hufu-ssh hosts
hufu-ssh ping <host>
hufu-ssh monitor <host>       # health snapshot (same JSON as ssh_health)
hufu-ssh monitor history <host> [--since 6h] [--until 1h] [--step 1m]
                             [--range 1h|24h|7d|all] [--purge]
                              # read the history saved under ~/.hufu-ssh/monitor; --purge deletes it (approval-gated)
hufu-ssh cluster ls [--endpoint ADDR]
hufu-ssh cluster show <name> [--endpoint ADDR]
hufu-ssh cluster monitor <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
                              # one snapshot per member concurrently, printed as the cluster monitor matrix (JSON)
hufu-ssh cluster diff <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
                              # compare five facts across the members (os.id / os.version_id / os.kernel / os.arch / sshd.version), printed as JSON
hufu-ssh cluster run <cluster> (--cmd "<command>" | --runbook <id|file>) [--dry-run]
                              [--concurrency N] [--fail-fast] [--batch-size N] [--pause S]
                              [--timeout S] [--report-dir DIR] [--endpoint ADDR]
                              # run one shell command or one library runbook on every member, printed as the batch matrix (JSON)
hufu-ssh exec <host> [--sudo] [--pty] [--tail] [--workdir DIR] [--timeout S] -- <cmd...>
hufu-ssh upload <host> <local> <remote> [--mkdir] [--verify]
hufu-ssh download <host> <remote> <local> [--verify]
hufu-ssh version
```

Except `version` and `help`, every reply is one JSON object on stdout;
diagnostics go to stderr.

| exit | meaning |
|---|---|
| 0 | success |
| 1 | usage / config error |
| 2 | unlock, connect, auth or host key failure |
| 3 | remote command returned non-zero |
| 4 | transfer or checksum failure |
| 5 | blocked by policy |
| 6 | daemon unavailable |
| 124 | timeout |

Newer error codes follow the same table: `config_stale`, `session_gone`, `not_writer` and `approval_already_decided` are **1**, and **any other code that is not listed falls through to the default 1**; `unlock_required` (the vault is locked and nobody can be asked for the master passphrase) is **2**; `approval_timeout` and `timeout` are **124**; `approval_unavailable` and `approval_denied` are **5**.

**Cluster tasks (`cluster run`)**: runs one shell command or one library runbook
on every member of a cluster. Give exactly one of `--cmd` and `--runbook`;
`--dry-run` applies to `--runbook` only (with `--cmd` it is a usage error) and
runs the read-only guards only; `--concurrency` is how many hosts run at once,
default 5 (0 or less means the default, more than 32 is clamped to 32);
`--fail-fast` stops dispatching new hosts after the first failure;
`--batch-size N` splits the members into waves (0 = one wave, more than 0 = hosts
per wave) and `--pause S` waits that many seconds between waves (a fraction is
allowed, such as `0.5`); `--timeout S` is a **per-host** budget, 20 seconds by
default (0 or less, or more than 300, is a usage error); `--report-dir DIR`
saves the per-host runbook reports. The answer is one JSON object:
`{"cluster", "task_id", …BatchReport}` — `targets`, `results` (one row per host
with `host` / `status` / `exit_code` / `stdout` / `stderr` / `error_code` /
`error` / `duration_ms`), `duration_ms`, plus `batch_size` / `pause_between_ms`
when `--batch-size` was used; a runbook row's `stdout` is a short summary (first
line `结果：ok|failed|blocked`, then one line per step, `#index name state`). The
exit code follows the table above: 0 when no row failed; 5 when every failed row
was a denial (approval, policy, path, elevation); 3 for any other failure (a
denial beside a real failure also counts as 3); 1 for an unknown cluster or a
usage error. A cluster that exists but has no members is not an error — nothing
is sent, `targets` and `results` are empty arrays and the exit code is 0. Each
host gets one or more ordinary `OpExec` requests: a command task carries `Tool`
`cluster_run`, runbook steps `runbook_step` and the facts collection
`runbook_facts`, and `SessionID` is the task id `cluster-<name>-<UTC timestamp>`
(for a runbook, per host `<task_id>-<host>`), so an audit reader sees the whole
round as one trace; a runbook's real step still asks for human approval (the
same as `hufu-ssh run`), while `--dry-run` runs only the read-only guards. The
per-host `--timeout` also travels with the request to the daemon
(`Request.Timeout`, rounded up to whole seconds), so a command that runs past it
is aborted on the daemon side and comes back as a timeout row carrying the
output it had — not merely a client that stopped waiting.

**Cluster diff (`cluster diff`)**: compares five facts across a cluster's
members: `os.id`, `os.version_id`, `os.kernel`, `os.arch`, `sshd.version`.
Each member is read with one read-only facts collection (`Tool`
`cluster_diff_facts`, session id `cluster-<name>-<UTC timestamp>-<host>`);
`--concurrency` defaults to 5 (clamped to 32), `--timeout` is the per-host
budget, default 60 seconds (1..300), and travels to the daemon with the
request. The answer is `{ok, cluster, hosts, failed, fields[{name, same,
values{host: value}}], started_at, duration_ms}` — `same` means the
non-empty values reported collapse to one distinct value (nobody reporting
is false; a host that did not answer writes "" and does not vote). A host
that failed lands in `failed` and turns `ok` false while the command still
exits 0; an unknown cluster or a usage error exits 1; an empty cluster
sends nothing: `hosts` empty, all five fields present, `ok` true.

## Desktop app

```
┌───────────────────────────────────────────────────────────────┐
│ [⌂] ●prod × ▣+                                  ⌗  ⧉ ☾ ⚙ 🔒  │
├───────────────────────────────────────────────────────────────┤
│ prod  ✓connected                    _  📁  ⇄  ◔  ⧉  ✎        │
│ prod $ ls                                                     │
└───────────────────────────────────────────────────────────────┘
```

- **Tabs**: several sessions per host; drag to reorder, drop on the left/right
  half of another tab to insert before/after, drop on `+` to move to the end.
- **Page tabs**: the eleven pages — 设置 (settings) / 服务端 (server) / 资产 (assets) / 脚本库 (script library) / 命令策略 (command policy) / 审计 (audit) / 命令补全 (command completion) / 审批收件箱 (approval inbox) / 监控 (monitoring) / 帮助 (help) / AI Copilot (the last one sits on the menu row only when AI is configured) — are page tabs of the main window (icon + title + ✕), after the session
  tabs; they no longer each open a window of their own. The menu-row button and the page tab of a page share its icon: 设置 gear, 服务端 server, 资产 stack, 脚本库 script, 命令策略 shield, 审计 audit, 命令补全 keyboard, 审批收件箱 inbox, 监控 gauge, 帮助 help, AI Copilot bot. Its
  button or shortcut opens the page, and each page has exactly one tab: a second click
  only brings the open tab to the front. With a page in front the content area
  is that page and the window title reads `hufu-ssh — <page>` (the AI side panel
  belongs to the session side and is not drawn then). `Esc` steps back to the
  sessions and leaves the page tab open (the 资产 (assets) page clears its filters
  first). `Ctrl+Tab` / `Ctrl+Shift+Tab` cycle the start page, the session tabs
  and then the page tabs (in the order they were opened), back to the start
  page; `Ctrl+Alt+digit` picks session n only (page tabs have no number: with
  a page in front it leaves the page and shows that session); `Ctrl+Shift+W` closes the tab in front — the page tab when a
  page is in front, the session tab otherwise; `Ctrl+Shift+T` (home) likewise
  leaves a page in front and shows the start page, keeping the page tab. The ✕
  closes the page tab; the
  page's own state stays on the app, so opening it again shows what it showed
  before (closing the last place showing it runs the page's own cleanup, see
  the next bullet).
- **One workspace per server**: the tab strip shows only the current server's
  sessions and page tabs; switching servers swaps that server's page tabs, its
  open rows and each page's view state — the settings tab in front, the assets
  page's search / tag and group filters / selected hosts / open row, that
  server's host catalogue and audit trail, the script library's chosen script
  together with that server's host status document (`ops-status`, over
  `ops_status_get` / `ops_status_save`) and its user runbooks, the bulk
  dialog's report, the cluster matrix and run report, and the completer page's
  armed choice — and coming back restores them. A host read, a bulk run, a
  cluster matrix read or a cluster run still in flight stays on the server it
  was started on (its requests travel on that server's connection and the
  answer lands only in that server's state), and is still there when you come
  back.
- **Server page (pairing, switching, unpairing)**: the 服务端 button in the first
  group of the menu row (server icon, **no shortcut**) opens the 服务端 page tab of
  the main window, which **replaces the old Overview page**: the embedded server of
  this machine (**built in**, always the first row) and every remote server this
  device has paired with are one list, one row each
  (server name + state word + waiting approvals when this device holds `approve` +
  a 当前 mark on the one in front); a click opens that row's details right under it
  (address — 本机 IPC 端点 for the embedded one — / kind (本机内嵌 or TLS 远端) / server
  ID / device (name · device id) / paired at / this device's capabilities / waiting
  approvals) with the actions 设为当前服务端, 重连 (every row that needs
  reconnecting has it) and 解除配对 (paired servers only: the first click turns it
  in place into 确认解除配对 / 取消 and the second one drops that entry from
  `servers.json` — `pairing.RemoveServer`, written atomically and idempotent — while
  `device.key` stays; unpairing the current server lands the window on the built-in
  server), one row open at a time. The header is the title 服务端 plus 添加服务端…
  and 重连 (when the current server needs reconnecting; the built-in server is the
  list's first row, switched to by choosing that row, so the header carries no
  separate 使用本机内嵌 button): 添加服务端… unfolds the pairing
  form right under the button row (pairing URL `hufu-pair://…` + an optional device
  name + 配对 / 取消, with failures and success written inside the form). The pairing
  client is the same implementation `hufu-ssh connect` uses (`PairClient` in
  `internal/pairing`), and it writes `device.key` and `servers.json` only after the
  server accepts. The page is client-local: it opens with no server, offline, with the
  vault locked and without the `read` capability. The home tab no longer carries
  the 当前服务端 and 全部服务端 blocks — just the status/flash line, the local shell row
  and the host list.
- **Server picker (left end of the menu row)**: one button (server glyph in the
  state colour + the current server's name + waiting approvals + ▾) whose menu
  reads, top to bottom: two **information rows that cannot be clicked** (本设备权能：…
  and 连接：<state> · N hosts · N waiting approvals) → a separator → one row per
  server (state word · name, ticked on the current one; the built-in server is one
  of these rows, first in the list; a click switches) → a
  separator → 管理服务端… (opens the server page), 添加服务端… (opens the server page
  with the pairing form unfolded) and 重连 (when the current server needs it). With no server at
  all, the status band's 添加服务端… opens the server page with the pairing form
  unfolded too.
- **Tearing a tab out**: drag a session tab or a page tab out of the main
  window (let go outside it) and a window of its own opens with that one tab —
  a session window shows only that terminal (no split panes and no files /
  forwards / monitor / containers / system / script panes), a page window that
  page — and the tab leaves the main window. The detached window's header is
  the tab's name and a ✕: closing it closes the session as a tab would.
  Closing a page window runs the page's own cleanup, as closing its tab does,
  when the page is shown nowhere else (the snapshot read and the run in flight
  are cancelled, the half-typed master password form is dropped, the help view is destroyed);
  the page's own state (current settings page, filters, the picked cluster or
  script) stays, and opening it from the menu again is a new tab. A page torn
  out and then opened again from the menu is in two places at once: closing one
  of them keeps its state, and the last one runs the cleanup. A torn-out tab
  cannot be dragged back to merge; closing
  the main window closes them too, and a detached session is invisible to the
  main window's `Ctrl+Tab`, `Ctrl+Alt+digit` and `F5`. Letting go inside the
  window is a drag that dropped nothing.
- **Tab split**: `Ctrl+Shift+\` (left/right) and `Ctrl+Shift+-` (top/bottom)
  split the content area into two panes: the tab in front keeps one pane and
  the other starts on the new-tab page, keyboard ready (the 分屏 menu on a
  session tab's toolbar and a session tab's right-click menu are the same
  entry); `Ctrl+Alt+Shift+arrows` or a click switches panes, `Ctrl+Shift+M`
  enlarges / restores the active pane, and `Ctrl+Shift+X` closes the split
  (only that pane goes: the tab stays on the strip and the session is not
  closed). It is the tabs that are split, not a session: one tab sits in one
  pane at a time, the global strip is unchanged and the tab in the active pane
  is the active tab (`Esc` / `Ctrl+Tab` / `Ctrl+Shift+W` work as before); while
  split each pane carries a thin bar (icon + title + `▾` to pick that pane's
  tab + `✕` to close it), the divider drags and a double click resets it to
  half; closing or tearing out a tab that sits in a pane takes that pane away
  and the other tab fills the area; the AI sidebar is not drawn while split.
- **Local shells**: the home page and `+` menu open a local shell. Windows
  detects PowerShell 7, Windows PowerShell, cmd, Git Bash/MSYS and installed
  WSL distributions; macOS/Linux detect `$SHELL`, zsh, bash, fish, nushell,
  elvish and xonsh. `HUFU_LOCAL_SHELLS` adds custom entries. Local sessions
  never touch the server or the vault. Local shell tabs also intercept and draw
  `mdview` / `xup` / `xdn` in the terminal (paths are read as that shell sees
  them; cmd / PowerShell cannot report their working directory, so relative
  paths are refused), and they have command completion too.
- **ZMODEM (remote `sz` / `rz`)**: with lrzsz installed on the remote host,
  typing `sz file` in the terminal downloads it and `rz` uploads files — the
  protocol rides the terminal's own byte stream, so no extra port is needed.
  On `sz` the window asks for a directory (the system dialog) and reports
  「正在接收 … 42%」 / 「已保存到 …」 in the terminal; `rz` opens a multi-file
  picker and the files land in the remote working directory. The protocol
  bytes never reach the screen, nothing is modal and no second window opens;
  `Ctrl+C` cancels (the remote gets ZMODEM's cancel); one transfer per tab at a
  time; only the common 16-bit CRC path, no resume; the names a sender proposes
  are cleaned (no path, no `..`, no control characters) so a file never lands
  outside the chosen directory; a browser has no file dialogs, so this works in
  the desktop window only.
- **Command completion**: works in remote sessions and local shell tabs alike.
  The candidate panel floats inside the terminal, pinned to the input line (the
  cursor) and following it as you type; near the bottom of the window it flips
  above the input line. It has a background, a border and a hint line at the
  top — `Ctrl+1…8 or click to accept · Tab stays with the shell` — and the
  candidates are numbered 1–8: `Ctrl+1`…`Ctrl+8` accepts candidate n, or click
  a candidate row to accept it (the keyboard returns to the terminal). The
  panel never takes the keyboard focus — the terminal keeps it, and every key
  the shell needs, `Tab`, `↑` / `↓`, `←` / `→`, `Esc`, Enter and printable
  characters, is passed straight through; `Tab` stays the shell's own
  completion. Candidates appear from the first character typed (prefix matches
  first; after a space it completes the next argument token; word-start,
  substring and one-typo matches need 3+ characters): they come from the
  server's records (`completer_records_get`, per host, read on demand: a host's
  records are fetched when a session or the completion page shows that host;
  every command typed is written back with `completer_record_add`), the shell's own
  history files (`~/.bash_history`, `~/.zsh_history`, `$HISTFILE` — hints only,
  lower weight, scrubbed the same way, never written to the server's records), and a
  **built-in table of common commands** (cd / ls / cat / grep / ssh / scp /
  tar / git / docker / kubectl / systemctl / journalctl / curl / sudo /
  python3 and dozens more; it starts at the second character typed and always
  ranks behind the server's records and the shell history, is never written
  to disk or to the records), so a host with no history yet can complete too.
  Completion writes **one command only**: a guessed match (word-start,
  substring, one typo) is only looked for in the first word of the line (the
  command name), and accepting it backs over the typed word and writes just
  that command name — a whole recorded command is never swapped in; once a
  space is typed the line is an argument context and no whole-command
  candidate is offered, only records sharing the typed prefix continue it (a
  prefix match still appends the rest, what was typed is never replaced).
  After moving with arrow keys or pressing `Tab`, typing again reads the draft back
  off the screen and completion resumes (accepting replaces the whole line).
  See the 「命令补全」 section of the help page (`internal/gui/helpdoc`).
- **Containers**: the 「容器」 (Containers) pane of the session toolbar has
  eight sub views — 容器 (containers) / 概览 (overview) / 镜像 (images) / Compose /
  K8s / 网络 (networks) / 存储卷 (volumes) / 配置 (configs). When two or more
  runnable runtimes are found the header offers a runtime switch (docker /
  podman / nerdctl; `kubectl` is not a container runtime and is not in the
  switch). The overview is read-only: `docker info` / `podman info` + `system
  df`, and `kubectl cluster-info` / `get nodes` / `get pods -A`. The images sub
  view pulls, searches, imports (a file on the host, or a local file uploaded
  first then `load -i`), builds, prunes the build cache or images, and offers
  per-image push, update (pull the same reference again), save, tag and remove.
  The Compose sub view can create a project: write `<dir>/docker-compose.yml`
  (the content travels as base64, never parsed by a shell) and then `up -d`,
  showing the target path and command first; save-only is also available. The
  containers sub view creates (`run -d` form), imports, upgrades, edits
  (`update` for restart policy / CPU / memory, `rename`), commits and backs up
  (`export`) a container. Every write is "show the exact command → confirm →
  approve → run"; an upgrade reads the container back with a read-only
  `inspect` and then does pull + stop + rm + run, and settings that cannot be
  restored exactly (healthcheck, compose-managed containers, containers created
  by image ID, privileged / custom network / resource limits / log driver, ...)
  are refused with the reasons listed. The header's 「更新于」 (updated) stamp follows each sub view's own read clock; it says 读取中… while reading and 执行中… while a confirmed write is on its way; the containers table's 创建 (created) column shows the date only (the full stamp is in the tooltip); a row is a list entry only and ends in a fold marker (折叠 ▸ / 展开 ▾); a click opens its action panel right under the row (启动 / 停止 / 重启 / 删除 / 更多 plus 日志 — the same expand style as schedules / services / firewall rules), a second click folding it again, one row open at a time; 更多 opens that container's operations card (edit / upgrade / commit / back up) inside the panel, so it no longer takes the page; the K8s table is list entries only too — a click opens the panel under the row, with buttons per kind (pods: 日志 / describe / 删除; services: describe / 删除; daemonsets adds 滚动重启; deployments / statefulsets also 扩缩容; 日志 and describe draw their output in the panel on demand); the Compose project table is entries only as well — a click opens the panel under the row (ps / 日志 / up -d / down / 重启, with ps and 日志 drawing their output there on demand); 新建编排 (new stack) and 按目录操作 (operate by directory) are one card; the 创建容器 / 导入容器 forms are capped at 55% of the page and scroll inside themselves (below 780px tall they take the page and the list steps aside); a long confirm-strip command wraps up to three lines; the log appears inside that panel only after 日志 is pressed (capped height, scrolls inside itself) and there is no log card at the bottom of the page any more; an error shows where it happened — an invalid form in its own form card, a container operations card error in that card, a failed log read in that row's log block, a refused Compose project in that project's panel, and on the images / K8s sub views the reason of a row action, a pull from the search results or an input that opens under the row (export path, new tag, replica count) is stated in that row's panel or its own form, the input staying open when it is refused — while the header error line keeps only a whole-page read failure and a confirmed write that failed on the host; a resource card says 读取中… once, in its head. See the 「容器与集群」 section of
  the help page (`internal/gui/helpdoc`).
- **System**: the 「系统」 (System) button on the session toolbar (not on local
  shell tabs) reads this session's host and has three sub views: 定时任务
  (schedules — the add form comes first, with its write plan and result right
  under it, then **one 定时任务 list**: the user's crontab entries (`crontab -l`)
  followed by the `systemctl list-timers` timers, columns 来源 / 计划或下次触发 /
  命令或 unit / 状态, a fold marker ▸/▾ at the end of each row; a click opens that
  row's panel right under it, one row at a time. A crontab row's panel explains
  that deleting writes the whole crontab back without that line (comments and
  SHELL/PATH kept) and offers a danger-coloured 删除 — the new crontab and the
  exact command are shown on the page's confirmation strip and the whole file
  goes back as base64 on confirm; after a failed re-read the row says 只读 and
  offers no button. A timer row's panel is that `list-timers` row (NEXT / LEFT /
  LAST / PASSED / UNIT / ACTIVATES) with 启动 / 停止 / 启用 / 禁用 / 立即触发
  <service> (stop and disable are danger-coloured) and the last 执行结果;
  folding the row, opening another row, refreshing or re-reading drops an armed
  systemctl action with its confirmation strip (another sub view simply does not
  draw that strip)), 防火墙 (firewall — read-only
  probe of firewalld / ufw / nftables / iptables; **firewalld and ufw rules are
  a table, one row per rule** (动作 / 端口或目标 / 来源 / 备注, fold marker ▸/▾), a
  click opens the rule text and a danger-coloured **删除这条规则** under the row:
  the delete plan's command is shown first (firewalld `--remove-port` /
  `--remove-service` / `--remove-interface` / `--remove-rich-rule` plus
  `--reload`; ufw `ufw delete …`), then 准备执行 arms the confirmation strip and
  确认 sends it through approval; a ufw forward (FWD) rule and a rule that does
  not map to fields a command can be rebuilt from are shown read-only with the
  reason. Only these two backends also get an open / close port form; nftables
  and iptables are read-only), 服务
  (services — `systemctl list-units` list with a filter; a row is a list entry only and ends in a fold marker
  (折叠 ▸ / 展开 ▾); a click opens that unit's panel right under the row, a
  second click folding it again, one row open at a time; the panel holds
  启动 / 停止 / 重启 / 重载 / 启用 / 禁用 with the 同时立即生效（--now） switch (only enable /
  disable carry `--now`) plus the 查看详情 and 日志 buttons, which draw the eleven
  `systemctl show` properties and the last 200 `journalctl` lines on demand
  (capped height, scrolls inside itself; press again to close). A critical
  system service gets no write action
  at all — ssh / sshd, network / networking / NetworkManager /
  systemd-networkd / systemd-resolved, systemd-logind / systemd-journald /
  systemd-udevd / systemd-timesyncd, dbus / dbus-broker, firewalld / ufw /
  nftables / iptables, auditd: the open panel draws no write buttons and no
  --now switch and only says 关键系统服务不在此处操作，请在终端自行处理 (查看详情 and 日志
  stay — they only read), and the function that builds the command refuses too). Writes again
  go "show the exact command → confirm → approve → run". The header carries one summary line per sub view (schedules `crontab N 条 · timers M 个`, firewall `当前生效的：…`, services `共 N 个服务 · 失败 M 个`), the page scrolls as one layer, the three sub views share one confirmation strip pinned under the page (switching sub views never shows another one's strip), destructive actions (writing the whole crontab and deleting an entry, deleting a firewall rule, changing a port rule, stopping / disabling a timer, stopping / disabling a service) are drawn in the danger colour, the confirm button is disabled and says 执行中… while the command is in flight, and a finished action reports 写入结果 / 执行结果 / 已执行：命令; the header says 读取中… while a read is in flight; long host names and unit names elide with the full text in a tooltip. See the 「运维脚本」 section
  of the help page (`internal/gui/helpdoc`).
- **Assets page (the former server manager)**: grouped list (the cluster sections sit at the top of the list — see the next bullet); **at a window 960 DIP wide or more it is two columns**: the list on the left (cluster sections, groups, host rows — a click selects a host) and a fixed 440 DIP right pane (its own scroll, a hairline between) with the selected host's details (alias plus badges, 地址 / 用户 / 认证 / 分组 / 标签 / 备注 / 收藏 / 转发 / 最近连接; an empty group reads 未分组, other empty values a dash) and its actions (连接 / 编辑 / 移到分组 / 删除, with delete confirmed in a strip under those buttons); with nothing selected the pane says 左边选一台服务器，这里显示它的详情和操作 (closing the page tab, or the window it was torn out into, forgets the selection and an armed delete); **in a narrow window (below 960) the list lists entries only and a click opens the row's panel right under it** (the same expand style as containers / services / schedules, one row open at a time): each host is two lines (alias + ★ + auth pill + 已连接 / `user@addr` + tags + notes + 上次连接 X) with a fold marker at the end, and the panel under it holds 连接 (the one filled primary button), edit, move to group and delete (pressing delete pops no dialog: an in-page confirmation bar opens in that row's panel — 将执行：删除连接 <alias>, the consequence, a danger 确认删除 / 取消); a group header carries the select-all checkbox and the fold marker ▸/▾, and clicking the rest of the header opens 添加服务器 / 重命名分组 / 解散分组 (danger) under it, with dissolving confirmed in an in-page bar under those buttons; an empty group's row opens 添加服务器; filters and selection each take their own row (the search box takes the free width and Enter connects when exactly one host is left; `Esc` clears filters first and a second press steps back to the session area without closing the tab; 批量执行 / 批量传输 are disabled while nothing is selected); the error banner can be dismissed with 关闭提示, the empty state names the next step, and a folded group says 已折叠. Groups can be renamed or dissolved, empty groups stay, and the group order lives in `defaults.groups`.
- **Clusters and cluster monitoring**: a cluster is not a page of its own and has
  no menu button: each cluster the vault's `clusters` define is a **cluster
  section** at the top of the 「资产」 (assets) page tab (opened from the first
  group of the menu row: the 资产 button, or `Ctrl+Shift+S`), above the host groups. Under a small 集群 heading the
  line reads 成员来自配置的 clusters；展开一个集群看它的监控矩阵与运行; each cluster has
  one header row (the whole row clicks): a fold marker ▸/▾, the cluster name, a count
  pill with `N 个成员`, a health summary badge (未读取 / 读取中… / 正常 n · 警告 n ·
  告警 n · 错误 n, coloured by the worst state), the roles and the notes. All
  sections start folded and only one is open at a time; opening another (or
  folding this one) cancels the snapshot read and the run in flight and drops
  what was read. An open section shows, in order, the monitor matrix, the
  cluster's member hosts as the manager's own rows (连接 / 编辑 / 移到分组 / 删除 and
  the selection box; the same host also stands in its host group, each row on
  its own), and — when it has members — the 运行 · <cluster> panel. Clusters come
  from the vault's `clusters` (explicit members plus the `tags` / `group` /
  `keyword` selector — see the configuration section); while a filter is active
  a cluster with no matching member hides its section, except the one that is
  open. The matrix header carries 「监控矩阵 · <cluster>」, the member count,
  上次刷新 HH:MM:SS and 刷新 / 导出 JSON / 导出 CSV (written as
  `cluster-<name>-<time>.json|csv`: `{cluster, rows}` or one CSV line per host);
  the columns are host / status (正常 / 警告 / 告警 / 错误) / CPU% / memory% / disk% /
  load1 / alert count. Every member's health snapshot is read concurrently (at
  most 5 at a time, 20 s for the whole read; a member that cannot be read gets
  the 错误 row with its reason and does not hold the others up). A click opens
  that host's detail under its row (status, most severe level, alerts and their
  list, read time); one row at a time, a second click folds it. The 运行 panel:
  the task is either 命令行 (a single-line input) or 脚本库脚本 (picked from the
  runbook library, title and id shown); runbook mode adds a
  `dry-run（只跑只读守卫）` checkbox, checked by default; 并发上限 goes 1..32
  (default 5), 失败策略 is 继续 | 立刻停 (default 继续), and 运行 stays disabled while
  the task is empty, the cluster has no members or a run is in flight. A run in
  flight shows 运行中 n/m… — n counts the hosts dispatched so far, there is no
  live output stream — and 取消: cancelling stops waiting for this run only, the
  requests already sent are aborted on the daemon side by each host's 20-second
  `Request.Timeout`, and the hosts that never started or were still in flight
  come back as 已取消 (cancelled, not failed) while finished rows stay on
  screen; folding the cluster, opening another one or closing the 「资产」 page
  tab cancels too. The result matrix has host / status (成功 / 失败 / 跳过 / 已取消,
  green / red / grey) / exit code / summary; a click opens stdout, stderr, the
  error and the duration under that row, one row at a time. Above the rows sit
  the summary line N 台：x 成功，y 失败 (plus ，z 跳过 when anything was skipped
  or cancelled), 重试失败的 (re-runs only the hosts that really failed — skipped
  and cancelled rows are left out — and merges the retry rows back in place),
  导出结果 JSON (the `BatchReport` itself) and 导出结果 CSV (eight columns:
  host,status,exit_code,error_code,error,duration_ms,stdout,stderr), written as
  `cluster-run-<name>-<time>.json|csv`. A run goes through the same `OpExec`
  path, approval gate and audit trail as the CLI (source `gui`), so a runbook's
  real step asks for human approval here too. The sections live inside the
  「资产」 page (its tab, or the window it was torn out into). On the command
  line: `hufu-ssh cluster ls|show|monitor|run`.
- **Files**: dual-pane SFTP with upload/download, mkdir, rename, delete,
  permissions and a transfer queue; deleting (toolbar, context menu or the
  Delete key) pops no dialog — an in-page confirmation bar opens under that
  pane's toolbar (将执行, the consequence, a danger 确认删除 / 取消) and folds
  away when the selection or directory changes.
- **Forwarding**: local/remote/dynamic tunnels, started with a session and
  shown with their status and errors; an open tunnel is one row and a click
  opens the panel under it with 停止 (a tunnel it may stop) or 这条转发来自这台主机的配置，不在这里停止.
- **Monitor**: load, memory, disk, processes and logged-in users with
  80%/90% warning colours.
- **Script library page (maintenance only)**: the 「脚本库」 button on the title
  bar menu row (or `Ctrl+Shift+6`) opens the 脚本库 page tab in the main window's
  tab strip (one tab only; it is not a mode of the session toolbar; `Esc` steps
  back to the sessions and leaves the tab open, and dragging it out makes it a
  window of its own). It is a plain button (no status dot, no right-click
  menu), and neither the server manager row nor the session tab's right-click
  menu carries a 「运维…」 / 「对这台主机运维…」 entry any more. The page has **no
  host drop-down, never connects to a host, collects nothing and has no run
  button at all** (its header says 「只维护脚本：执行在会话的「脚本」页」). Under the
  header sit the category chips (全部 + 体检 / 巡检 / 合规 / 升级 / 漏洞 / 加固 / 账号 /
  自定义) and a search box (title / id / description / tags), then the scripts
  read as **a list on the left, the definition on the right**: at a row width
  of 720 or more (roughly a window 760 wide) the left column is a fixed 300
  list of scripts — one row each, scrolling on its own, its title, one sentence
  and the category / source / AI badge pills and `N 条检查` / `N 个策略包` / `N 步` —
  and the right column is the selected script's full definition with its
  editors, scrolling on its own; a click on a row selects it and the definition
  appears beside it at once (there is no 查看完整定义 / 收起 button any more), and
  the actions (导出 JSON / 复制为自定义 / 编辑 / 删除) sit above the definition so
  they stay in sight. Below that width it falls back to one column with the
  selected definition right under its row (an
  editor opened from the definition sits in front of it; with no script
  selected, an import-JSON or new editor opened from the header sits above the
  list). The page has no window or minimum size of its own; torn out into a
  window of its own the smallest is 560×420, which is still the one column.
  The rows come from the
  packs, profiles and runbooks on this machine (one row per object, no hardcoded
  list; a pack wins over a profile of the same id, and a `*-post` pack is a
  runbook's closing re-check with no row of its own — still selectable under
  直接做). The definition gives the category, the source (内置·只读 / 自定义 /
  工作区·只读), the AI badge, tags, applies_to and the definition itself: a pack lists every check (id, title, severity,
  `path op value`; `all` / `any` children indented) + raw JSON, a profile its
  member packs + raw JSON, a runbook the very same full definition the pane
  previews (per-step args, dry and real script previews, backup and rollback,
  checks, facts sections, on_failure, raw JSON). The page creates
  (新建自定义流程 / 新建自定义策略包 / 导入 JSON) and copies (复制为自定义), and —
  for custom objects in the user directory only — edits and deletes
  (`~/.hufu-ssh/policies/<id>.json`, `~/.hufu-ssh/runbooks/<id>.json`; built-in
  and project-level ones are read-only, and a delete asks for 确认删除 again).
  The JSON editors validate first and only then write atomically, with Chinese
  error messages; 导出 JSON writes the document to
  `~/.hufu-ssh/exports/script-<id>-<time>.json`.
- **Command policy page (on the title bar, not in Settings)**: the 「命令策略」
  button (shield icon) in the tools group of the menu row opens the 命令策略 page
  tab (one tab only). The page has four parts: **built-in policies** grouped and
  ticked (a tick takes effect at once; the default set is just the 4 `block`
  ones; 「恢复默认」 writes the ticks back to the default set, i.e. `enabled`
  back to `null`), **your own rules** (block and review lists, each row with ✕ to
  delete it), **add a rule** (command / argument / path inputs plus block or
  review; all three empty is refused right on the page), and a note on **what a
  rule matches**. Changes are written straight into the vault's
  `defaults.policy` (a failed save is shown at the top of the page), and
  `hufu-ssh config edit` still works too.
- **Session 「脚本」 pane (run + result)**: the 脚本 button in the session toolbar
  (beside 文件 / 转发 / 详情 / 容器 / 系统; a local shell shows none of these mode
  buttons) runs scripts on the tab's host and shows the result on the same
  screen. The fixed header is the host, the 「脚本：<name>」 picker (every script,
  built-in and custom, grouped by category, filterable and searchable, each item
  showing its name, category / source / AI badge pills, its count and this
  host's last run — **a script's name is its own title**) and 直接做 (pick any
  pack / profile or one `ssh_safe_*` safe action without a preset script).
  Assessment scripts (pack / profile): 运行脚本 collects the facts read-only and
  evaluates them (default pack `ssh-baseline`); 用上次采集离线复算 does not reach
  the host and is marked 基于缓存事实. The result is on the same screen: the
  verdict banner (正常 / 需注意 / 有风险 + pass / fail / warn / skip counts + time),
  the counts card (filters all / failures only / warnings only / skipped only,
  passes folded by default), the 「上次 vs 本次」 card under the counts (新失败 N /
  已修复 N; first run says 第一次体检, another target is not compared) and the
  fail → warn → skip → pass list (verdict pill + Chinese title + check id + plain
  evidence; 查看详情 unfolds the raw condition string; 一键整改 only where the
  finding maps to an action, opening the safe-action form / plan or the
  runbook preview right under that finding row, one row at a time). Runbooks: stage bar 预览 → 试运行 → 确认
  → 真实运行 → 报告, a preview with 查看完整定义, a dry run that only runs the
  read-only guards, and a real run armed through the confirm strip pinned at the
  bottom of the pane (「确认真实运行：…」 → 确认执行). 直接做 with a safe action:
  stage bar 计划 → 只读预检 → 确认 → 执行 → 复检 — a Chinese-labelled form →
  计划（Plan） in three Chinese sentences → the 只读预检（guard）card → the pinned
  confirm strip → 执行结果 (first 12 lines, expandable) → 体检一次 re-checking
  with the same pack and marking what changed; editing the form drops the old
  plan.
  The result zone sits on the same screen: 导出报告… (`ops-report-<host>-<time>.md`),
  导出快照 (`ops-facts-<host>-<time>.json`), 查看事实 / 收起事实 (the five grouped cards open right under this row of
  buttons, with the listening sockets annotated with the service listening
  there; an export's full path is written here too) and 只读采集事实, plus the 体检趋势 mini bar (red / amber / green / grey, click it to
  unfold the history list, with 「上次体检：失败 N · 警告 N · X 前」 and
  导出历史报告… written to `~/.hufu-ssh/exports/ops-history-<host>-<time>.md`).
  Each host's last conclusion and time, its last six changing actions, its last
  20 checkups (`ops-status.json` v3; only a real check that collected facts
  appends — 用上次采集离线复算 does not; v1 / v2 files migrate on load) and each
  script's last run (verdict and time) survive a restart in
  `~/.hufu-ssh/ops-status.json` (file version 3); 「已修复」 counts only a check
  that failed last time and passes now, and a run of another pack / profile is
  not compared. Packs, profiles and runbooks accept five optional JSON fields
  `category`, `tags`, `applies_to`, `description` and `ai` (`allow` / `ask` /
  `deny`; all optional, `category` only takes the eight listed values).
  Built-in packs are `ssh-baseline`, `dengbao-l3`, `ssh-hardening-post`,
  `ssh-upgrade-post`, `net-firewall` (two checks about ports and firewall
  allowance: `net.ssh-port-allowed`, `net.listening-unfirewalled`; undecidable
  means SKIP) and `cve-baseline` (CVE baseline: compares the 「已安装包与版本」
  facts against the built-in starter CVE list merged with
  `~/.hufu-ssh/cve/*.json`, same id overrides; only a version it can order and
  that is strictly older than the list's fixed version counts as a hit,
  anything undecidable, uncollected or an old cached snapshot is SKIP; the list
  is hand-curated and not verified online — the distribution's advisory is the
  authority). See the 「运维脚本」 section of the help page (`internal/gui/helpdoc`).
- **Host keys**: TOFU by default, with no `~/.ssh/known_hosts` needed. In the
  window the first connection shows a SHA256 fingerprint to pin; an AI, MCP or
  script has nobody to ask, so it trusts the key on first use, records it in the
  audit log and pins it, and later connections are verified against the pin. A
  changed key is always an error: both fingerprints are shown and a confirmation
  checkbox is required after checking it out of band.

### AI Copilot panel

The AI Copilot comes in two forms over one conversation: a **page tab of the
main window** (the 「AI Copilot」 button on the menu row or `Ctrl+Shift+A`;
singleton; it can be torn out into a window of its own) and the **sidebar** on
the right of the sessions. The switch in the page's header moves between them:
「停靠为侧栏」 docks the panel as the sidebar and returns to the sessions (the
page tab stays), 「取消侧栏」 drops the sidebar and stays on the page; the
sidebar's header carries 「作为标签页打开」 and the ✕ 「折叠面板」 (it folds the sidebar
only). There is no separate pop-out button any more — tear the page tab out for
a window of its own. As a sidebar, drag the divider to resize and double-click
it to return to the default split; as a page (or a torn-out window) the panel
fills the content area. Without an engine or an API key the menu row shows no AI
button at all, and an AI Copilot page that is already open says 「AI 未启用：…」
with an 「打开 AI 设置」 button.

- **Chat**: one whole turn back per request (the server's `copilot_send`, no
  token-by-token streaming any more), with the model's thinking folded to one
  line you can expand; the conversation carries over across turns (stored on
  the server as `ai_session_*`).
- **Model**: switch between the models enabled in your configuration, just above
  the input row.
- **Commands**: a separate tab listing the commands the model actually ran (or
  asked local tools to run), kept apart from the conversation.
- **Context**: sends host info, the terminal's current state (busy or not,
  size, last line on screen) and the health summary so the model understands
  what you are working on. The recent-N-lines screen dump is gone
  (`include_recent_output` / `recent_lines` are no longer read), and there is no
  read-the-screen tool either: to see a command's output the AI uses
  `terminal_exec`. The system prompt never changes, and each turn's context
  rides at the end of the request as one temporary user message (it enters
  neither the transcript, the compaction checkpoint nor a saved session, and is
  cleared when the turn ends), so a provider's prefix cache can hit.
- **Writing to the terminal**: two tools. `terminal_fill` puts one command on
  the input line of the active tab without pressing Enter (the default; the card
  says 已填入). `terminal_exec` types it, presses Enter, waits for the command to
  end and brings its own output back (`{executed, finished, timed_out,
  still_running, exit_code, output, truncated, note}`; `exit_code` stays `null`,
  `timeout_s` defaults to 15 s and takes 1–60, a timeout never kills the command
  and reports `still_running`, and one terminal runs one `terminal_exec` at a
  time). There is no `terminal_read`. `ai.policy.terminal` defaults to `fill`
  (only `terminal_fill`); `execute` adds `terminal_exec` and asks for
  confirmation before the Enter is sent; `off` turns both off.
- **Asking the AI in the terminal**: type `ai <plain-language request>` in a
  remote terminal and the answer is drawn above the prompt (landed in one go
  once the whole turn comes back); it shares the same conversation as the panel
  (ask again for another round; Ctrl+C interrupts).
- **The Copilot runs on the server**: the model call, the tool calls and the
  transcript are server-side (`copilot_send` answers one whole turn); MCP tool
  approvals go through the server's approval gate; the settings page lists
  models with `ai_models` (using the server's key).
- **Ops and read-only system tools**: the panel and `ai` can also call
  `facts_get`, `check_run`, `runbook_list` / `runbook_show` / `runbook_run`
  (`dry_run` defaults to true; a real run needs `confirm=true` and
  `dry_run=false` and still asks for approval per changing step), plus the
  read-only tools `ssh_crontab`, `ssh_timers`, `ssh_firewall`, `ssh_services`,
  `ssh_service_show`, `ssh_service_journal`, `ssh_container_image_search`,
  `ssh_container_networks` / `ssh_container_volumes` / `ssh_container_configs`,
  `ssh_container_info` and `ssh_k8s_cluster`; they all go through the same
  policy, approval and audit trail.
- **AI write tools (65 named tools: 59 changing, plan-first, plus 6 read-only)**: six service verbs (`ssh_service_start` /
  `stop` / `restart` / `reload` / `enable` / `disable`; enable / disable take
  `now=true`), five timer tools (`ssh_timer_start` / `stop` / `enable` /
  `disable` / `trigger`), whole-crontab write-back (`ssh_crontab_write`, base64
  through `crontab -`), firewalld / ufw port write (`ssh_firewall_write`;
  nftables / iptables refused), eight image tools (`ssh_image_pull` / `build` /
  `push` / `tag` / `save` / `rm` / `prune` / `builder_prune`), six container
  tools (`ssh_container_create` / `import` / `upgrade` / `edit` / `commit` /
  `export`), seven resource tools (`ssh_container_network_create` /
  `network_rm`, `ssh_container_volume_create` / `volume_rm` / `volume_prune`,
  `ssh_container_config_create` / `config_rm`) and compose create
  (`ssh_compose_create`). All default to a dry run that returns the exact
  command and plan (some do a read-only guard first); a real run needs
  `confirm=true` and `dry_run=false` and still asks for approval
  (`RequireApproval`) and writes the audit log. Commands come from the same
  builders the window's confirmation strip uses and arguments are validated
  first; critical system services (sshd, the network stack, logind / journald,
  dbus, the firewall, auditd) are refused outright — no declaration and no
  global setting can lift that. Beyond those came the B round: script library 5
  (`script_list` read-only plus `script_save` / `script_delete` / `script_import` /
  `script_export`, writing local files under `~/.hufu-ssh` with no daemon
  approval and no audit), clusters 6 (`cluster_list` / `cluster_monitor` /
  `cluster_diff` read-only, `cluster_run`, `cluster_save` / `cluster_delete`),
  hosts and groups 5 (`host_save` / `host_delete` / `group_save` / `group_delete` /
  `host_move_group`), forwards 2 (`forward_save` / `forward_delete` — they change
  the `forwards` config only and never open a tunnel), monitor history 1
  (`monitor_purge`, via `OpMonitorPurge` with approval), files 2 (`file_mkdir` /
  `file_rename`) and batch upload 1 (`batch_upload`, one `OpUpload` per host);
  `host_*` / `group_*` / `forward_*` / `cluster_save` / `cluster_delete` go
  through `OpConfigEdit` (daemon approval and audit), the other remote commands
  carry `RequireApproval`. The P3 tail adds 8 more — completer 4
  (`completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` (`paused` /
  `sanitize` / `retention_days` 1..3650, only the fields given) /
  `completer_clear_host` (irreversible; the dry run counts the entries, bytes
  and the `<hash>.jsonl` file), writing `~/.hufu-ssh/complete/` on the MCP / AI
  face; the desktop window over mux sends the same ops to the server, where the
  completion page reads and writes that store (`completer_state` /
  `completer_records_get` / `completer_record_add`), no longer a local file),
  settings
  allow-list 2 (`settings_get` read-only; `settings_set` changes only `theme` =
  `system|light|dark|paper|mint|navy|charcoal|forest|night`, `terminal_theme` =
  `window|catppuccin|tokyonight|onedark|solarized`, `language` = `system|zh|en`,
  keeping every other gui.json key as it was; the window itself changes these
  through the same `settings_set` and re-reads `settings_get`, so a closing
  window no longer overwrites a change),
  AI sessions 2 (`ai_session_list` read-only, newest `updated` first; `ai_session_delete` deletes one or
  several conversation files and rewrites the index under
  `~/.hufu-ssh/ai-sessions/`) — those 6 writes never reach the daemon either.
  These same 65 named tools are also the
  identically named ops in the `hufu_op` catalogue (one `internal/opstools`
  implementation, the same gate and the same plan shape on both faces).
- **The `ai: allow | ask | deny` declaration**: write it at the top level of a
  pack / profile / runbook JSON (`ai`) or on one runbook step (`steps[].ai`; a
  step overrides its runbook, and the steps combine to the strictest: any
  `deny` ⇒ `deny`, else any `ask` ⇒ `ask`, else the script's declaration, else
  the global setting). `allow` lets the AI execute (approval and audit still
  apply); `ask` (default) lets it plan and dry-run only, a real run is refused
  and a human runs it in the window; `deny` refuses even the dry run.
  Hard-coded deny: critical system service writes, the vault / key material,
  audit and policy files.
- **Global “AI participation”**: the selector in Settings → AI under 执行策略 —
  `ask 只规划` (default) / `allow 可执行` / `deny 仅人处理` — stored in the
  encrypted config as `ai.policy.participation`; it only fills in where a script
  or step declares no `ai`.
- **Script AI badge**: script rows and their detail add a pill — `AI 可执行`
  (allow) / `需人确认` (ask) / `仅人处理` (deny) — resolved from the script's own
  `ai` declaration (a runbook also fuses every step's) and the global setting,
  i.e. exactly what `runbook_run` would enforce.
- **MCP and participation**: `hufu-ssh mcp` never opens the vault and defaults
  to `ask`; pass `HUFU_AI_PARTICIPATION=allow|ask|deny` to change it (an invalid
  value is logged and ignored, staying `ask`); the window's copied MCP config
  already carries `env` with the current value (`ask` while the vault is
  locked).
- **Memory**: an optional long-term memory file, stored in the app data
  directory by default.

Enable the panel and set its endpoint and key in settings (see `ai` under
Configuration). Its actions still go through policy, approval and the audit log,
the same constraints MCP runs under.

### Settings

The gear button (or `Ctrl+Shift+E`) opens the 设置 page tab in the main window's tab strip — navigation on the left, content on the right (`Esc` steps back to the session area and leaves the tab open):

| Page | Contents |
|---|---|
| Language | 中文 / English / Follow system; applies immediately |
| Appearance | Follow system / Light / Dark + 6 themes (Warm Paper / Mint / Ink Navy / Warm Charcoal are flat colours; Forest / Night Lights carry a background picture); the title-bar theme button picks any of the 9 in one click. A picture theme lays its picture in the main window, on every page (servers, command completion, settings, activity log, script library, help, and the Scripts panel inside a session) and in a torn-out window; only dialogs stay solid. The help page (a native plain-text view) takes the selected theme's palette and repaints on a theme switch |
| Terminal | Palette (follows the theme by default), 16-colour preview, font notes |
| Security | Change the vault master password in place |
| AI Copilot | Endpoint / key / models / approval stance / terminal policy (`fill` / `execute` / `off`) / global “AI participation” (`ask 只规划` / `allow 可执行` / `deny 仅人处理`) / context / memory |
| About | Version, update check, auto-update options and the open-source list |

Updates are checked against GitHub Releases (once a day by default; dev builds
skip automatic checks). Manual checks are in About. If an update is available,
the app downloads the matching archive, verifies the release `SHA256SUMS.txt`
and the archive's inner checksum, installs the new executable and asks for a
restart. Automatic download/install is opt-in.
The right side of the settings page is split in two by the 「本客户端 | 本服务端」 switch at the top: **This client** applies to this machine only (`gui.json`: language, appearance, terminal, shortcuts, updates); **This server** follows the server and every other client of it sees it. When the server is connected and this device holds the `admin` capability, the server half is editable: six cards — AI (`ai.*`), MCP (`mcp.*`), notifications (`notify.*`), monitoring (`defaults.health.monitor`), health sampling (`defaults.health`) and a few `defaults` keys (command timeout, output cap, approval mode). Each card's own save button writes its change back to the vault through the server's existing config edit op (`ai_save` / `mcp_save` / `notify_save` / `monitor_save` / `defaults_save` — the same approval gate, audit row and `if_rev` check), and the outcome is shown inside that card ("… saved" / "Save failed: …" / "No changes"). Without a connection, or without `admin` on this device, the server half stays read-only and says why ("The server is not connected: server settings are read-only…" / "This device has not been granted the admin capability: server settings are read-only"). Secret fields (the AI API key, the notification webhook URL) are left empty to keep their stored value: `config_get` answers with a redacted snapshot, a save sends only the changed keys, and the redacted empty string is never echoed back to wipe a secret; `mcp_save` replaces the whole block, and the server keeps a redacted header / env value for the same server name.

In server/client mode the window gains three page tabs: **服务端 (server)** (the servers this window can talk to — the embedded one and every server this device has paired with; pairing, switching the current server and unpairing all live here, see the page-tab bullet above; it replaces the old **Overview**), **Approval inbox** (审批收件箱: the server's pending approvals, in id order, a click opens the command and 批准 / 拒绝 / 只做预检, answered in place) and **Monitoring** (监控: this server's hosts; the cross-host samples need the server's resident collector and are not wired yet, so the columns stay empty). A missing capability does not hide the page, it says why: without `read` no server-backed page works; without `approve` the inbox shows the pending approvals but cannot answer them; without `audit` the audit page and the AI transcripts cannot be read; without `exec` the script library and the command-policy page draw no edit buttons. The server page is not affected by `read`: it reads and writes this machine's `servers.json`, so it opens with no capability at all.

## Server / client

One binary, two forms, chosen by the subcommand:

- **Client form**: `hufu-ssh` (no arguments) or `hufu-ssh gui` opens the desktop window; `hufu-ssh mcp` and the CLI subcommands (`exec`, `hosts`, `cluster`, ...) are clients too and find the server through `--endpoint` / `HUFU_ENDPOINT`.
- **Server form**: `hufu-ssh serve`, in the foreground, holding the vault and the credentials (that is the local agent of earlier releases). The zero-configuration single-machine shape is `hufu-ssh server embedded`: started on demand by the CLI / MCP when nothing answers on the local endpoint, diagnostics in `~/.hufu-ssh/agent.log`, and it takes no `--listen`.
- **The old names still work**: `hufu-ssh daemon` is `serve`, `hufu-ssh agent --auto` is `server embedded` (an older client still spawns it under that name); `HUFU_NO_AUTOSTART` still means probe only, never spawn.

**One protocol, three connections.** The desktop window, the CLI, MCP and the browser are all clients of the server: same wire frames (hello + NDJSON mux) and the same op table (`internal/opcap` maps every op to its capabilities, and an unknown op is refused). The window is no longer an in-process agent host (`agent.Open` / `ag.Serve` / `a.ag` / `OpLock` are no longer in the window — the headless `hufu-ssh agent --auto` path still uses `agent.Open` / `ag.Serve`): the connection layer is `internal/gui/serverclient.go` and `localconn.go`, and the three ways to reach a server are:

- **Local IPC** (unix socket / named pipe): the window dials this machine's server with `ipc.DialMuxAs` and a hello carrying `client.name=hufu-gui`, so the server records the connection's requests as `source=gui`; when nothing answers on the local endpoint (`ErrNoDaemon`) the window starts the same binary's embedded server on demand through `internal/onagent.Ensure` — what the window spawns is **`server embedded --no-unlock`** (started locked, opening no passphrase window of its own), and the window then sends `unlock` over the local IPC (with `create:true` on a first run to make the vault); `hufu-ssh agent --auto`, which opens its own passphrase window, is left to the CLI and older clients.
- **Remote TLS**: a paired window and server speak the same mux frames (`tls://host:port`) and the window reconnects on its own.
- **Browser WebSocket**: `serve --web` adds the static page and `/mux` in the same process (see below).

On local IPC the hello may declare a client name, and the server accepts only the two human sources: `hufu-gui` / `hufu-gui/<version>` becomes `source=gui`, anything else `cli`. On TLS and browser connections the source is derived from the ledger device's kind and the request's `source` field is ignored.

**The window holds no credentials.** The server (`serve` / `server embedded`) holds the vault key and every credential; the window sends the master passphrase to the server once when unlocking and neither keeps it, logs it nor audits it. A local IPC connection may always `unlock` (the socket's file mode or the named pipe's SDDL is the authentication, so `allow_remote_unlock` does not apply) and may send `create:true` to make the first vault; a paired TLS device's `unlock` is still governed by `server.json`'s `allow_remote_unlock` (off by default, and needs a human device with `admin`). A browser connection gets no local exception: `allow_remote_unlock` applies to it too, and `create` is refused.

**Lock semantics.** The title-bar lock button and the idle lock send `vault_lock` (admin, human-only): it only drops the key from the server's memory, the process and its listeners stay up, and unlocking goes through `unlock` (local IPC) or a server restart. The `lock` op is gone from the protocol (it answers `unsupported`; the legacy one-shot local path still honours it, see Version compatibility). `vault_passwd` re-seals the vault under a new master passphrase (admin, human-only; neither passphrase is logged or audited).

**Browser entry (`serve --web`).** `hufu-ssh serve --web [--web-addr 127.0.0.1:7444]` starts HTTP in the same daemon: `/` serves the embedded static page (`internal/webui`, built by `make wasm`) and `/mux` is a WebSocket (`internal/webgate`, its own RFC 6455) forwarding the very same mux byte stream. A browser connects with a bearer token: `Authorization: Bearer …` or the `?access_token=…` query parameter (`?token=` is accepted as a shorter name for it; a browser WebSocket cannot set headers, so the `?access_token=` on the page URL is the path actually taken). Tokens are issued by `hufu-ssh server web-token --device NAME --kind desktop|cli|agent|ai|mcp --caps a,b [--data-dir DIR] [--json]`: it adds the device to the ledger (re-issuing for the same device rotates the token and the old one stops working), stores only the token's SHA-256 in `<data-dir>/web-tokens.json` (0600; on POSIX a wrong mode makes the whole store untrusted, fail closed) and prints the token once; logs and the audit trail never record it. Every WebSocket upgrade re-derives the device from the hash and the ledger, so `server device revoke` takes effect at the next upgrade. A browser connection's identity always comes from the ledger (kind / caps) and is **never the local socket's kind=local** — that rule lives in `internal/daemon/webmux.go`, and the same flag stops it from `unlock`ing (unless `allow_remote_unlock`) and from `create`ing a vault. The static page needs no token. A non-loopback `--web-addr` also needs `--allow-remote` (the startup log warns that the token travels in cleartext on `ws://`; put TLS in front); `--web-addr` without `--web` is refused so a typo cannot silently serve nothing.

The honest state of the browser front end: **the browser's terminal is implemented** — `internal/vtscreen` (the browser-side VT parser, pure Go, with differential tests against ghostty under `//go:build !js`) parses the `session.out` bytes, and the `termWidget` seam in `internal/gui` paints the grid with mygo's `ui` in the browser (`termweb_js.go`; `termwidget_desktop.go` still wraps mygo's terminal, so the desktop rendering path is untouched; the platform-neutral key encoding and style mapping live in `termkeys.go` / `termview.go`). v1 is rendering + keyboard + resize only: no selection / copy, no mouse reporting, no hyperlinks, no paste (`bracketedPaste` helper is ready, `InputCommand "paste"` is not wired), no cursor blink, scrollback capped at 2000 lines. **The browser path has still not been verified end to end in a real browser** (unlocking, typing including capitals / digits / CJK / Ctrl+C / arrows, `:q` in vim, resize all still need a real run). Desktop capabilities (file dialogs, local shell, local file writes, self-update) answer with an explicit error in the browser via `internal/gui/clientenv_js.go` instead of pretending; the desktop implementation `internal/gui/clientenv_desktop.go` behaves as before.

**Running the CLI and `serve --web` on Windows.** The `hufu-ssh.exe` built by `make build` / `make desktop` / `make package` (and `make build-dev` on Windows) uses the **windowsgui subsystem**, so double-clicking opens no console — and in Git Bash (mintty), PowerShell or cmd the **stdout of `hufu-ssh server web-token …`, `hufu-ssh serve …`, `hufu-ssh -h` is invisible** (the command did run; its output went to a process with no console). To use the CLI, MCP or `serve` from a terminal, build the same program with the **console subsystem**: `make cli` → `build/hufu-ssh-cli.exe` (stdout/stderr and the master passphrase prompt work in cmd / PowerShell / mintty; it embeds the terminal library too). A manual `go build -o build/hufu-cli.exe .` (no `-H=windowsgui`, no embedded terminal library) also works as a fallback. With the windowsgui `hufu-ssh.exe` two workarounds remain: ① redirect to a file and read it — `hufu-ssh server web-token --device web --kind desktop --caps read,exec,session,approve,admin > token.txt 2>&1` then `cat token.txt`; for `serve`, `hufu-ssh serve --web > serve.log 2>&1 &` then `tail -f serve.log`; ② pass the passphrase through the environment: `HUFU_MASTER_PASSWORD=… hufu-ssh serve --web > serve.log 2>&1 &` then `tail -f serve.log` (a windowsgui build cannot read the passphrase from mintty / cmd: `term.ReadPassword` fails with `read passphrase: Access is denied`).

**The ops the server gained.** Now that the window is a mux client, everything it used to do against an in-process agent is a server op (capabilities in `internal/opcap`):

- `config_get`: the sanitized read-only catalogue view (defaults, hosts, ai.*, mcp.*, notify.*, monitor.*) plus the catalogue `rev`; a literal secret comes back as `""` with `<key>_set=true`, and only `env:` / `file:` references are returned as written (see Save semantics below);
- new `config_edit` actions: `ai_save` / `mcp_save` / `defaults_save` / `notify_save` / `monitor_save` / `policy_save` / `policy_delete`; `host_save` gained `host_key` / `ai` / `ai_confirm` / `ai_confirm_window` / `passphrase_ref` / `elevate`; plus `host_set_secret` (stores a literal secret — it never appears in logs, the audit trail or an approval summary) and `host_import_sshconfig` (imports the server machine's `~/.ssh/config`). These actions pass the same approval gate as the other catalogue edits, are audited and honour `if_rev`;
- `temp_host_save` / `temp_host_get` / `temp_host_forget` / `temp_host_set_password` / `temp_host_trust` (the window's temporary connections, which live only in the server's memory), `vault_passwd` and `host_test` (dials a host that has not been saved yet);
- `ops_status_get` / `ops_status_save` (the ops workbench state), `ai_session_read` / `ai_session_save` / `ai_session_list` / `ai_session_delete` (AI conversations), `ai_memory_save` and `ai_models`;
- `upload_dir` / `download_dir` / `write_string` / `fs_home` (whole-directory transfers, writing a text file and the session's home on a session — the same session-capability, human-only family as `fs_*`);
- `script_list` / `script_save` / `script_delete` / `script_import` / `script_export` (the script library, the same shared implementation MCP and the AI use), `script_show` (a daemon-side read op returning one whole script document; read + human-only), `completer_state` / `completer_import` / `completer_records_get` / `completer_record_add` / `completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`, `policy_list` / `policy_save` / `policy_delete`, `device_list` / `device_revoke` and `settings_get` / `settings_set`;
- `copilot_send` (one whole turn, see below).

Save semantics: `ai_save` / `policy_save` / `defaults_save` / `notify_save` / `monitor_save` are **patches** — objects merge key by key recursively, arrays and scalars replace the old value whole, omitted keys keep their value, and `null` or `""` clears (in `config_get` a literal secret comes back as `""` with `<key>_set=true`, so echoing the snapshot back does not wipe it). `mcp_save` replaces the **whole** block: `{}` clears it, `servers[]` and `permissions` are not merged key by key, and the one carry-over is that a header or env value sent as `""` for a server of the same name keeps the live literal — an omitted key deletes.

**State moved to the server, with a one-time migration.** AI conversations (`ai-sessions/`), the ops workbench state (`ops-status.json`), the script library (`runbooks/`), the window's appearance / language preferences (`settings_get` / `settings_set`) and the command completer's records (`completer_records_get` / `completer_record_add`) now live on the server: the first two through `ai_session_*` / `ops_status_*`, the library through `script_*`. On upgrade the old local files are **imported once**: only when the server has none yet and the local ones exist is anything imported, and afterwards the old directory is renamed to `.imported` (`ai-sessions.imported` / `runbooks.imported` / `complete.imported`) so it never happens twice; `ops-status` is saved into the server once when the server's copy is empty. Changing the theme, the terminal palette or the interface language in the window is `settings_set` (an admin operation, re-read with `settings_get` on success); the local `gui.json` keeps only the window geometry, recent connections, update switches and the monitor panel state (the window no longer reads or writes the theme / language keys in it). The completer page reads and writes the server's store (`completer_state` / `completer_records_get` / `completer_record_add` / `completer_clear_host` / `completer_import`); the window keeps only an in-memory cache and no longer writes `~/.hufu-ssh/complete/`. Without admin — or without a connection — those pages are read-only and say so (「本设备未授予 admin 权能：偏好只读」 / the completion history's equivalent).

**`ClientEnv`.** The capabilities that belong to the human's own machine only (file dialogs, local shell, local files, self-update, old-update cleanup, app directory) sit behind the interface in `internal/gui/clientenv.go`: `clientenv_desktop.go` is the desktop implementation (same behaviour as before) and `clientenv_js.go` is the browser one (every method answers an explicit error). What belongs to the server (the vault, the catalogue, sessions, a host's files) is not here — those are mux ops.

**Network listening (TLS 1.3).** `hufu-ssh serve --listen 127.0.0.1:7443` adds a TLS 1.3 listener next to the server's own IPC endpoint; without `--listen` it serves the local endpoint only, so binding a port is an explicit opt-in. A non-loopback address (including `:7443` and `0.0.0.0:7443`) needs `--allow-remote` on top — exposing the credential holder to the network is a decision, not a default. A paired device reaches it with `--endpoint tls://host:port`, while the local IPC endpoint keeps serving as before; a `tls://` endpoint never autostarts an agent: the server on the other end of the network is somebody else's machine, so a failed dial is reported as such.

**Pairing and devices.** On the server machine, `hufu-ssh server pair --device NAME --kind desktop|cli|mcp|ai|agent --caps a,b --addr HOST:PORT [--data-dir DIR]` prints one JSON object (`pair_url` / `pin` / `expires_at`); the pairing URL looks like `hufu-pair://host:port#<base32(pin‖secret)>`, is one-time and expires after 10 minutes. On the client machine, `hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]` checks the server's pin first (a mismatch fails, exit code 2), sends the one-time secret, and only on success writes `device.key` and `servers.json` (both 0600). `hufu-ssh server device list` shows the ledger; `hufu-ssh server device revoke <id>` revokes one device — it takes effect immediately, at that device's next handshake.

**Seven capabilities.** `read` / `exec` / `session` / `forward` / `approve` / `audit` / `admin`. The `mcp` and `ai` kinds are machine kinds and can never hold `approve` / `audit` / `session` / `forward` / `admin`: refused at pairing time, and refused again on every call even if the ledger says otherwise.

**`server_info` / `unlock` / `vault_lock`.** While the vault is locked only those three ops are served; everything else answers `locked`. `unlock` is always available on a local IPC connection (the socket's file mode / the named pipe's SDDL is the authentication, `allow_remote_unlock` does not apply, and `create:true` may make the first vault; see "The window holds no credentials" above); a remote TLS or browser connection requires the server's `server.json` to have `allow_remote_unlock` set to `true` (off by default) and a human device holding `admin`. The passphrase is read from the request and never written to the log or the audit trail. `vault_lock` drops the key from memory — the process and its listeners stay up. The permission check on `server.json` is strict on POSIX: a mode other than 0600 means neither the device ledger nor the remote-unlock switch is trusted (with a warning); on Windows the mode cannot be verified, so `serve` logs a `warning:` and forces remote unlock off (the device ledger is still taken from the file; the ACL check is still to come).

**Service units.** `hufu-ssh server --print-unit systemd|launchd|windows` prints the unit, plist or Windows service definition to stdout (print only, nothing is written); redirect it wherever you like.

**Protocol capabilities (what a client can use).** The network path is NDJSON `hello` plus multiplexed frames, with 8 subscribable topics: `approvals` / `audit` / `sessions` / `forwards` / `alerts` / `monitor` / `jobs` / `config` (each topic also needs the matching capability). Publishing today: `approvals`, `sessions`, `forwards`, `jobs` and `config` carry events, and `alerts` and `audit` come with the alert and audit stores; `monitor` is reserved — subscribing to it is accepted but nothing publishes to it yet. Interactive sessions are protocol operations: `session_open` / `attach_session` / `session_input` / `session_resize` / `session_lease` / `session_close` — the desktop window opens its terminals through exactly this set (local IPC, remote TLS and the browser alike); the CLI has no command for them yet. The `session` capability is human-only and machine kinds (`mcp` / `ai`) never hold it, so the AI has no operation that opens a terminal.
**Read queries and concurrent edits.** `audit_query` reads the audit trail: `{since, until, host, actor, source, op, tool, session, result, device, format, limit, cursor}`, where `format` is `json` / `jsonl` / `csv` (the CSV is still 19 columns); `alerts_query` reads the recorded alert events (`read` capability, filtered by `host` / `severity` / `state` / `since` / `until`, 200 rows by default and at most 1000). A `config_edit` may carry `if_rev`: if the catalogue moved on since that read, the server answers `config_stale` (exit code 1, the current `rev` beside the error, **nothing applied**). Successful reads and writes carry `rev`, and a save broadcasts `config_changed`.
**Monitoring and alerts live on the server.** `monitor.mode` decides when it samples: `while_session` (the default, the old behaviour — only while a session is open), `always` (a server-side worker, nobody has to be connected) or `off`. Samples still land in `~/.hufu-ssh/monitor/` (`raw-<day>.<pid>.jsonl.gz`), and `monitor.retain_days` above 0 prunes them by day. Alert state changes are recorded one line per Fresh / Cleared event in `alerts-YYYY-MM-DD.jsonl.gz` (sharing `retain_days` with the samples). The webhook is off by default: `notify.webhook{url, enabled, min_severity}` with `min_severity` either `warning` (default) or `critical`; a 4xx is final, a 5xx is retried three times and then gives up with **one** audit record (`op=notify`, `tool=webhook`, `actor=system`). The URL lives in the vault: `config show` prints `***` and `doctor` never unlocks the vault, so its webhook line always reads `webhook: unknown` (and points you at `notify.webhook` in the config). The webhook can only be changed by an admin `config_edit` `notify_save` (approval gate + audit); paired machine kinds (`ai` / `mcp`) never hold admin, so no AI tool can change it.
**The server-side scheduler.** `schedule_list` / `schedule_save` / `schedule_delete` keep a timed read-only check on the server: there are only two targets — `health` (take one health snapshot) and `runbook` (run a library runbook as a dry run) — so a scheduled run **never changes a host**. `schedule_list` needs the `read` capability; saving and deleting need `admin`. The cadence is either `every` (a duration such as `5m`, counted from the last planned run or from creation) or `at` (`HH:MM` in the server's local time zone), never both. Each entry reports `state` (`pending` / `ok` / `failed` / `missed`), the `job` it started, `last_planned_at` / `last_run_at` / `next_at` and `error`; a slot that passed while the server was not running is **recorded as `missed` and not made up** (the next run is the next slot), and editing `every` / `at` does not turn an unrun slot into `missed`. The table lives in `schedules.json` in the data directory and is written atomically.
**Backup and restore.** `hufu-ssh server backup --out FILE [--data-dir DIR] [--no-ai-sessions] [--no-facts] [--monitor-days N]` packs a server data directory into one tar.gz, and `hufu-ssh server restore FILE --data-dir DIR [--force]` brings it back. The archive holds the vault (as ciphertext, so packing never needs the master passphrase), `server.json`, `jobs.json`, `schedules.json`, the audit trail and its rotated files, `policies/`, `runbooks/`, `ops-status.json`, `scheduler/jobs.json` (the legacy location), `scheduler/runs/` when it exists, `ai-sessions/`, `facts/` and `monitor/`; it never holds `server-state.json` (disposable runtime state — restoring it would resurrect stale locks). Restore is strict: every file is checked against the sha256 in the manifest before a byte lands, a schema newer than this build is refused, a non-empty target needs `--force`, a directory a server is using is refused outright, and the extracted tree is rebuilt as 0700 directories and 0600 files. **`server.key` is not in the backup**: restored onto a machine (or an empty directory) that has no `server.key`, the new `serve` generates a fresh server key, so a client that pinned the old fingerprint has to pair again; a restore never deletes a `server.key` already in the target, so an in-place restore on the original machine usually keeps the pin. Keep the key by backing it up separately, mode 0600. The restore reply carries a `server_key` field saying exactly that (and the backup MANIFEST records `not_carried: ["server.key"]`; `excluded` still lists only `server-state.json`).

**SFTP on a session (`fs_*`).** Once a session is open, listing a directory, stating a path, renaming, making a directory and removing a file are server operations: `fs_list` / `fs_stat` / `fs_rename` / `fs_mkdir` / `fs_rm`, each carrying `session` and going through that session's own SFTP channel (`session` capability, human-only); `fs_mkdir` takes `all` (parents too) and `fs_rm` takes `recursive`. Each write records an audit row naming the device; a session that does not exist or was reaped answers `session_gone`.

**The shape of `audit query`.** Like every CLI command it prints one JSON object: `{ok, action, audit:{format, entries[] | csv, next_cursor, truncated}, duration_ms}` — so `--format csv` puts the text in `audit.csv` (`jq -r .audit.csv`) and JSONL in `audit.entries`; ask for a bare file with `--out FILE` (written 0600).

**AI Copilot lives on the server.** `copilot_send` (`{"text": "…", "conversation_id"?: "…"}`) hands one conversation turn to the server: the model call, the tool calls and the transcript are all server-side, and the whole turn comes back in one reply (`copilot{conversation_id, reply, tool_calls[], messages}` — no token-by-token streaming any more; stream frames `copilot.delta` etc. come in a later version); the turn itself is recorded in the audit trail as `copilot_send`. MCP tool approvals go through the server's approval gate, the terminal's `ai` command lands one whole turn at a time, and the settings page lists models with `ai_models` (using the server's key).

**One server per endpoint.** A file lock (`agent.lock`) sits in the endpoint directory: when a live server is already listening there, a second `serve` refuses to start instead of deleting the socket of the one that is running; only a socket nobody answers on (left by an unclean shutdown) is replaced. On Windows the named pipe itself cannot be created twice, which gives the same result.

**Endpoint guard.** On a unix socket endpoint (Linux / macOS) `serve` checks the identity (inode / dev) of the socket it bound every 30 seconds; if another process replaced or removed it, an audit record is written (`op` is `endpoint_stolen`, `actor=system`) and the listener stops: it stops rather than let two processes hold two copies of the vault. Windows uses a named pipe, which another process cannot take over (the name cannot be created twice), so the check is off there.

**Version compatibility.**

- The 0.3.1 CLI / MCP keeps working over the local IPC endpoint (same `Request` / `Response` protocol, same exit codes); that legacy local path still accepts `lock` (it stops the server), which is why the next rule stands.
- **A 0.3.x desktop window must not share an endpoint with a 0.4 `serve` on the same machine.** The old window's takeover sends `lock` to the endpoint and then binds it itself; the legacy local path still honours `lock` and exits, so the window wins and the server stops. Upgrade the window, or let `serve` own the endpoint.
- `tls://` endpoints need a client 0.4 or newer: a 0.3.1 client does not know that form, treats it as a unix socket path and reports the agent as unavailable (exit code 6).
- On the network path (protocol 2) `lock` is gone: it answers `unsupported`, use `vault_lock` instead (drops the key, the process stays up).

## MCP

```json
{
  "mcpServers": {
    "ssh": {
      "command": "C:\\path\\to\\hufu-ssh.exe",
      "args": ["mcp"]
    }
  }
}
```

By default the server exposes only five tools and folds the rest into one entry
you expand on demand (hosts push every tool's name, description and JSON schema
into the model's context, so dozens of tools are pure overhead):

- **`ssh_hosts`**, **`ssh_ping`**, **`ssh_exec`**: list hosts, ping, run a
  command (`ssh_exec` supports `sudo`, PTY, timeouts and output limits).
  `ssh_hosts` lists only the hosts whose 「允许 AI 操作」 is on: a host turned off
  for the AI is left out, and any MCP call naming it is refused by the daemon
- **`ssh_transfer`**: send or receive a file —
  `{host, direction: "upload"|"download", local, remote, mkdir?, mode?, verify?}`;
  with `upload` `local` is this machine and `remote` is the host, and the other
  way round for `download` (it replaces the old `ssh_upload` / `ssh_download`
  pair)
- **`hufu_op`**: `{op, args}`, one entry for 108 operations:
  - omit `op`, or `op: "list"`: returns the catalogue
    `{count, ops: [{name, group, summary}, ...]}` (sorted by `name`; `summary`
    is only the first sentence of the original description); `args.group`
    filters by `health` / `monitor` / `safe` / `ops` / `script` / `cluster` /
    `host` / `forward` / `system` / `firewall` / `container` / `image` / `file` /
    `k8s` / `compose` / `batch` / `completer` / `settings` / `ai`
  - `op: "help"` with `args: {"name": "<op>"}`: returns that operation's full
    description and argument schema (`{name, description, input_schema}`); an
    unknown name is a plain error
  - `op: "<name>"` with `args`: runs it, with the same behaviour and the same
    result as the separate tool had. The names are unchanged: `ssh_health`,
    `ssh_sample`, `monitor_history`, `facts_get`, `check_run`, `runbook_list` /
    `runbook_show` / `runbook_run`, the 16 `ssh_safe_*` write wrappers
    (arguments are validated before anything runs), the 7
    `ssh_container_*` (3 read-only: list / images / logs; 4 writes: start / stop /
    restart / rm), `ssh_k8s_*`, the 6 `ssh_compose_*` (`ssh_compose_create` is listed below among the 35 changing operations), and the 35 changing
    operations — `ssh_service_*` / `ssh_timer_*` / `ssh_crontab_write`
    (`system` 12), `ssh_firewall_write` (`firewall` 1), `ssh_container_create` /
    `import` / `upgrade` / `edit` / `commit` / `export` plus
    `ssh_container_network_*` / `volume_*` / `config_*` (`container` 13),
    `ssh_image_*` (`image` 8) and `ssh_compose_create` (`compose` 1), plus the B round's
    additions — `script_list` / `script_save` / `script_delete` / `script_import` /
    `script_export` (`script` 5; `script_list` is read-only), `cluster_list` /
    `cluster_monitor` / `cluster_diff` / `cluster_run` / `cluster_save` /
    `cluster_delete` (`cluster` 6; the first three read-only, `cluster_run` changes
    hosts), `host_save` / `host_delete` / `group_save` / `group_delete` /
    `host_move_group` (`host` 5), `forward_save` / `forward_delete` (`forward` 2),
    `monitor_purge` (`monitor` 1), `file_mkdir` / `file_rename` (`file` 2) and
    `batch_upload` (`batch` 1), and the P3 tail — `completer_abbr_add` /
    `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`
    (`completer` 4), `settings_get` / `settings_set` (`settings` 2),
    `ai_session_list` / `ai_session_delete` (`ai` 2)

Those 65 named operations are the **same implementation** as the AI
copilot's callables of the same name (`internal/opstools`): one set of commands
(all from the builders the window's confirmation strip uses), one gate
(`DecideWrite` with AI participation — `deny` refuses even the plan, `ask`
allows only the dry run, `allow` permits the real run) and one plan shape
(`ok` / `tool` / `host` / `dry_run` / `plan` / `command` / `approval_required`,
plus `approval` / `exit_code` / `output` / `truncated` / `duration_ms` on a real
run). They fall into five execution paths: 40 remote commands (`OpExec` /
`OpUpload` / `OpMonitorPurge`, carrying `RequireApproval` on a real run); 10
local file writes (`script_save` / `script_delete` / `script_import` /
`script_export` under `~/.hufu-ssh/{runbooks,policies,exports}`; `completer_abbr_add` /
`completer_abbr_delete` / `completer_prefs` / `completer_clear_host` under
`~/.hufu-ssh/complete/`; `settings_set` in `<vault dir>/gui.json`; `ai_session_delete`
under `~/.hufu-ssh/ai-sessions/` — **no daemon approval and no daemon audit**, a
human agreeing means setting `allow`); 9 catalogue edits (`host_*` / `group_*` /
`forward_*` / `cluster_save` / `cluster_delete`, via `OpConfigEdit`: daemon
approval and audit, the approval summary names the target only, plaintext
secrets only as `env:` / `file:` references); and 6 read-only ops
(`script_list`, `cluster_list` / `cluster_monitor` / `cluster_diff`,
`settings_get`, `ai_session_list`, which skip the gate).

The operations are the same `internal/opstools` implementation the panel and `ai`
use; `runbook_run`'s `dry_run` defaults to true; the MCP process never opens the
vault and therefore defaults to `ask`, so `dry_run=false` is refused — pass
`HUFU_AI_PARTICIPATION=allow|ask|deny` to lift it. Every action is checked
against the global `policy` (built-in policies plus `block`/`review`), `approval`
and optional path roots; MCP callers can additionally set `allow` / `approval` / `deny` per
`server`, `server.tool` or `*` through `mcp.permissions`.

For a host that cannot expand on demand, start with `hufu-ssh mcp --flat-tools`:
the tool surface goes back to the old flat list (one separate tool per
operation, `ssh_upload` and `ssh_download` apart again; 113 in all = the 5
top-level tools + the 108 catalogue operations); nothing else changes.

`hufu-ssh mcp --expose-addr` also puts the host address into `ssh_hosts`'s reply;
off by default, because that ends up in the AI's context, which may be sent to a
third-party model provider.

## Configuration

The only configuration file is the encrypted **vault** (default
`~/.hufu-ssh/vault`; on Windows `C:\Users\<you>\.hufu-ssh\vault`). There is no
plaintext configuration stage.

Change it from the GUI form, `hufu-ssh config edit` or `hufu-ssh config import`.
The JSON inside the vault looks like this:

```json
{
  "defaults": {
    "groups": ["Production", "Test"],
    "timeout": "60s",
    "connect_timeout": "10s",
    "max_output": 262144,
    "idle_lock": "30m",
    "known_hosts": "~/.ssh/known_hosts",
    "approval": "auto",
    "approval_timeout": "120s",
    "upload_roots": [],
    "download_roots": [],
    "audit_log": "",
    "policy": {
      "enabled": ["rm-rf-root", "mkfs", "dd-write-device", "wipefs"],
      "block": [
        {"cmd": "reboot"}, {"cmd": "shutdown"}, {"cmd": "mkfs"},
        {"cmd": "rm", "arg": "-rf", "path": "=/"}
      ],
      "review": [
        {"cmd": "systemctl", "arg": "restart"}, {"cmd": "kill"}
      ]
    }
  },
  "hosts": {
    "prod": {
      "addr": "10.0.0.5:22",
      "user": "deploy",
      "group": "Production",
      "auth": {
        "type": "key",
        "key": "~/.ssh/id_ed25519",
        "passphrase": "env:HUFU_PROD_PASSPHRASE"
      },
      "host_key": "tofu",
      "workdir": "/srv/app",
      "approval": "always",
      "ai": "allow",
      "ai_confirm": true,
      "ai_confirm_window": "15m",
      "elevate": {
        "mode": "sudo",
        "password": "env:HUFU_PROD_SUDO"
      }
    }
  },
  "clusters": {
    "web": {
      "members": ["prod"],
      "tags": ["web"],
      "roles": {"prod": "primary"},
      "notes": "public-facing"
    }
  },
  "ai": {
    "enabled": false,
    "endpoint": "https://api.openai.com/v1",
    "api_key": "env:HUFU_AI_KEY",
    "timeout": "120s",
    "models": [{"id": "gpt-4o", "temperature": 0.3, "max_tokens": 4096}],
    "active_model": "gpt-4o",
    "policy": {"approval": "auto", "max_concurrent": 5},
    "context": {
      "include_server_info": true,
      "include_health": true
    },
    "memory": {"enabled": true, "path": "~/.hufu-ssh/ai-memory.md"}
  }
}
```

- `auth.type`: `key` or `password`.
- Passwords and passphrases may use `env:NAME` or `file:PATH`; the reference is
  kept when saving.
- `host_key`: `tofu` (default), `known_hosts`, a known_hosts path, `insecure`
  (dangerous, tests only) or a `SHA256:...` pin (comma separated for several).
  Pins live in this field, so **no `~/.ssh/known_hosts` is required**; in
  `known_hosts` mode a missing file is treated as a first connection, not an
  error, and that file stays OpenSSH's: hufu-ssh reads it and never writes it.
- `approval`: `auto`, `elevate` or `always`.
- `approval_timeout` (default 120s): an approval that is already out is **not** refused the moment the last front end (window / terminal / attached stream) detaches — it waits out this limit and then fails with `approval_timeout` (CLI exit code 124). A **new** request that arrives with no front end at all still answers `approval_unavailable` (exit code 5) immediately.
- `hosts.<alias>.ai` / `ai_confirm` / `ai_confirm_window`: the per-host AI
  switches. They bind the AI copilot and MCP only — human CLI and GUI traffic
  is untouched. `ai` unset or `"allow"` lets the AI work on the host; `"deny"`
  makes the host invisible to the AI (`ssh_hosts` leaves it out) and every AI
  or MCP request naming it is refused by the daemon (「AI 不允许操作主机 <alias>…」,
  passed through to the model verbatim). With `ai_confirm` on, the AI is asked
  for a human's yes before it may connect; a yes covers further requests for
  `ai_confirm_window` (inherits `ai.policy.confirm_window`, else 15 minutes;
  must be > 0 and ≤ 24h), and the question comes back once the window expires
  or the host's switches / window changed. A yes is audited as `ai_confirm`
  (「AI 确认空窗期开启 <alias> N 分钟」). The window edits the same fields: in
  the 资产 page, the AI section of the wide detail pane (or of a narrow
  row's expanded panel) carries the two checkboxes 「允许 AI 操作」 and
  「AI 连接时需要确认」, a 「确认空窗期（分钟）」 box (blank inherits the global
  default; whole minutes 1..1440 in the UI, editable only while confirmation
  is on) and 「保存」; the list and the detail pane badge a host 「AI 不可见」 /
  「需确认」. The two AI terminal tools (`terminal_fill` / `terminal_exec`) never
  reach the daemon — the window applies the same pair of switches itself (a
  `deny` host answers with the same sentence, `ai_confirm` asks in a dialog and
  keeps the window's own lease). The two leases are independent: a yes in the
  terminal dialog only covers `terminal_fill` / `terminal_exec`, while requests
  that do reach the daemon (`ssh_exec` and the rest) still go through the
  daemon's approval and its own lease. The clusters AI and MCP see are trimmed the
  same way: members, declaration and roles drop the hosts AI may not touch, and
  a cluster with no visible member disappears (human CLI and GUI keep the full
  clusters). The config still works too (`hufu-ssh config edit`).
- `upload_roots` / `download_roots`: optional local path allow-lists. Empty means
  no directory restriction (the vault, audit log and `~/.ssh` are always
  blocked); set them to confine AI/CLI local files to those directories.
- `defaults.groups` orders the groups; host `group` values are added to it.
- `clusters`: named clusters, keyed by the cluster name. `members` are the
  explicit members (first, in declaration order); `tags` / `group` / `keyword`
  are the selector (the same semantics as `exec --tag/--group` and the menu
  filter — every field that is set must match), and the hosts it matches are
  appended in catalogue order without duplicates; `roles` maps an alias to a
  free-form role name; `notes` is free text. An explicit alias that is not in
  the catalogue is kept rather than silently dropped (the member line reports
  it); names and members are trimmed and empty names dropped.
- `defaults.policy`: the global shell command policy, parsed from an AST and
  enforced by the daemon on every `OpExec` (people, AI and MCP all go through
  the same one). What is in force is the **built-in policies** (selected by id
  through `enabled`) plus **your own rules**: a `block` match is refused, a
  `review` match opens an approval window for a human, and anything in neither
  list runs. The title-bar 「命令策略」 page edits the same fields (tick built-in
  policies, add or delete your own rules); the config form still works.
  - `enabled`: the ids of the built-in policies that are on. **Unset (absent or
    `null`) means the default set**; an explicit `[]` turns them all off; an
    unknown id fails config validation. So an upgraded config starts enforcing
    the 4 default `block` built-ins straight away.
  - Built-in policies (only which ones you turn on; your own rules stay yours):
    - `block`, on by default: `rm-rf-root` (`rm` + `-rf` + a path that is
      exactly `/`), `mkfs` (`mkfs*`), `dd-write-device` (`dd` + an argument
      containing `of=/dev/`), `wipefs`.
    - `review`, off by default: `power-control` (`reboot` / `shutdown` /
      `poweroff` / `halt`), `chmod-777` (`chmod` + `777`), `firewall-flush`
      (`iptables -F` / `ufw disable`), `sshd-stop` (`systemctl` / `service` /
      `pkill` / `killall` + `sshd`), `docker-prune` (`docker` + `prune`),
      `kubectl-delete` (`kubectl` + `delete`), `sql-drop-table` (an argument
      containing `DROP TABLE` / `drop table`).
  - Rule fields: `cmd` (command name), `arg` (argument) and `path` (path
    argument); an empty field means no restriction. Each field takes three
    forms: a leading `=` is an **exact match** (e.g. `path: "=/"` hits only
    the root directory); a value containing `*` is a **glob** (`path.Match`,
    matching the whole value; `*` does not cross `/`, e.g. `cmd: "mkfs*"`);
    anything else keeps the original fuzzy semantics (`cmd` exact, `arg` a
    substring, `path` a prefix). `=` wins over `*`.
  - Commands containing variables or nested too deeply for static analysis
    always go to review.
- `ai`: settings for the embedded Copilot. `enabled` turns the panel on;
  `endpoint` / `api_key` point at the model service (the key accepts `env:` /
  `file:` references too); `models` lists selectable models and `active_model`
  picks the current one; `ai.policy.approval` is the approval stance for AI
  actions (`auto` / `elevate` / `always`) and `max_concurrent` caps concurrency;
  `ai.policy.confirm_window` is the confirmation window for a host's
  `ai_confirm` (15 minutes by default, 24h at most; a host's
  `ai_confirm_window` overrides it);
  `ai.policy.terminal` decides whether the AI may write into the active
  terminal (`fill` allows only `terminal_fill` / `execute` also allows
  `terminal_exec`, and asks first / `off`);
  `ai.policy.participation` is the global “AI participation” (`ask` lets the AI
  plan and dry-run only, `allow` lets it execute with an approval on every
  change, `deny` keeps it out of every change; it applies where a script or step
  declares no `ai`); `context` picks what host information and health summary
  the model sees (`include_server_info` / `include_health`; the old
  `include_recent_output` / `recent_lines` keys are ignored, load fine and
  disappear on the next save);
  `memory` toggles the long-term memory file and sets its path.

Commands:

```bash
hufu-ssh config show      # print, literal secrets masked as ***
hufu-ssh config edit      # $EDITOR, then re-encrypt
hufu-ssh config import <file|-> [--force]
```

Changing the master password:

```bash
hufu-ssh passwd           # lock the window or stop the daemon first
```

In the window, Settings → Security sends the current and new master passphrase
to the server (`vault_passwd`, admin + human-only) and it re-seals the vault
without locking; `hufu-ssh passwd` still edits the file offline and needs the
window locked or the server stopped first.

## Security model

Implemented:

- Argon2id (3 passes, 64 MiB, 4 lanes) + AES-256-GCM vault;
- the master password only enters the server process (`serve` / the embedded server); the
desktop window, CLI, MCP, AI and browser are clients and hold no credentials
  (the window sends the master passphrase to the server once when unlocking,
  keeps it nowhere and neither logs nor audits it);
- interactive shells are opened by the server through the `session_*` ops, and
  the window is just a mux client; the `session` capability is human-only and
  machine kinds (`mcp` / `ai`) never hold it, so the AI has no operation that
  opens a terminal;
- a browser connection is a ledger device (kind / caps come from the ledger)
  and never `kind=local`; it cannot `unlock` (unless `allow_remote_unlock`) and
  cannot `create` the first vault;
- AI operations are limited to specific actions (exec, upload, download, state
  reads and safe wrappers) and checked by the global command policy (the
  built-in policies plus `block` / `review`), `ai.policy.approval`, optional
  path roots and approvals;
- each host carries its own AI switches: `hosts.<alias>.ai: "deny"` keeps the AI
  and MCP from seeing it at all, and `ai_confirm: true` asks a human before the
  AI connects (once per confirmation window);
- host key checks and approvals never pass through the AI;
- a first connection to an unpinned host is verified by a person at the window,
  or, when nobody is there (AI, MCP, scripts), trusted once by the daemon,
  recorded in the audit log (`host_key_trust`) and pinned, after which every
  connection is checked against the pin; a changed key is always an error.

Not implemented:

- TPM / Secure Enclave / hardware signing;
- code signing or macOS notarization (the OS may warn on first open);
- protection from a same-user process reading the agent's memory;
- an AI's very first connection to an unpinned host is not blocked (that would
  stall any unattended machine); that single trust is in the audit log;
- local paths are not confined by default: apart from the vault, the audit log
  and `~/.ssh`, an AI may upload or download any local file; set
  `upload_roots` / `download_roots` to confine it;
- update checks require GitHub; before the first release the settings page
  says there is no release yet;
- the browser's terminal is v1 (rendering + keyboard + resize, with a 2000-line scrollback, DSR/DA replies, SyncOutput hold and title): no selection / copy, no mouse reporting, no hyperlinks, no paste (`InputCommand "paste"` is not wired), no cursor blink; it parses bytes with the repository's own `internal/vtscreen` and paints with mygo's `ui` (the desktop still uses libghostty-vt and its rendering path is unchanged); the browser path has not been verified end to end in a real browser.

## Environment

| Variable | Purpose |
|---|---|
| `HUFU_VAULT` | override the vault path |
| `HUFU_ENDPOINT` | override the IPC endpoint |
| `HUFU_MASTER_PASSWORD` | unattended master password (explicit downgrade) |
| `HUFU_ASKPASS` / `SSH_ASKPASS` | external password helper |
| `HUFU_NO_AUTOSTART` | do not auto-start the agent from CLI/MCP |
| `HUFU_AI_PARTICIPATION` | hand the global AI participation to the `hufu-ssh mcp` process: `allow` / `ask` / `deny` (case-insensitive and trimmed; unset or invalid stays `ask`, an invalid value is logged) |
| `HUFU_LOCAL_SHELLS` | add local shells: `label=command args…`, OS path-list separator |
| `MYGO_GHOSTTY_VT` | override the libghostty-vt path |
| `MYGO_MIRROR` | mirror prefix for `make native` |
| `HUFU_AUDIT_MAX_BYTES` | byte cap of one audit file (16 MiB by default); past it the trail rotates |
| `HUFU_AUDIT_ROTATE_HOURS` | audit rotation period (24 hours by default) |
| `HUFU_AUDIT_RETENTION_DAYS` | how long rotated audit files are kept (30 days by default) |
| `HUFU_LOG_LEVEL` | floor for the server log: `debug` / `info` (default) / `warn` / `error` |
| `HUFU_LOG_MAX_BYTES` | byte cap of one server log file (16 MiB by default) |
| `HUFU_LOG_ROTATE_HOURS` | server log rotation period (24 hours by default) |
| `HUFU_LOG_RETENTION_DAYS` | how long rotated server logs are kept (30 days by default) |
| `HUFU_UPDATE_SOURCE` | release source for self-update: replaces the `https://api.github.com/repos/<Repo>` part (the host must answer GitHub's release JSON); unset means GitHub |

## Build and release

`build/` is the only output directory: development binary, per-platform
staging, fetched terminal libraries, release archives and checksums all live
there.

```bash
make build                      # self-contained build/hufu-ssh(.exe) (= make desktop, GUI subsystem)
make desktop                    # same as make build: GUI subsystem (Windows: double-click opens, no console)
make cli                        # build/hufu-ssh-cli(.exe): console subsystem for CLI / MCP / serve (same embedded terminal library)
make build-dev                  # fast build, terminal library at runtime
make wasm                       # browser front end (wasm, ~11.6 MiB gzipped) → internal/webui/dist/, embedded in the binary
make package VERSION=0.1.0      # one platform's archive in build/
make checksums                  # build/SHA256SUMS.txt
make icon                       # logo.svg → ico/icns/png (+ Windows syso)
make native / make embed        # only fetch/embed the terminal library
make test / vet / fmt
make clean
```

A tag like `v0.1.0` is stripped to `0.1.0`; the executable inside every archive
is always `hufu-ssh` (`hufu-ssh.exe` on Windows), and only the archive name carries
the platform and version:

```text
build/
├── hufu-ssh(.exe)                                  # make build / make desktop (GUI subsystem)
├── hufu-ssh-cli(.exe)                                  # make cli (console subsystem)
├── hufu-ssh-0.1.0-windows-amd64.zip
├── hufu-ssh-0.1.0-linux-amd64.tar.gz
├── hufu-ssh-0.1.0-linux-arm64.tar.gz
├── hufu-ssh-0.1.0-darwin-arm64.tar.gz
└── SHA256SUMS.txt
```

Each package contains its own `SHA256SUMS.txt` for the executable(s); the
release-level `SHA256SUMS.txt` covers the archives.

### Terminal library

`make build` and `make package` fetch the target platform's libghostty-vt and
embed it in the executable. On first use it is extracted to
`~/.hufu-ssh/lib/vt/<sha256>/` and `MYGO_GHOSTTY_VT` points at it. The same
library is reused on later starts; a different version gets a different hash
directory. `MYGO_GHOSTTY_VT` overrides this. Embedded platforms: Windows
amd64/arm64, Linux amd64/arm64, macOS amd64/arm64.

### GitHub Actions

`.github/workflows/release.yml` triggers on `v*` tags:

1. test job: `make vet` + `make test` on Ubuntu;
2. matrix build: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64, windows/arm64;
3. each job uploads its archive;
4. release job downloads all artifacts, runs `make checksums`, creates a
   GitHub Release with the archives and `SHA256SUMS.txt`.

The repository also has `.github/workflows/ci.yml`, which runs on every pull request and every push to main: `gofmt -l` (tracked `.go` files only, never written back), `go vet ./...`, `go test ./...`, `CGO_ENABLED=1 go test -race` (cgo is switched on in the workflow: the Makefile's top-level `export CGO_ENABLED := 0` is for the static release binaries, and the race detector needs cgo), and `go build ./...` for the six release platforms (no embed tag, so nothing is downloaded). Two packages carry known data races today, `internal/gui` and `internal/op*`; they run in the non-blocking `race-known` job, everything else runs in the blocking `race` job, and the comment in the file says how to fold them back in.

## Open-source projects

| Project | License | Used for |
|---|---|---|
| [Go](https://go.dev) | BSD-3-Clause | language and runtime |
| [mygo](https://github.com/egoist/mygo) | MIT | window, UI toolkit, terminal widget |
| [Ghostty / libghostty-vt](https://github.com/ghostty-org/ghostty) | MIT | terminal parser and renderer |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | BSD-3-Clause | SSH client and host keys |
| [golang.org/x/term](https://pkg.go.dev/golang.org/x/term) | BSD-3-Clause | password prompts |
| [golang.org/x/sys, net, text, image](https://pkg.go.dev/golang.org/x) | BSD-3-Clause | platform, network, text and image support |
| [github.com/pkg/sftp](https://github.com/pkg/sftp) | BSD-2-Clause | SFTP transfers |
| [github.com/Microsoft/go-winio](https://github.com/microsoft/go-winio) | MIT | Windows named-pipe IPC |
| [github.com/ebitengine/purego](https://github.com/ebitengine/purego) | Apache-2.0 | loading libghostty-vt without cgo |
| [github.com/go-text/typesetting](https://github.com/go-text/typesetting) | BSD-3-Clause / Unlicense | terminal font shaping |
| [github.com/kr/fs](https://github.com/kr/fs) | BSD-3-Clause | walking local files |
| [Inter](https://rsms.me/inter/) | SIL OFL 1.1 | interface font |
| [JetBrains Mono](https://www.jetbrains.com/lp/mono/) | SIL OFL 1.1 | terminal font |

Exact versions and transitive dependencies are in `go.mod` / `go.sum`; the
font licences ship as `OFL-Inter.txt` and `OFL-JetBrainsMono.txt`.

## Layout

```text
main.go                 entry: window, CLI, MCP, agent
internal/agent          vault unlock, credentials, daemon
internal/config         hosts, policy, groups, secret references
internal/vault          Argon2id + AES-256-GCM
internal/daemon         SSH, exec, transfer, forward, approval, audit
internal/gui            desktop window, settings, updates, local shells
internal/localshell     local shell detection
internal/update         GitHub Releases, checksums, executable replacement
internal/vtlib          embed libghostty-vt and extract it
internal/mcp            MCP stdio server (thin, no credentials)
internal/client         the AI-side client
internal/ipc            named pipe / unix socket, mux sessions (DialMux / DialMuxAs / DialMuxConn)
internal/wire           hello frames and NDJSON mux frames
internal/opcap          op → capability table (fail closed; machine kinds hold no human-only capability)
internal/onagent        starts the embedded server when nothing answers on the local endpoint
internal/webui          embedded browser front end (wasm, gzip)
internal/webgate        browser gateway: static page + WebSocket /mux + bearer token check
internal/proto          requests, responses, error codes
scripts/buildtool       cross-platform staging, zip/tar.gz, checksums
scripts/fetchnative     fetch the terminal library for a target
scripts/genicon         logo.svg → ico / icns / png
packaging/              Linux desktop files, macOS Info.plist
.github/workflows/      ci (pull request and main gate), release (tag test, matrix build, release)
```

## Known limitations

- Release binaries are not signed or notarized;
- updates take effect on the next start, not in a running process;
- updating needs write permission to the executable's directory;
- GitHub's anonymous API rate limit applies (daily checks are well within it);
- the Windows `windowsgui` binary does not block PowerShell; use `cmd /c` or
  `Start-Process -Wait` in scripts.
- an upgrade refuses settings it cannot restore exactly and lists the reasons
  (healthcheck, compose-managed containers, built from an image ID, privileged /
  custom network / resource limits / log driver, ...), never guessing;
- firewall writes cover firewalld and ufw only — one rule deleted at a time and
  the open / close port form, both plan-first; nftables and iptables are
  read-only and this version does not write them;
- the service list runs `systemctl list-units --type=service --all --no-pager
  --plain --no-legend`; on an old systemd that does not know `--plain` no state
  is guessed (only the listed columns are read, tolerating the header and the ●
  marker); critical system services (sshd, the network stack, the systemd core,
  dbus, the firewall, auditd) have no write action on the 服务 page at all —
  run `systemctl` in a terminal yourself;
- schedules, firewall and services have their own pages in the session's 「系统」
  (System) pane — they read the host the session is connected to;
  the script library page keeps only the scripts and never connects to a
  host, so it has none of these three sub views; the 「脚本」 pane covers
  facts, checks, remediation and runbooks;
- the two `net-firewall` checks are SKIP when the answer cannot be decided (no
  firewall tool answered, unrecognised syntax, an nft ruleset without a chain
  hooked to input, a firewall block that reached the collector's line cap and
  may be truncated, an old snapshot without the derived fields): never PASS and
  never FAIL; rule order (DROP before ACCEPT) and source / interface matching
  are not simulated;
- the CVE check (`cve-baseline`) only makes version comparisons it can decide:
  no network, no backport or epoch knowledge; an epoch, a different letter
  convention, a different part count, two versions of one package name, no
  package list (no `dpkg-query` or `rpm`), an empty list, an old cached snapshot
  (before schema 4) or a package list cut at the 2000-line capture limit are all
  SKIP, never PASS and never FAIL; 「installed < fixed」 also flags older versions
  of a CVE that only affects a range (regreSSHion 8.5p1–9.7p1) and can still
  false-positive after a distribution backport; the built-in list is a
  hand-curated starter list, not verified online — the distribution's advisory
  is the authority, and a same-id entry in `~/.hufu-ssh/cve/` overrides one;
- the checkup history keeps the last 20 runs per host (`ops-status.json` v3,
  older entries roll off); only a real checkup that collected facts is
  appended — 「用上次采集离线复算」 updates the last conclusion but adds no
  history entry; a v2 conclusion migrates to one history entry, and an old
  snapshot without counts or without a target is not compared; another pack /
  profile is not compared either; 「已修复」 counts only last-FAIL → now-PASS
  (a SKIP or WARN now, or an id the pack no longer has, does not count);
- AI participation defaults to `ask`: a real run from a write tool or
  `runbook_run` is refused (the AI may only dry-run / plan; a human runs it in
  the window) until the script / step declares `ai: allow` or the global setting
  is `allow` (every change still asks for approval); `hufu-ssh mcp` never opens
  the vault and defaults to `ask`, so it needs `HUFU_AI_PARTICIPATION` to be set
  explicitly, and an invalid value stays `ask`;
- critical system services (sshd, the network stack, the systemd core, dbus,
  the firewall, auditd) are refused by the AI's service / timer write tools as
  well as by the 服务 page — no `ai` declaration and no global setting can lift
  that; run `systemctl` yourself in a terminal;
- “AI participation” applies only to the 59 plan-first write tools (one gate
  for both the AI and the `hufu_op` face) and to
  `runbook_run`; `ssh_exec` / `ssh_upload` / `ssh_download` / `ssh_safe_*` and
  the existing container / K8s / Compose write tools are still governed only by
  host policy, the approval gate and the audit trail; there is no AI write tool
  for the vault / keys, the audit log, the daemon policy or approval config, or
  the window's command policy (none may be added); explicitly not exposed:
  opening / stopping a port forward (tunnels open in the window only; the AI may
  edit the `forwards` config), the AI / MCP settings themselves (`ai.*` /
  `mcp.*`, self-widening, hard-denied), pinning a host key, temporary hosts and
  starting a live conversation in the panel (`ai_session_delete` only deletes
  saved conversation files); the script library's local file writes (`script_save` /
  `script_delete` / `script_import` / `script_export`, `completer_abbr_add` /
  `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`,
  `settings_set`, `ai_session_delete`): on the MCP / AI face the shared
  implementation runs them in place, so they never reach the daemon and have no
  approval prompt and no daemon audit entry; when the desktop window goes
  through mux the same op is run by the server (capability gate + audit), but
  the shared implementation itself still has no approval prompt (a known limit);
- the shell's own history files are read once per host; two session tabs opened
  at almost the same moment may each read them once (one extra read, harmless);
- a remote session sets only `TERM`, not `LANG` / `LC_ALL`: when the remote
  account's locale is not UTF-8, non-ASCII input such as Chinese is sent
  correctly but may echo back as `?` or garbled text; set `LANG=...UTF-8` in the
  remote shell's profile (e.g. `~/.bashrc`).
- the browser's terminal is v1 (rendering + keyboard + resize, with a 2000-line
  scrollback, DSR/DA replies, SyncOutput hold and title): no selection / copy, no
  mouse reporting, no hyperlinks, no paste (`bracketedPaste` helper is ready,
  `InputCommand "paste"` is not wired), no cursor blink; it parses bytes with the
  repository's own `internal/vtscreen` and paints with mygo's `ui` (the desktop
  still uses libghostty-vt and its rendering path is unchanged); the browser path
  has not been verified end to end in a real browser; a browser connection
  cannot `unlock` (unless `allow_remote_unlock`) or `create` a vault, and
  desktop capabilities (file dialogs, local shell, local file writes,
  self-update) answer with an explicit error in the browser;
- the Windows `hufu-ssh.exe` (`make build` / `make desktop` / `make package`)
  uses the windowsgui subsystem: in mintty / PowerShell / cmd the stdout of
  `server web-token`, `serve` and `-h` is invisible and the passphrase prompt
  cannot read the terminal (`read passphrase: Access is denied`) — use `make cli`
  (`build/hufu-ssh-cli.exe`, console subsystem) for the CLI / MCP / `serve` in a
  terminal, or redirect the windowsgui output to a file and pass
  `HUFU_MASTER_PASSWORD=…` in the environment.
- crash guard: every frame drawn in the main window and in a torn-out window is
  wrapped in a recover — a panicking frame costs that frame only (the screen
  says 界面绘制出错（已记入崩溃日志） plus where it happened and the log path, and
  the app keeps running) and the record is appended to `~/.hufu-ssh/crash.log`
  (time, version, pid, where, panic value and the goroutine stack; the system
  temp directory when the home directory cannot be found); a panic on the way up
  in main is written to the same file and exits with status 3; fatal runtime
  errors (concurrent map writes, a panic in an unrecovered goroutine) are pointed
  at that file too; when crash.log was written within 24 hours the start page
  says 上次异常退出（MM-DD HH:MM），详情见 <path>; frame panics are not throttled
  yet.
