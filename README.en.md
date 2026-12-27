# Hufu (hufu-ssh)

[English](README.en.md) | [中文](README.md)

<img src="internal/gui/assets/logo.svg" width="112" height="112" alt="Hufu: a paper tiger tally on ink, split by an interlocking seam">

**The tallies match; the credentials stay here.**

hufu-ssh — Hufu, the tiger tally — is a single-binary SSH client: a desktop
window, an embedded AI Copilot, a script-facing CLI, an MCP server and the
credential-holding agent are one program. A tiger tally only worked when its two
halves matched; here the AI side gets nothing but policy-checked limited
operations, while the master password, private keys, login passwords and sudo
passwords live only in the local agent and in an Argon2id + AES-256-GCM
encrypted vault.

> Pre-1.0. The CLI's JSON shapes and exit codes are already treated as a
> stable contract.

## Features

- **Embedded AI Copilot**: a right-side panel chats with a configurable model,
  feeds it the current session and host state, lists the commands it ran on its
  own tab, and keeps the conversation across turns; everything it may do is
  bounded by host policy and approvals.
- **One binary**: no arguments opens the window; arguments run the CLI, MCP or
  agent.
- **Credentials stay local**: AI processes never read the master password or a
  private key.
- **Real terminal**: the GUI embeds Ghostty's libghostty-vt with alternate
  screen, mouse reporting, bracketed paste, hyperlinks, IME, zoom and
  scrollback. Every release embeds the native library for its platform.
- **Desktop workflow**: draggable tabs, session groups, local shells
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
make build          # build/hufu-ssh(.exe), self-contained (embedded terminal library)
make build-dev      # fast build; terminal library is fetched at runtime
make run            # build and run
make test           # unit + in-process SSH/SFTP e2e + headless UI tests
make vet
```

`make build` downloads and embeds libghostty-vt for the target platform on the
first run (`MYGO_MIRROR=https://ghproxy.net` if GitHub is blocked).

## CLI

```bash
hufu-ssh                      # open the desktop window (same as hufu-ssh gui)
hufu-ssh gui [--vault PATH] [--endpoint ADDR]
hufu-ssh mcp                  # MCP on stdin/stdout, no credentials
hufu-ssh daemon               # foreground agent
hufu-ssh agent --auto         # internal: on-demand agent
hufu-ssh init [--vault PATH] [--force]
hufu-ssh passwd [--vault PATH] [--endpoint ADDR]
hufu-ssh config show|edit|import
hufu-ssh hosts
hufu-ssh ping <host>
hufu-ssh monitor <host>       # health snapshot (same JSON as ssh_health)
hufu-ssh monitor history <host> [--since 6h] [--until 1h] [--step 1m]
                             [--range 1h|24h|7d|all] [--purge]
                              # read the history saved under ~/.hufu-ssh/monitor; --purge deletes it (approval-gated)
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
- **Split panes**: `Ctrl+Shift+\` (left/right) and `Ctrl+Shift+-` (top/bottom)
  open a new session of the same host (or the same local shell) beside the
  current pane; `Ctrl+Alt+Shift+arrows` or a click moves between panes;
  `Ctrl+Shift+X` closes the current pane (a lone pane is left alone: close the
  tab with `Ctrl+Shift+W`); `Ctrl+Shift+M` enlarges or restores it. Every pane
  is a full session with its own toolbar, panes and health sampler, and the AI
  and completion follow the active pane.
- **Local shells**: the home page and `+` menu open a local shell. Windows
  detects PowerShell 7, Windows PowerShell, cmd, Git Bash/MSYS and installed
  WSL distributions; macOS/Linux detect `$SHELL`, zsh, bash, fish, nushell,
  elvish and xonsh. `HUFU_LOCAL_SHELLS` adds custom entries. Local sessions
  never touch the agent or the vault. Local shell tabs also intercept and draw
  `mdview` / `xup` / `xdn` in the terminal (paths are read as that shell sees
  them; cmd / PowerShell cannot report their working directory, so relative
  paths are refused), and they have command completion too.
- **Command completion**: works in remote sessions and local shell tabs alike.
  Candidates appear from the first character typed (prefix matches first; after
  a space it completes the next argument token; word-start, substring and
  one-typo matches need 3+ characters): they come from this machine's records
  (`~/.hufu-ssh/complete/`, per host) and the shell's own history files
  (`~/.bash_history`, `~/.zsh_history`, `$HISTFILE` — hints only, lower weight,
  scrubbed the same way, never written to local records). `Tab` accepts, `↑` /
  `↓` picks, `Esc` closes; after moving with arrow keys or pressing `Tab`,
  typing again reads the draft back off the screen and completion resumes
  (accepting replaces the whole line). See the 「命令补全」 section of
  `internal/gui/help/help.html`.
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
  are refused with the reasons listed. See the 「容器与集群」 section of
  `internal/gui/help/help.html`.
- **System**: the 「系统」 (System) button on the session toolbar (not on local
  shell tabs) reads this session's host and has three sub views: 定时任务
  (schedules — read `crontab -l`; adding or deleting an entry writes the whole
  crontab back as base64 after showing the new content and the exact command;
  also lists `systemctl list-timers` and can start / stop / enable / disable a
  timer or trigger its service now), 防火墙 (firewall — read-only probe of
  firewalld / ufw / nftables / iptables and their rules; only firewalld and ufw
  get an open / close port form, nftables and iptables are read-only), 服务
  (services — `systemctl list-units` list with a filter, `systemctl show`
  details and the last 200 `journalctl` lines, start / stop / restart / reload /
  enable / disable, with `--now` available for enable / disable). Writes again
  go "show the exact command → confirm → approve → run"; see the 「运维」 section
  of `internal/gui/help/help.html`.
- **Servers**: grouped list with search, connect/edit/delete, create/rename/
  ungroup groups, and move a host between groups from its row.
- **Files**: dual-pane SFTP with upload/download, mkdir, rename, delete,
  permissions and a transfer queue.
- **Forwarding**: local/remote/dynamic tunnels, started with a session and
  shown with their status and errors.
- **Monitor**: load, memory, disk, processes and logged-in users with
  80%/90% warning colours.
- **Operations window**: the 「运维」 button on the title bar menu row (or
  `Ctrl+Shift+6`) opens a window of its own — it is not a mode of the session
  toolbar. It picks a host at the top (the active session's host by default,
  else the first configured host), then shows the pages Scenes / Checks /
  Facts / Safe actions / Runbook. The Scenes page lists six built-in cards
  (Dengbao 2.0 level-3 checks, SSH security baseline checks, SSH hardening,
  OpenSSH upgrade, CVE remediation, account password rotation): each carries
  its name, one sentence, a 「内置」 ("built in") badge and a button, and a
  click switches to the page that runs it with the pack or runbook already
  selected. See the 「运维」 section of `internal/gui/help/help.html`.
- **Host keys**: TOFU by default, with no `~/.ssh/known_hosts` needed. In the
  window the first connection shows a SHA256 fingerprint to pin; an AI, MCP or
  script has nobody to ask, so it trusts the key on first use, records it in the
  audit log and pins it, and later connections are verified against the pin. A
  changed key is always an error: both fingerprints are shown and a confirmation
  checkbox is required after checking it out of band.

### AI Copilot panel

The right side of the window is the built-in AI panel; drag the divider to
resize, double-click it to return to the default split.

- **Chat**: streamed replies, with the model's thinking folded to one line you
  can expand; the conversation carries over across turns.
- **Model**: switch between the models enabled in your configuration, just above
  the input row.
- **Commands**: a separate tab listing the commands the model actually ran (or
  asked local tools to run), kept apart from the conversation.
- **Context**: sends the current session's recent terminal output, host info,
  the terminal's current state (busy or not, size, last line on screen) and the
  health summary so the model understands what you are working on.
- **Filling the terminal**: the AI can put one command on the input line of the
  active tab (fill only, no Enter by default). `ai.policy.terminal` defaults to
  `fill`; `execute` is an explicit opt-in that asks for confirmation before the
  Enter is sent; `off` turns it off.
- **Asking the AI in the terminal**: type `ai <plain-language request>` in a
  remote terminal and the answer is drawn above the prompt; it shares the same
  conversation as the panel (ask again for another round; Ctrl+C interrupts).
- **Memory**: an optional long-term memory file, stored in the app data
  directory by default.

Enable the panel and set its endpoint and key in settings (see `ai` under
Configuration). Its actions still go through policy, approval and the audit log,
the same constraints MCP runs under.

### Settings

The gear button opens a two-pane settings window:

| Page | Contents |
|---|---|
| Language | 中文 / English / Follow system; applies immediately |
| Appearance | Follow system / Light / Dark + 6 themes (Warm Paper / Mint / Ink Navy / Warm Charcoal / Forest / Night Lights); the title-bar theme button picks any of the 9 in one click |
| Terminal | Palette (follows the theme by default), 16-colour preview, font notes |
| Security | Change the vault master password in place |
| About | Version, update check, auto-update options and the open-source list |

Updates are checked against GitHub Releases (once a day by default; dev builds
skip automatic checks). Manual checks are in About. If an update is available,
the app downloads the matching archive, verifies the release `SHA256SUMS.txt`
and the archive's inner checksum, installs the new executable and asks for a
restart. Automatic download/install is opt-in.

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

Tools, grouped by purpose:

- **Core transport**: `ssh_hosts`, `ssh_ping`, `ssh_exec`, `ssh_upload`,
  `ssh_download`
- **State reading**: `ssh_health`, `ssh_sample`, `monitor_history`
- **Safe wrappers**: `ssh_safe_{rm,write,rsync,dd,mkfs,mount,chmod,chown,kill,service,firewall,account,package,cron}`
  — write operations go through validated wrappers that check arguments before
  running

`ssh_exec` supports `sudo`, PTY, timeouts and output limits; every action is
checked against the host's `policy` `block`/`review`, `approval` and optional
path roots. MCP callers can additionally set `allow` / `approval` / `deny` per
`server`, `server.tool` or `*` through `mcp.permissions`.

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
      "block": [
        {"cmd": "reboot"}, {"cmd": "shutdown"}, {"cmd": "mkfs"},
        {"cmd": "rm", "arg": "-rf", "path": "/"}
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
      "elevate": {
        "mode": "sudo",
        "password": "env:HUFU_PROD_SUDO"
      }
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
      "include_recent_output": true,
      "recent_lines": 50,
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
- `upload_roots` / `download_roots`: optional local path allow-lists. Empty means
  no directory restriction (the vault, audit log and `~/.ssh` are always
  blocked); set them to confine AI/CLI local files to those directories.
- `defaults.groups` orders the groups; host `group` values are added to it.
- `defaults.policy`: the global shell command policy, parsed from an AST.
  Commands matching `block` are refused; commands matching `review` open an
  approval window for a human; anything in neither list runs. Rule fields are
  `cmd` (command name), `arg` (argument substring) and `path` (path prefix); an
  empty field means no restriction. Commands containing variables or nested too
  deeply for static analysis always go to review.
- `ai`: settings for the embedded Copilot. `enabled` turns the panel on;
  `endpoint` / `api_key` point at the model service (the key accepts `env:` /
  `file:` references too); `models` lists selectable models and `active_model`
  picks the current one; `ai.policy.approval` is the approval stance for AI
  actions (`auto` / `elevate` / `always`) and `max_concurrent` caps concurrency;
  `ai.policy.terminal` decides whether the AI may write into the active
  terminal (`fill` types only / `execute` asks first / `off`);
  `context` decides what terminal and host information the model may see;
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

In the window, Settings → Security re-encrypts through the in-process agent
without locking.

## Security model

Implemented:

- Argon2id (3 passes, 64 MiB, 4 lanes) + AES-256-GCM vault;
- the master password only enters the local agent; the CLI, MCP and AI
  processes hold no credentials;
- interactive shells exist only inside the GUI process, never on the AI
  socket;
- AI operations are limited to specific actions (exec, upload, download, state
  reads and safe wrappers) and checked by the host policy's `block` / `review`,
  `ai.policy.approval`, optional path roots and approvals;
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
  says there is no release yet.

## Environment

| Variable | Purpose |
|---|---|
| `HUFU_VAULT` | override the vault path |
| `HUFU_ENDPOINT` | override the IPC endpoint |
| `HUFU_MASTER_PASSWORD` | unattended master password (explicit downgrade) |
| `HUFU_ASKPASS` / `SSH_ASKPASS` | external password helper |
| `HUFU_NO_AUTOSTART` | do not auto-start the agent from CLI/MCP |
| `HUFU_LOCAL_SHELLS` | add local shells: `label=command args…`, OS path-list separator |
| `MYGO_GHOSTTY_VT` | override the libghostty-vt path |
| `MYGO_MIRROR` | mirror prefix for `make native` |

## Build and release

`build/` is the only output directory: development binary, per-platform
staging, fetched terminal libraries, release archives and checksums all live
there.

```bash
make build                      # self-contained build/hufu-ssh(.exe)
make build-dev                  # fast build, terminal library at runtime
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
├── hufu-ssh(.exe)                                  # make build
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
2. matrix build: linux/amd64, linux/arm64, darwin/arm64, windows/amd64;
3. each job uploads its archive;
4. release job downloads all artifacts, runs `make checksums`, creates a
   GitHub Release with the archives and `SHA256SUMS.txt`.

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
internal/ipc            named pipe / unix socket
internal/proto          requests, responses, error codes
scripts/buildtool       cross-platform staging, zip/tar.gz, checksums
scripts/fetchnative     fetch the terminal library for a target
scripts/genicon         logo.svg → ico / icns / png
packaging/              Linux desktop files, macOS Info.plist
.github/workflows/      tag test, matrix build, release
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
- firewall writes cover firewalld and ufw only; nftables and iptables are
  read-only and this version does not write them;
- the service list runs `systemctl list-units --type=service --all --no-pager
  --plain --no-legend`; on an old systemd that does not know `--plain` no state
  is guessed (only the listed columns are read, tolerating the header and the ●
  marker);
- the shell's own history files are read once per host; two session tabs opened
  at almost the same moment may each read them once (one extra read, harmless);
- a remote session sets only `TERM`, not `LANG` / `LC_ALL`: when the remote
  account's locale is not UTF-8, non-ASCII input such as Chinese is sent
  correctly but may echo back as `?` or garbled text; set `LANG=...UTF-8` in the
  remote shell's profile (e.g. `~/.bashrc`).