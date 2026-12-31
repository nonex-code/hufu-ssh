# 虎符 hufu-ssh

[中文](README.md) | [English](README.en.md)

<img src="internal/gui/assets/logo.svg" width="112" height="112" alt="虎符：墨底白符，虎首中轴有一道互锁的符缝">

**虎符合一，凭据不出本机。**

hufu-ssh 是一个单二进制的 SSH 客户端：桌面窗口、内置 AI Copilot、给脚本用的 CLI、
MCP 服务器和服务端（`hufu-ssh serve`）都在同一个程序里。客户端与服务端各持一半凭据，合上才生效：
AI 只拿到受策略约束的受限操作通道，主密码、私钥、登录口令和提权口令则只存在于服务端
进程内存和 Argon2id + AES-256-GCM 加密的 vault 中。桌面窗口现在也是服务端的 mux 客户端、
自己不持有凭据：本地 IPC、远程 TLS 与浏览器 WebSocket 三种连接走同一套 wire 帧（hello + NDJSON mux）
与同一张 op 表。

> 项目还在 1.0 之前；CLI 的 JSON 结构和退出码已经当作稳定契约维护。

## 特性

- **内置 AI Copilot**：主窗口的页面标签直接对话（也能停靠成会话区右侧的侧栏），模型可选、上下文自动带上当前会话与主机状态，
  运行过的命令在「命令」页单独成表，对话跨轮保留；AI 的能力受主机策略与审批约束。
- **一个二进制**：双击打开窗口，带参数就是 CLI / MCP / 服务端（`serve`）。
- **凭据只在服务端**：桌面窗口、CLI、MCP 与浏览器都是服务端的客户端，不读主密码、不读私钥；所有敏感操作由服务端完成。
- **一套协议，三种连接**：本地 IPC（unix socket / named pipe）、远程 TLS、浏览器 WebSocket（`serve --web`）发同一套 wire 帧、用同一张 op 表；桌面窗口在本地端点没人应答时按需拉起内嵌服务端。
- **真终端**：GUI 内嵌 Ghostty 的 libghostty-vt，支持备用屏、鼠标上报、括号粘贴、超链接、
  IME、缩放、滚动缓冲；Linux / macOS / Windows 的发布包都内嵌对应平台的终端库。
- **桌面体验**：标签拖动排序与拖出成独立窗口、页面标签（设置 / 服务端 / 资产 / 脚本库 / 命令策略 / 审计 / 命令补全 / 审批收件箱 / 监控 / 帮助 / AI Copilot）、会话分组、本机 shell（PowerShell / cmd / WSL / Git Bash /
  `$SHELL`）、SFTP 双栏文件面板、端口转发、主机概览。
- **可审计**：动作、命令、结果写入审计日志；AI 动作可按策略弹窗审批。
- **自动/手动更新**：从 GitHub Releases 检查更新、校验 SHA256 并替换可执行文件。

## 快速开始

### 使用发布包

从 [GitHub Releases](https://github.com/nonex-code/hufu-ssh/releases) 下载对应平台的压缩包：

| 平台 | 文件 | 解压后 |
|---|---|---|
| Windows | `hufu-ssh-<version>-windows-amd64.zip` | `hufu-ssh.exe` + `logo.ico` |
| Linux | `hufu-ssh-<version>-linux-{amd64,arm64}.tar.gz` | `hufu-ssh` + 桌面图标/入口 |
| macOS | `hufu-ssh-<version>-darwin-arm64.tar.gz` | `hufu-ssh.app` + 裸 `hufu-ssh` |

Windows 解压后双击 `hufu-ssh.exe` 打开窗口；Linux 解压后运行 `./hufu-ssh`，需要应用菜单图标时再运行
`install-icons.sh`；macOS 解压出 `hufu-ssh.app`，首次打开可能需要在 Finder 里右键 → 打开
（包未签名/公证）。Windows 的二进制是 `windowsgui` 子系统，双击不会弹控制台黑窗。

### 从源码构建

需要 Go 1.27+（版本以 `go.mod` 为准）和 Git。Linux 构建不需要 cgo。

```bash
make build          # → build/hufu-ssh（Windows：build/hufu-ssh.exe），GUI 子系统，已内嵌终端库（= make desktop）
make desktop        # 同 make build：GUI 子系统（Windows 双击开窗、不弹控制台）
make cli            # → build/hufu-ssh-cli(.exe)：控制台子系统，CLI / MCP / serve 用（同样内嵌终端库）
make run            # 构建并运行
make test           # 单元 + 进程内 SSH/SFTP 端到端 + 无窗口 UI 测试
make vet
make wasm           # 构建浏览器前端（wasm，gzip 后约 11.6 MiB）并内嵌进二进制
```

`make build` 会为目标平台下载并内嵌 libghostty-vt，首次构建需要网络（可用
`MYGO_MIRROR=https://ghproxy.net`）；开发时想跳过下载用 `make build-dev`。
发布包用 `make package`。

程序有两种形态：**`make build`（= `make desktop`）是 GUI 子系统**（Windows 上双击开窗、不弹控制台），
**`make cli` 是控制台子系统**（`build/hufu-ssh-cli(.exe)`，stdout/stderr 与主密码提示在 cmd / PowerShell / mintty 都正常，
同样内嵌终端库），用于 CLI / MCP / `serve`；其它平台上两者只是同一份程序写在不同文件名。

`make wasm` 把程序编成 `GOOS=js GOARCH=wasm`，连同 Go 自带的 `wasm_exec.js` 一起 gzip 后放进
`internal/webui/dist/`（wasm 45.96 MiB raw / 11.58 MiB gzip，连同 `wasm_exec.js` 共约 11.59 MiB，被二进制内嵌），`hufu-ssh serve --web` 就是靠它把页面
发给浏览器。不跑 `make wasm` 也能编译和运行，只是页面上会写明前端未构建。

## 命令行

```bash
hufu-ssh                      # 打开桌面窗口（同 hufu-ssh gui）
hufu-ssh gui [--vault PATH] [--endpoint ADDR]
hufu-ssh mcp                  # 在 stdin/stdout 上说 MCP，无凭据
hufu-ssh mcp --flat-tools     # 平铺工具面：旧的 113 个独立工具
hufu-ssh serve [--vault PATH] [--endpoint ADDR] [--idle-lock 30m] [--no-idle-lock]
               [--listen ADDR [--allow-remote]] [--web [--web-addr ADDR] [--allow-remote]]
                              # 服务端形态：前台常驻、持有 vault（等价旧的 daemon）
                              # --listen 再开 TLS 1.3；--web 在同一进程里起浏览器入口（默认 127.0.0.1:7444）
hufu-ssh server embedded [--vault PATH] [--endpoint ADDR] [--idle-lock 30m]
                              # 内嵌服务端：单机零配置，由 CLI/MCP 按需拉起
hufu-ssh daemon               # 别名（= serve），旧脚本照旧
hufu-ssh agent --auto         # 别名（= server embedded），旧客户端仍按这个名字拉起
hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]
                              # 设备侧：核对 pin 后兑换配对串，成功才写 device.key / servers.json（0600）
hufu-ssh server pair --device NAME --kind desktop|cli|mcp|ai|agent
                              --caps a,b --addr HOST:PORT [--data-dir DIR]
                              # 服务端侧：签发一次性配对串（10 分钟过期）
hufu-ssh server web-token --device NAME --kind desktop|cli|agent|ai|mcp --caps a,b
                              [--data-dir DIR] [--vault PATH] [--json]
                              # 服务端侧：为浏览器签发 bearer token（只存 SHA-256；同名设备再签发 = 轮换）
hufu-ssh server device list | revoke <id> [--data-dir DIR]
                              # 服务端侧：设备台账 / 吊销（下一次握手就拒）
hufu-ssh server --print-unit systemd|launchd|windows [--vault PATH] [--endpoint ADDR]
                              # 只打印服务单元文本（systemd / launchd / Windows），不落盘
hufu-ssh server backup --out FILE [--data-dir DIR] [--no-ai-sessions] [--no-facts] [--monitor-days N]
                              # 服务端侧：打包数据目录（vault 密文、server.json、审计、策略、脚本库、调度、会话、事实、监控）
hufu-ssh server restore FILE --data-dir DIR [--force]
                              # 服务端侧：按 MANIFEST 校验后恢复（0700/0600）；输出带 server_key 提示
hufu-ssh init [--vault PATH] [--force]
hufu-ssh passwd [--vault PATH] [--endpoint ADDR]
hufu-ssh config show|edit|import
hufu-ssh audit query [--since S] [--until S] [--host H] [--actor A] [--source S]
                     [--op O] [--tool T] [--session S] [--result ok|failed|denied]
                     [--device D] [--format json|jsonl|csv] [--limit N] [--cursor C]
                     [--audit-log PATH] [--out FILE]
                              # 只读本地审计日志（不解锁 vault、不连 daemon）；csv 19 列
hufu-ssh doctor [--json] [--strict]
                              # 自检：版本、路径、端点、审计/日志轮转、webhook 状态（目前恒为 unknown）
                              # --strict 有检查失败才退 1，默认仍退 0；报告只增字段不改旧字段
hufu-ssh hosts
hufu-ssh ping <host>
hufu-ssh monitor <host>       # 健康快照（同 ssh_health 的 JSON）
hufu-ssh monitor history <host> [--since 6h] [--until 1h] [--step 1m]
                             [--range 1h|24h|7d|all] [--purge]
                              # 读 ~/.hufu-ssh/monitor 里保存的历史（默认不落盘）；--purge 删历史，走审批门
hufu-ssh cluster ls [--endpoint ADDR]
hufu-ssh cluster show <name> [--endpoint ADDR]
hufu-ssh cluster monitor <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
                              # 并发读每台成员的快照，输出集群监控矩阵（JSON）
hufu-ssh cluster diff <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
                              # 跨主机对比五件事（os.id / os.version_id / os.kernel / os.arch / sshd.version），输出 JSON
hufu-ssh cluster run <cluster> (--cmd "<命令>" | --runbook <id|文件>) [--dry-run]
                              [--concurrency N] [--fail-fast] [--batch-size N] [--pause S]
                              [--timeout S] [--report-dir DIR] [--endpoint ADDR]
                              # 在集群的每台成员上跑一条命令或一个脚本库脚本，输出批量矩阵（JSON）
hufu-ssh exec <host> [--sudo] [--pty] [--tail] [--workdir DIR] [--timeout S] -- <cmd...>
hufu-ssh upload <host> <local> <remote> [--mkdir] [--verify]
hufu-ssh download <host> <remote> <local> [--verify]
hufu-ssh version
```

除 `version`/`help` 外，CLI 每次输出一个 JSON 对象，诊断信息走 stderr。退出码：

| code | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 用法 / 配置错误 |
| 2 | 未解锁、连接、认证、host key 失败 |
| 3 | 远端命令返回非 0 |
| 4 | 传输失败（含校验失败） |
| 5 | 被策略阻止 |
| 6 | agent 不可用 |
| 124 | 超时 |

较新的错误码沿用上表：`config_stale`、`session_gone`、`not_writer`、`approval_already_decided` 走 **1**，**其它没有列出的错误码同样走默认的 1**；`unlock_required`（vault 锁着且没人能问主密码）走 **2**；`approval_timeout` 与 `timeout` 走 **124**；`approval_unavailable` 与 `approval_denied` 走 **5**。

CLI/MCP 发现端点不存在时会自动拉起 `hufu-ssh agent --auto`，由它询问主密码。

**集群任务（`cluster run`）**：在集群的每台成员上跑一条命令或一个脚本库脚本。`--cmd` 与 `--runbook` 恰好给一个；`--dry-run` 只能配 `--runbook`（配 `--cmd` 是用法错），只跑只读守卫；`--concurrency` 是同时跑几台，默认 5（≤0 取默认，>32 夹到 32）；`--fail-fast` 第一台失败后不再派发新的主机；`--batch-size N` 把成员分批（0 = 不分批，>0 是每批台数），`--pause S` 是批间停顿的秒数（可带小数，如 `0.5`）；`--timeout S` 是**每台**的预算，默认 20 秒（≤0 或 >300 是用法错）；`--report-dir DIR` 存 runbook 每台的报告。输出一个 JSON：`{"cluster", "task_id", …BatchReport}`——`targets`、`results`（每台一行 `host` / `status` / `exit_code` / `stdout` / `stderr` / `error_code` / `error` / `duration_ms`）、`duration_ms`，用了 `--batch-size` 时还有 `batch_size` / `pause_between_ms`；runbook 行的 `stdout` 是短摘要（首行 `结果：ok|failed|blocked`，后面每步一行 `#序号 名称 状态`）。退出码沿用上面的表：没有失败行 0；失败行全是拒绝（审批、策略、路径、提升）为 5；有别的失败为 3（拒绝和真实失败并存也算 3）；未知集群或用法错 1；集群存在但一个成员也没有不是错——不发任何请求，`targets` 与 `results` 是空数组，退出 0。每台发出的是一或多次普通 `OpExec`：命令任务的 `Tool` 是 `cluster_run`，runbook 的步骤是 `runbook_step`、facts 采集是 `runbook_facts`，`SessionID` 是这次任务的 id `cluster-<集群>-<UTC 时间>`（runbook 每台是 `<task_id>-<host>`），所以审计日志里整轮是一条 trace；runbook 的真跑步骤照样弹人工审批（同 `hufu-ssh run`），`--dry-run` 只跑只读守卫。每台的 `--timeout` 同时随请求下发到 daemon（`Request.Timeout`，向上取整到秒），到点由 daemon 中止远端命令并返回超时行（带已有输出），不是只断客户端。

**集群对比（`cluster diff`）**：跨主机对比一个集群的五件事：`os.id`、`os.version_id`、`os.kernel`、`os.arch`、`sshd.version`。每台成员一次只读 facts 采集（`Tool` 是 `cluster_diff_facts`，会话 id `cluster-<集群>-<UTC 时间>-<host>`）；`--concurrency` 默认 5（夹到 32），`--timeout` 每台默认 60 秒（1..300）且随请求发给 daemon；输出 `{ok, cluster, hosts, failed, fields[{name, same, values{host: value}}], started_at, duration_ms}`——`same` 指「报告的台里非空值只剩一个」（没人报 = false，没答的台写空串、不参与投票）；一台失败进 `failed`、`ok` 变 false，但命令仍退出 0；未知集群或用法错退出 1；空集群不发请求：`hosts` 空、五个字段都在、`ok` 为 true。

## 桌面窗口

```
┌───────────────────────────────────────────────────────────────┐
│ [⌂] ●prod × ▣+                                  ⌗  ⧉ ☾ ⚙ 🔒  │
├───────────────────────────────────────────────────────────────┤
│ prod  ✓connected                    _  📁  ⇄  ◔  ⧉  ✎        │
│ prod $ ls                                                     │
└───────────────────────────────────────────────────────────────┘
```

- **标签**：同一主机可以开多个会话；标签可拖动排序，拖到另一个标签左/右半边决定插入位置，
  拖到 `+` 移到末尾；右键可复制/断开。主页标签固定。
- **页面标签**：设置 / 服务端 / 资产 / 脚本库 / 命令策略 / 审计 / 命令补全 / 审批收件箱 / 监控 / 帮助 / AI Copilot（后者只在 AI 已配置时出现在菜单行上）这十一个页面是主窗口标签栏里的**页面标签**（图标 + 标题 + ✕；菜单行按钮与页面标签用同一个图标：设置 gear、服务端 server、资产 stack、脚本库 script、命令策略 shield、审计 audit、命令补全 keyboard、审批收件箱 inbox、监控 gauge、帮助 help、AI Copilot bot），排在会话标签后面，不再各开一个窗口：菜单行按钮或快捷键打开它们，同一页面只有一个标签，再点一次只把已开的标签切到前面；选中后内容区整块换成该页面，主窗口标题写 `hufu-ssh — <页面名>`（AI 侧面板属于会话侧，页面在前时不画）。`Esc` 回到会话区、不关页面标签（「资产」页先清筛选、再按一次才回）。`Ctrl+Tab` / `Ctrl+Shift+Tab` 循环首页、会话标签再到页面标签（按打开顺序）、回到首页，`Ctrl+Alt+数字` 只选第 n 个会话标签（页面标签没有编号；页面在前时按它会离开页面、切回会话区并显示那个会话，键盘焦点交回终端）；`Ctrl+Shift+W` 关的是当前标签：页面在前时关页面标签，会话在前时关会话标签；`Ctrl+Shift+T`（回首页）同样会离开页面并显示首页（页面标签保留）。点 ✕ 关掉页面标签，页面自己的状态留在程序里，再开还是原来那样（关掉最后一处展示时会跑页面自己的清理，见下条）。
- **每个服务端一份工作区**：标签条只画当前服务端的会话与页面标签；切服务端会把这一份的页面标签、已展开的行与各页的查看状态一起换掉——设置页当前页签、资产页的搜索 / 标签与分组筛选 / 勾选的主机 / 展开的行、那台服务端的主机列表与审计尾巴、脚本库选中的脚本与那台服务端的体检结论（`ops-status`，走 `ops_status_get` / `ops_status_save`）与用户 runbook、批量对话框的结果、集群的矩阵与运行结果、补全页待确认的选择，切回来原样恢复。还在跑的主机读取 / 批量执行 / 集群矩阵读取与集群运行留在它开始的那台服务端上（请求走那台服务端的连接，结果只落回它那一份状态），切回来还在；别的服务端的会话只能从「全部标签」菜单进。
- **服务端页面（配对、切换、解除配对）**：菜单行第一组的「服务端」按钮（图标 server，**没有快捷键**）打开主窗口的「服务端」页面标签，它**替掉了原来的「总览」页**：本机内嵌（内置的那一台，永远排第一行）与这台设备配对过的每一台远端（远程）同在一张清单里，一行一台（服务端名 + 状态词 + 待审批数（有 `approve` 权能时）+「当前」标记）；点一行在它正下方展开详情（地址（本机内嵌写「本机 IPC 端点」）/ 类型（本机内嵌 | TLS 远端）/ 服务端 ID / 设备（设备名 · 设备 id）/ 配对时间 / 本设备权能 / 待审批），面板底部是「设为当前服务端」「重连」（这一行需要重连时就有）「解除配对」（只有配对过的远端才有：第一次点原地换成「确认解除配对」/「取消」，第二次才删 `servers.json` 里那一条——`pairing.RemoveServer`，原子写回、幂等；`device.key` 保留；删掉当前服务端时窗口落到本机内嵌），一次只展开一行。头部是标题「服务端」+「添加服务端…」「重连」（当前服务端需要重连时；本机内嵌就是列表第一行，切到它点那一行即可，头部没有单独的「使用本机内嵌」按钮）：点「添加服务端…」在按钮行正下方展开配对表单（配对链接 `hufu-pair://…` + 设备名（可空）+ 配对 / 取消，错误与成功都写在表单里），配对客户端与 `hufu-ssh connect` 是同一份实现（`internal/pairing` 的 `PairClient`），只有服务端接受之后才写 `device.key` 与 `servers.json`。这一页属于本设备（client-local）：没有服务端、离线、vault 已锁、缺 `read` 权能时都能打开。首页（主页标签）上不再有「当前服务端」「全部服务端」两块，只剩状态提示 / flash 行、本机 shell 行与主机列表。
- **服务端选择器（菜单行左端）**：一行按钮（服务端图标用状态色 + 当前服务端名 + 待审批数 + ▾），点开是下拉：最上面两条**不可点的信息行**（「本设备权能：…」与「连接：<状态> · 主机 N 台 · 待审批 N」）→ 一条分隔 → 每个服务端一行（状态词 · 名字，当前行带勾，点一行就切换；本机内嵌也在其中，排第一行，内置的那台与远程的各是一行）→ 一条分隔 → 「管理服务端…」（打开服务端页面）/「添加服务端…」（打开服务端页面并展开配对表单）/「重连」（当前服务端需要重连时）。没有服务端时状态带的「添加服务端…」同样打开服务端页面并展开配对表单。
- **拖出成独立窗口**：把会话标签或页面标签拖出主窗口（松手在窗口外）就新开一个独立窗口，一窗一标签——会话窗口只有那一个终端（没有分屏和 文件 / 转发 / 详情 / 容器 / 系统 / 脚本 面板），页面窗口就是那个页面；主窗口同时移除这条标签。独立窗口顶部是标签名字和一个 ✕：关它，会话照常断开；页面窗口关掉时，如果这个页面没有开在别处，会像关页面标签一样跑页面自己的清理（取消在途的快照读取与正在跑的那次运行、清掉设置页已输入一半的主密码表单、销毁帮助页的视图），页面自己的状态（当前页签、筛选、选中的集群或脚本）还在，从菜单再开是一个新标签。拖出后还能从菜单再开一个标签（同一个页面同时开在两处），这时关掉其中一处不清任何状态，最后一处关掉才清理。拖出去的标签不能拖回主窗口合并；关主窗口时它们一起关；拖出去的会话也不在主窗口的 `Ctrl+Tab`、`Ctrl+Alt+数字`、`F5` 里。在窗口内松手只是没拖动。
- **分屏**：`Ctrl+Shift+\`（左右）/ `Ctrl+Shift+-`（上下）把内容区分成两格：当前标签留一格，另一格是新建标签页并立刻可输入（也可以点会话标签工具栏的「分屏」菜单或会话标签右键菜单）；`Ctrl+Alt+Shift+方向键` 或点击切格，`Ctrl+Shift+M` 放大 / 还原当前格，`Ctrl+Shift+X` 关掉当前分屏（只撤这一格，标签仍在标签条上、不断开会话）。分的是标签不是会话：一个标签同一时刻只在一格，全局标签条不变，活动格里的标签就是活动标签（`Esc` / `Ctrl+Tab` / `Ctrl+Shift+W` 照旧）；分屏时每格顶上有一条格栏（图标 + 标题 + `▾` 换这一格的标签 + `✕` 关这一格的标签），分隔条可拖、双击回一半；分屏里关掉或拖出一条标签，那一格消失、另一格回整页；分屏时不画 AI 侧栏。
- **本地终端**：首页和 `+` 菜单可以直接开本机 shell。Windows 探测 PowerShell 7、
  Windows PowerShell、cmd、Git Bash/MSYS 和已安装的 WSL 发行版；macOS/Linux 探测 `$SHELL`、
  zsh、bash、fish、nushell、elvish、xonsh 等。可用 `HUFU_LOCAL_SHELLS` 增加自定义项。
  本地会话不经过服务端，也不会暴露给 AI。本地 shell 标签同样拦截并在终端里画 `mdview` / `xup` / `xdn`（路径按该 shell 的视角解释；cmd / PowerShell 读不到当前目录，相对路径会被拒绝），也有命令补全。
- **ZMODEM（远端 `sz` / `rz`）**：远端 Linux 装上 lrzsz 后，在终端里敲 `sz 文件` 就是下载、敲 `rz` 就是上传——协议走终端自己的字节流，不需要额外端口。`sz` 时窗口先问保存目录（系统选择框），文件落到那里并在终端里写「正在接收 … 42%」「已保存到 …」；`rz` 时弹多选文件框，文件落在远端当前目录。传输期间协议字节不上屏、不弹模态窗、不开新窗口；`Ctrl+C` 取消（远端会收到 ZMODEM 的取消）；同一标签一次一份；只做 16 位 CRC 的最常见路径、不续传；对端发来的文件名会被清洗（去掉目录、`..` 与控制字符），不会写到所选目录之外；浏览器没有文件对话框，所以只在桌面窗口里可用。
- **命令补全**：远程会话和本地 shell 标签都可用。候选面板浮在终端里、贴着输入行（光标）显示并跟着光标走；输入行靠近窗口底部时，面板翻到输入行上方。面板有底色、边框，顶部一行提示（`Ctrl+1…8 或点击接受 · Tab 归 shell`），候选行前面有序号 1–8：按 `Ctrl+1`…`Ctrl+8` 接受第 n 个候选，或者直接点击候选行接受（点击后键盘回到终端）。面板不抢键盘焦点，终端始终持有焦点：`Tab`、`↑` / `↓`、`←` / `→`、`Esc`、回车和普通字符都原样交给 shell，`Tab` 仍是 shell 自己的补全。敲下第一个字符就出候选（前缀匹配；打了空格后补下一个参数 token；词首、子串、拼错一个字母的命中要 3 个字符以上）：候选来自**服务端的记录**（`completer_records_get`，按主机分开、按需读取：打开某台主机的会话或补全页看那台时只读那一台；每敲一条命令都经 `completer_record_add` 写回）、shell 自己的历史文件（`~/.bash_history` / `~/.zsh_history` / `$HISTFILE`，只作提示、权重更低、落盘前同样脱敏，从不写入服务端记录），以及**内置常用命令表**（`cd` / `ls` / `cat` / `grep` / `ssh` / `scp` / `tar` / `git` / `docker` / `kubectl` / `systemctl` / `journalctl` / `curl` / `sudo` / `python3` 等几十条，敲到第 2 个字符才生效，始终排在服务端记录与 shell 历史之后，不写盘、不进记录），所以还没有历史的新主机也能补全。补全只补**单个命令**：猜出来的命中（词首、子串、拼错一个字母）只认命令行第一词（命令名），接受时回退已输入的词、只把命令名写上输入行，不会把整条历史命令替换上去；已经打了空格就是参数上下文，不再给整条命令的候选，只有与已输入内容同前缀的记录会接着补完（前缀命中照旧追加剩余部分，已输入的字符不会被替换掉）。按过方向键或 `Tab` 之后再敲字会从屏幕读回草稿并继续出候选（接受时整行替换）。细节见帮助页（`internal/gui/helpdoc`）的「命令补全」一节。
- **容器**：会话工具栏的「容器」页：容器 / 概览 / 镜像 / Compose / K8s / 网络 / 存储卷 / 配置 八个子页；页头在发现两个以上可运行运行时时提供「运行时」切换（docker / podman / nerdctl；`kubectl` 不是容器运行时，不进这个切换）。概览只读：`docker info` / `podman info` + `system df`，以及 `kubectl cluster-info` / `get nodes` / `get pods -A`。镜像子页支持拉取、搜索、导入（主机文件，或本地文件先上传再 `load -i`）、构建、清理构建缓存 / 镜像，以及单个镜像的推送、更新（对同一引用重新 pull）、导出、打标签、删除。Compose 子页可新建项目：写 `<目录>/docker-compose.yml`（内容以 base64 写入，不经过 shell 解析）再 `up -d`，先显示目标路径与命令，也可以只保存不启动。容器子页可按容器创建（`run -d` 表单）、导入、升级、编辑（`update` 改重启策略 / CPU / 内存，`rename` 改名）、制作镜像（`commit`）、备份（`export`）。所有写操作都是「先显示精确命令 → 确认 → 审批 → 执行」；升级用只读 `inspect` 读回配置后 pull + stop + rm + run，无法精确还原的配置（健康检查、compose 管理的容器、按镜像 ID 创建、特权 / 自定义网络 / 资源限额 / 日志驱动等）会明确拒绝并列出原因。页头右侧「更新于」按当前子页自己的读取时刻更新，读取时说「读取中…」、确认的写入在飞时说「执行中…」；容器列表的「创建」列只显示日期（完整时间在 tooltip），容器列表只列条目、行尾是折叠标记（折叠 ▸ / 展开 ▾），点一行在它正下方展开操作面板（启动 / 停止 / 重启 / 删除 / 更多 + 日志；与定时任务 / 服务 / 防火墙规则同一套展开样式），再点收起，一次只展开一条；「更多」在展开区里再展开这个容器的操作卡片（编辑 / 升级 / 制作镜像 / 备份），不再占整页；K8s 表也只列条目、点行在下方展开操作面板（按资源类型给按钮：pods 是 日志 / describe / 删除，services 是 describe / 删除，daemonsets 多一个 滚动重启，deployments / statefulsets 还有 扩缩容；日志与 describe 点了才在行下显示输出）；Compose 项目表同样只列条目、点行展开操作面板（ps / 日志 / up -d / down / 重启，ps 与 日志 点了才在行下显示输出）；「新建编排」与「按目录操作」合并为一张卡；打开的「创建容器」/「导入容器」表单限高页面的 55% 并在卡片内滚动（窗口低于 780 高时表单占整页、列表让位）；确认条里的长命令最多换行三行；日志在展开区里点「日志」按钮才出现（限高、内部滚动），页面底部不再有日志卡片；错误显示在出错的地方——表单不合法写在表单里、操作卡片出错写在卡片里、日志读不到写在该行的日志块、Compose 项目被拒写在该项目的面板，镜像与 K8s 的行内动作 / 行下表单（导出路径、新标签、扩缩容副本数）以及搜索结果「拉取镜像」的拒绝写在那一行的展开区或它自己的表单里（被拒时输入保持打开），页头错误行只留给整页读取失败与已确认写入在主机上失败；资源卡片读取中只在卡片头说一次。细节见帮助页（`internal/gui/helpdoc`）的「容器与集群」一节。
- **系统**：会话工具栏的「系统」按钮（本地 shell 标签没有）在当前标签里读这台主机，三张子页：定时任务（上面是新增条目表单与紧跟在它下面的写入计划 / 结果，下面一张**统一的定时任务列表**：用户 crontab 条目（`crontab -l`）+ `systemctl list-timers` 的 timers，列 来源 / 计划或下次触发 / 命令或 unit / 状态，行尾 ▸/▾，整行点开在行下展开、一次一条 —— crontab 行展开是说明 + 危险色「删除」（整份 crontab 的 base64 写回，先显示将写入的内容与精确命令；刚读失败时状态写「只读」、不给按钮），timer 行展开是 NEXT/LEFT/LAST/PASSED/UNIT/ACTIVATES + 启动 / 停止 / 启用 / 禁用 / 「立即触发 <service>」；折叠这一行、换开另一行、刷新或重读会丢掉已点下的 systemctl 动作（切到别的子页只是不画它的确认条））、防火墙（只读探测 firewalld / ufw / nftables / iptables；firewalld 与 ufw 的规则是一条一行的表（动作 / 端口或目标 / 来源 / 备注 + ▸/▾），点一行在行下展开规则原文与危险色的「删除这条规则」—— 先在面板里给出命令（firewalld `--remove-port/service/interface/rich-rule` + `--reload`，ufw `ufw delete …`）→「准备执行」→ 页底确认条 → 审批；ufw 的转发（FWD）规则和对不上可安全重建字段的规则只展示原文并写明原因；另有打开 / 关闭端口表单；nftables / iptables 只读）、服务（`systemctl list-units` 列表与筛选、`systemctl show` 详情、`journalctl` 最近 200 行；列表只列条目、行尾是折叠标记（折叠 ▸ / 展开 ▾），点一行在它正下方展开操作面板（启动 / 停止 / 重启 / 重载 / 启用 / 禁用 与「查看详情」「日志」按钮，外加「同时立即生效（--now）」开关，只对启用 / 禁用生效），再点收起，一次只展开一条；「查看详情」「日志」点一下才显示十一项属性与日志；关键系统服务没有任何写操作 —— 名单 ssh/sshd、network/networking/NetworkManager/systemd-networkd/systemd-resolved、systemd-logind/journald/udevd/timesyncd、dbus/dbus-broker、firewalld/ufw/nftables/iptables、auditd，展开后的操作面板不画这些写按钮、也不画「--now」勾选框，只写「关键系统服务不在此处操作，请在终端自行处理」（「查看详情」「日志」两个只读按钮还在），连拼命令的函数也拒绝）。写操作同样是「先显示精确命令 → 确认 → 审批 → 执行」。页头有一行统一摘要（定时任务 `crontab N 条 · timers M 个`、防火墙 `当前生效的：…`、服务 `共 N 个服务 · 失败 M 个`），内容整页单层滚动，三个子页的确认条统一固定在页下方（切换子页不串页），危险动作（写整份 crontab 与删一条、删除防火墙规则、改防火墙端口规则、停止 / 禁用 timer、停止 / 禁用服务）用红色分级，确认中按钮禁用并显示「执行中…」，成功后给「写入结果」/「执行结果」/「已执行：命令」反馈；读取时页头写「读取中…」；长主机名与长 unit 名省略并在 tooltip 显示全文。细节见帮助页（`internal/gui/helpdoc`）的「运维脚本」一节。
- **资产页面（原来的「服务器管理」）**：分组显示（列表最上面是配置里 `clusters` 的集群段，见下条）；**窗口宽 ≥ 960 时是两栏**：左栏列表（集群段 + 分组 + 主机行，点一行选中），右栏（固定 440 DIP、自己滚动）是选中主机的详情（别名 + 徽标、地址 / 用户 / 认证 / 分组 / 标签 / 备注 / 收藏 / 转发 / 最近连接；没有分组的写「未分组」，其余空值写 —）与操作（连接 / 编辑 / 移到分组 / 删除，删除在按钮下出页内确认条），没选中时右栏写「左边选一台服务器，这里显示它的详情和操作」；关掉「资产」页面标签（或它拖出的窗口）也清掉选中的主机与已点下的删除；**窄窗（< 960）是列表只列条目、行下展开**（与容器 / 服务 / 定时任务同一套样式，一次只展开一行）：每台主机两行（别名 + ★ + 认证方式 +「已连接」／`user@addr` + 标签 + 备注 +「上次连接 X」）加行尾折叠标记，点一行在它正下方展开动作面板（「连接」是实心主按钮，再是编辑、移到分组、删除——点「删除」不弹对话框，在这一行的展开区出页内确认条「将执行：删除连接 <别名>」+ 后果 + 危险色「确认删除」/「取消」）；分组标题行上是全选复选框与折叠标记 ▸/▾，点标题行其余部分在下面展开 添加服务器 / 重命名分组 / 解散分组（危险色；点在组头展开区出页内确认条）；空分组那一行点开是「添加服务器」；筛选与选择各占一行（搜索框占余宽，回车在只剩一台时直接连接；`Esc` 先清筛选，再按一次回到会话区（不关标签）；0 选中时批量执行 / 批量传输不可点）；
  错误横幅可「关闭提示」，空态带下一步引导，折叠的分组写明「已折叠」；分组可以重命名、解散，空分组会保留。分组顺序存在 `defaults.groups`。
- **集群与集群监控**：集群不是单独的页面，也没有自己的菜单按钮：配置里 `clusters` 定义的每个集群都是「资产」页面标签（菜单行第一组的「资产」按钮，或 `Ctrl+Shift+S`）列表最上面的**集群段**（在分组段之前）。每个集群一个段头（整行可点）：折叠标记 ▸ / ▾ + 集群名 + 成员数 + 健康摘要徽标（未读取 / 读取中… / 正常 n · 警告 n · 告警 n · 错误 n）+ 角色 + 备注；默认全部折叠、一次只展开一个。展开后依次是监控矩阵、这个集群的成员主机（与分组里同一套行：连接 / 编辑 / 移到分组 / 删除 / 勾选；同一主机在分组与集群里各有一行）与有成员时的「运行」区。集群来自 vault 的 `clusters`（显式成员 + `tags` / `group` / `keyword` 选择器，见下文配置一节）；筛选生效时，没有匹配成员的集群段会藏起来（当前展开的那个除外）。监控矩阵：主机 / 状态（正常 / 警告 / 告警 / 错误）/ CPU% / 内存% / 磁盘% / load1 / 告警数——每台成员并发读一次健康快照（同时最多 5 台、整次 20 秒超时；读不到的那行状态是「错误」并带原因，不拖住别的行）。点一行在它正下方展开这台主机的详情（状态、最严重级别、告警数与告警清单、读取时间），再点收起，一次只展开一条。矩阵标题行有「刷新」「导出 JSON」「导出 CSV」（写成 `cluster-<集群>-<时间>.json|csv` 的 `{cluster, rows}` / 每台一行的 CSV）与「上次刷新 HH:MM:SS」；折叠或换开另一个集群会取消还在读的请求，也取消正在跑的那次运行并清掉结果；关掉「资产」页面标签（最后一处展示）同样取消。展开一个有成员的集群后，监控矩阵下面还有「运行 · <集群>」区：任务二选一——**命令行**（单行输入）或**脚本库脚本**（从脚本库里选，显示标题与 id，空库时写「脚本库里还没有可用的脚本」），脚本库模式下多一个 `dry-run（只跑只读守卫）` 复选，**默认勾上**；「并发上限」1..32（默认 5）、失败策略「继续 | 立刻停」（默认继续）与「运行」按钮（任务为空、集群没成员或正在跑时禁用）。跑的时候写「运行中 n/m…」（n 是已派发的主机数，不是实时输出流）并给「取消」：取消只停掉本次任务的等待，已经发出的请求由每台 20 秒的 `Request.Timeout` 在 daemon 侧到点中止，未开始和还在飞的台记「已取消」（不算失败），已完成的台留在矩阵里；折叠这个集群、换开另一个，或关掉「资产」页面标签也会取消。跑完是结果矩阵：主机 / 状态（成功 / 失败 / 跳过 / 已取消，绿 / 红 / 灰）/ 退出码 / 摘要，点一行在行下展开 stdout、stderr、错误与耗时（一次一条）；上面一行是汇总「N 台：x 成功，y 失败」（有跳过或已取消时再写「，z 跳过」）与「重试失败的」（只重跑真正失败的台，跳过与已取消的不在内，重试结果按原位置并回同一张表）、「导出结果 JSON」（`BatchReport` 本体）与「导出结果 CSV」（八列 host,status,exit_code,error_code,error,duration_ms,stdout,stderr），文件名是 `cluster-run-<集群>-<时间>.json|csv`。运行和 CLI 走同一套 `OpExec`、审批与审计（来源记 `gui`），所以 runbook 的真跑步骤同样弹人工审批。集群段随「服务器」页面一起显示（页面标签或它拖出的独立窗口），没有自己的页面标签。命令行入口：`hufu-ssh cluster ls|show|monitor|run`。
- **文件**：SFTP 双栏，上传下载、目录创建、重命名、删除、权限/大小显示；传输有队列。删除（工具栏 / 右键 / Delete 键）不弹对话框，在那一栏工具栏下面出页内确认条（将执行 + 后果 + 危险色「确认删除」/「取消」），换选或换目录就收回。
- **转发**：本地/远程/动态隧道，连接时自动建立，面板里显示状态和错误；已打开的隧道一条一行，点一行在行下展开面板：「停止」（能停的隧道）或「这条转发来自这台主机的配置，不在这里停止」。
- **详情**：采样负载、内存、磁盘、进程、登录用户，80%/90% 变色告警。
- **脚本库页面（只维护脚本）**：标题栏菜单行的「脚本库」按钮（`Ctrl+Shift+6`）在主窗口标签栏里打开「脚本库」页面标签（单例，不在会话工具栏里；`Esc` 回到会话区、不关标签，拖出主窗口就是一个独立窗口）；它是普通按钮（没有状态点，也没有右键菜单），「资产」页行内与会话标签右键都不再有「运维…」/「对这台主机运维…」入口。
  页面里**没有主机下拉、不连主机、不采集，也没有任何执行按钮**（顶栏写着「只维护脚本：执行在会话的「脚本」页」）；顶栏下面依次是分类 chips（全部 + 体检 / 巡检 / 合规 / 升级 / 漏洞 / 加固 / 账号 / 自定义）和搜索框（标题 / id / 说明 / 标签），再往下是**左列表右编辑器**：行宽 ≥ 720（约等于窗口宽 ≥ 760）时左栏是固定 300 宽的脚本列表（一条一行，自己滚动）、右栏是选中脚本的完整定义与编辑器（自己滚动），点一行就选中它、定义立即在右栏出现（不再有「查看完整定义 / 收起」按钮），操作按钮（导出 JSON / 复制为自定义 / 编辑 / 删除）排在定义之前；行宽不足 720 时退化成单栏，选中的定义紧跟在它那一行正下方（在详情里点开的编辑器也在它前面；没有选中时，从顶栏打开的导入 JSON / 新建编辑器放在列表上面）。列表来自这台机器现有的策略包、配置档与 Runbook（一个对象一行，不再写死列表；策略包优先于同名配置档，`*-post` 包是流程的收尾复检、不单独成行，仍在「直接做」的检查包里可选），每行显示标题、一句说明、分类 / 来源（内置 / 自定义 / 工作区）、AI 状态 pill、检查数 / 策略包数 / 步数；选中的定义给出分类、来源（内置·只读 / 自定义 / 工作区·只读）、AI 状态、标签、适用系统与依赖，然后是定义本身 —— 策略包列每条检查（id、标题、级别、`path 比较符 值`，`all` / `any` 缩进子项）+ 原始 JSON，配置档列成员包 + 原始 JSON，Runbook 复用会话面板的完整定义视图（每步 args、试运行 / 真实运行脚本、备份与回滚、检查项、facts 段、on_failure、原始 JSON）。页面里可「新建自定义流程 / 新建自定义策略包 / 导入 JSON」，可「复制为自定义」，编辑 / 删除只对用户目录里的自定义对象出现（存 `~/.hufu-ssh/policies/<id>.json`、`~/.hufu-ssh/runbooks/<id>.json`，内置与项目级只读，删除前再点一次「确认删除」）；JSON 编辑器先校验再原子写盘、报错是中文；详情里「导出 JSON」写到 `~/.hufu-ssh/exports/script-<id>-<时间戳>.json`。
- **命令策略页面（在标题栏，不在设置里）**：标题栏菜单行工具组的「命令策略」按钮（盾形图标）在主窗口标签栏里打开「命令策略」页面标签（单例）。页里四段：**内置策略**（按组列出全部内置项，勾选即生效，默认集只开 4 条 `block`；「恢复默认」把勾选写回默认集，即 `enabled` 写回 `null`）、**自定义规则**（阻止 / 审阅两份列表，逐条 `✕` 删除）、**添加规则**（命令 / 参数 / 路径三个输入 + 阻止还是审阅，三个全空会在页面上直接拦下）、**匹配语义**说明。改动直接写 vault 的 `defaults.policy`（写失败的原因显示在页面顶部），保存后 vault 重新加密；也可以用 `hufu-ssh config edit` 改。
- **会话「脚本」面板（执行 + 结果）**：会话工具栏的「脚本」按钮（与 文件 / 转发 / 详情 / 容器 / 系统 并列；本地 shell 不显示这些模式按钮）在当前标签的主机上执行脚本并同屏给出结果。顶部是主机名 +「脚本：<名字>」选择器（全部脚本：内置 + 自定义，按分类分组、可筛选与搜索，每项写着名字、分类 / 来源 / AI 状态 pill、条数或步数、这台主机的上次运行；**脚本的名字就是它自己的标题**）+「直接做」（不选预置脚本，直接挑任意检查包 / 配置档或一个 `ssh_safe_*` 安全动作）。
  评估类（检查包 / 配置档）：「运行脚本」= 只读采集事实 + 评估（默认包 `ssh-baseline`）；「用上次采集离线复算」不连主机，并标「基于缓存事实」。结果同屏是结论横幅（正常 / 需注意 / 有风险 + 通过 / 失败 / 警告 / 跳过计数 + 体检时间）、计数卡（筛选 全部 / 只看失败 / 只看警告 / 只看跳过，默认折叠通过的）、计数下的「上次 vs 本次」卡（新失败 N / 已修复 N，首次写「第一次体检」、换目标不对比）、按失败→警告→跳过→通过排序的检查列表（结果色块 + 中文标题 + 检查项 id + 人话证据，每行「查看详情」展开原条件串，只有失败 / 警告且能映射到动作或流程的行才有「一键整改」——点它就在检查项行正下方展开对应安全动作的表单 / 计划或 Runbook 预览，一次只展开一条）。
  流程类（Runbook）：阶段条 预览 → 试运行 → 确认 → 真实运行 → 报告；预览列步骤并可「查看完整定义」，试运行只跑只读 guard，真实运行要经固定在面板底部的确认条（「确认真实运行：…」→「确认执行」）。
  直接做-安全动作：阶段条 计划 → 只读预检 → 确认 → 执行 → 复检；中文字段表单 → 计划（Plan，三句中文）→ 只读预检（guard）→ 底部确认条 →「执行结果」（前 12 行，可展开全部）→「体检一次」用同一个检查包复检并标出变化；改表单会作废旧计划。
  结果区同屏：「导出报告…」（`~/.hufu-ssh/exports/ops-report-<host>-<时间>.md`）、「导出快照」（`~/.hufu-ssh/exports/ops-facts-<host>-<时间>.json`）、「查看事实 / 收起事实」与「只读采集事实」（事实的五张分组卡就在这排按钮正下方展开，监听端口标「由 x 在听」；导出的完整路径也写在这里）；「体检趋势」迷你条（红/黄/绿/灰，点一下展开历史列表，旁边「上次体检：失败 N · 警告 N · X 前」与「导出历史报告…」，历史报告写到 `~/.hufu-ssh/exports/ops-history-<host>-<时间戳>.md`）。
  每台主机的上次结论与时间、最近 6 条做过的动作、最近 20 次体检的历史（`ops-status.json` v3；只对真正跑了的体检追加，「用上次采集离线复算」不追加；旧 v1/v2 文件自动迁移）与每个脚本上次运行的结论与时间跨重启记住（`~/.hufu-ssh/ops-status.json`，文件版本 3）；「已修复」只算上次 FAIL 而本次 PASS，换了策略包 / 配置档不做对比。策略包 / 配置档 / Runbook 的 JSON 都可以写五个可选字段 `category`、`tags`、`applies_to`、`description` 与 `ai`（`allow` / `ask` / `deny`；不写也能用，`category` 只能取那八个枚举值）。内置巡检包有 `ssh-baseline`、`dengbao-l3`、`ssh-hardening-post`、`ssh-upgrade-post`、`net-firewall`（端口与防火墙放行两条检查：`net.ssh-port-allowed`、`net.listening-unfirewalled`，判定不了就是 SKIP）与 `cve-baseline`（漏洞基线：拿事实新增的「已安装包与版本」对照内置起步漏洞清单与 `~/.hufu-ssh/cve/*.json`（同 id 覆盖）；只有能明确判定「已装 < 修复版本」才命中，不可比 / 采不到 / 旧缓存一律 SKIP，清单是手工整理的起步清单、未联网核对，以发行版公告为准）。细节见帮助页（`internal/gui/helpdoc`）的「运维脚本」一节。
- **主机密钥**：默认 TOFU，不依赖 `~/.ssh/known_hosts`（文件不存在也不影响连接）。
  窗口里首次连接显示 SHA256 指纹，确认后钉进该连接的 `host_key`；没有窗口时
  （AI、MCP、脚本）首次连接直接信任并记入审计，下次即按钉住的指纹校验。
  密钥变化永远报错：弹窗并排显示新旧指纹，必须勾选“已通过可信渠道核对”才能更新并重连。

### AI Copilot 面板

AI Copilot 有两种形态、同一份对话：**主窗口的页面标签**（菜单行的「AI Copilot」按钮或 `Ctrl+Shift+A` 打开，单例，可拖出成独立窗口）与会话区右侧的**侧栏**。页面顶栏的开关在两形态间切：「停靠为侧栏」把面板停到会话区右侧并回到会话区（页面标签保留），「取消侧栏」撑掉侧栏、留在页面上；侧栏头有「作为标签页打开」与 ✕「折叠面板」（只折侧栏）；不再有单独的「弹出成窗口」按钮——要独立窗口就把页面标签拖出去。侧栏形态下主区与面板的分隔条可拖动，双击回到默认比例。未启用或没有 API Key 时菜单行不显示 AI 按钮，已打开的页面给「AI 未启用：…」与「打开 AI 设置」。

- **对话**：一轮一次整轮返回（服务端 `copilot_send`，不再逐字流式）；思考内容折叠为一行，展开可看；对话跨轮保留（存在服务端的 `ai_session_*`）。
- **模型**：输入框上方可切换已在配置里启用的模型。
- **命令**：单独一页列出模型实际执行过（或请求本地工具执行）的命令，与对话分开。
- **上下文**：带上主机信息、终端当前状态（忙否、尺寸、屏幕最后一行）与健康摘要，让模型看得懂你在做什么。
  不再把屏幕最近 N 行整段塞进上下文（`include_recent_output` / `recent_lines` 已删），也没有「读屏幕 N 行」的工具：AI 要看命令输出，用 `terminal_exec` 拿那一条命令自己的输出。
  系统提示全程不变，每轮上下文作为末尾一条临时 user 消息附在请求尾部（不进对话记录、压缩快照与保存的会话，轮结束即清空），让服务商的前缀缓存能命中。
- **写终端**：AI 用两个工具碰终端——`terminal_fill` 只把一条命令填进当前终端标签的输入行，不按回车（默认行为，卡片上标「已填入」）；`terminal_exec` 填 + 回车并等这条命令跑完，把它自己的输出回传（返回 `{executed, finished, timed_out, still_running, exit_code, output, truncated, note}`；`exit_code` 拿不到就恒为 `null`，`timeout_s` 默认 15 秒、允许 1–60，超时不杀命令、报 `still_running`；同一终端同时只允许一个 `terminal_exec`）。没有 `terminal_read` 之类的读屏工具。
  `ai.policy.terminal` 默认 `fill`（只允许 `terminal_fill`）；`execute` 才允许 `terminal_exec`，且每次发送前弹窗确认；`off` 关闭。
- **终端里问 AI**：在远程终端敲 `ai <自然语言>` 回车，回答画在提示符上方（整轮返回后一次落地）；
  对话与面板共用同一段上下文（多轮 = 再敲一次 `ai`；Ctrl+C 中断）。
- **Copilot 跑在服务端**：模型调用、工具调用与 transcript 都在服务端（`copilot_send` 整轮返回）；MCP 工具审批走服务端审批门；设置页拉模型列表用 `ai_models`（用服务端的密钥）。
- **运维与只读系统工具**：面板与 `ai` 还能调用 `facts_get`、`check_run`、`runbook_list` / `runbook_show` / `runbook_run`（`dry_run` 默认 true，真跑要 `confirm=true` 且 `dry_run=false`，仍逐步人工审批），以及只读工具 `ssh_crontab`、`ssh_timers`、`ssh_firewall`、`ssh_services`、`ssh_service_show`、`ssh_service_journal`、`ssh_container_image_search`、`ssh_container_networks` / `ssh_container_volumes` / `ssh_container_configs`、`ssh_container_info`、`ssh_k8s_cluster`；都走同一套策略、审批与审计。
- **AI 写工具（65 个同名工具：59 个写、plan-first + 6 个只读）**：服务 6 动词（`ssh_service_start` / `stop` / `restart` / `reload` / `enable` / `disable`，`enable` / `disable` 可带 `now=true`）、timers 5（`ssh_timer_start` / `stop` / `enable` / `disable` / `trigger`）、crontab 整份写回（`ssh_crontab_write`，base64 经 `crontab -`）、firewalld / ufw 端口写（`ssh_firewall_write`，nftables / iptables 拒绝）、镜像 8（`ssh_image_pull` / `build` / `push` / `tag` / `save` / `rm` / `prune` / `builder_prune`）、容器 6（`ssh_container_create` / `import` / `upgrade` / `edit` / `commit` / `export`）、资源 7（`ssh_container_network_create` / `network_rm`、`ssh_container_volume_create` / `volume_rm` / `volume_prune`、`ssh_container_config_create` / `config_rm`）、compose 创建（`ssh_compose_create`）。全部默认 dry-run（只返回精确命令与计划，有的先做只读守卫），`confirm=true` 且 `dry_run=false` 才真跑，且仍要审批（`RequireApproval`）并写审计；命令由界面确认条同一批构建器生成，参数先校验；关键系统服务（sshd、网络栈、logind / journald、dbus、防火墙、auditd）一律拒绝，任何声明与全局设置都放不开。除此之外还有 B 轮补上的 —— 脚本库 5（`script_list` 只读 + `script_save` / `script_delete` / `script_import` / `script_export`，写本机 `~/.hufu-ssh`，不经 daemon、无审批与审计）、集群 6（`cluster_list` / `cluster_monitor` / `cluster_diff` 只读、`cluster_run`、`cluster_save` / `cluster_delete`）、主机与分组 5（`host_save` / `host_delete` / `group_save` / `group_delete` / `host_move_group`）、转发配置 2（`forward_save` / `forward_delete`，只改 `forwards` 配置、不会打开隧道）、监控历史 1（`monitor_purge`，走 `OpMonitorPurge` 带审批）、文件 2（`file_mkdir` / `file_rename`）、批量上传 1（`batch_upload`，每台一次 `OpUpload`）；其中 `host_*` / `group_*` / `forward_*` / `cluster_save` / `cluster_delete` 走 `OpConfigEdit`（daemon 审批 + 审计），其余远端命令类真跑带 `RequireApproval`。再往后还有 P3 尾巴的 8 个 —— 命令补全 4（`completer_abbr_add` / `completer_abbr_delete` / `completer_prefs`（`paused` / `sanitize` / `retention_days` 1..3650，只改给出的项）/ `completer_clear_host`（不可逆，dry-run 数清将清掉几条、多少字节、哪个文件），在 AI / MCP 这一面写本机 `~/.hufu-ssh/complete/`，桌面窗口走 mux 时由服务端代跑，窗口的补全页读写服务端那份）、设置白名单 2（`settings_get` 只读；`settings_set` 只改 `theme` = `system|light|dark|paper|mint|navy|charcoal|forest|night`、`terminal_theme` = `window|catppuccin|tokyonight|onedark|solarized`、`language` = `system|zh|en` 三个键，其它 gui.json 键原样保留；窗口里改主题 / 语言也走它，关不关窗都不再互相覆盖）、AI 会话 2（`ai_session_list` 只读、按 `updated` 从新到旧；`ai_session_delete` 单删 / 批删 `~/.hufu-ssh/ai-sessions/` 的会话文件与索引）——这 6 个写同样不经 daemon、没有审批弹窗与审计。这 65 个同名工具同时也是 `hufu_op` 目录里的同名 op（同一份 `internal/opstools` 实现，两边命令、闸门与返回形状一致）。
- **`ai: allow | ask | deny` 声明**：可写在策略包 / 配置档 / Runbook 的 JSON 顶层 `ai`，也可写在 Runbook 每一步的 `steps[].ai`（步覆盖 Runbook；合并取最严：任一步 `deny` ⇒ `deny`，否则任一步 `ask` ⇒ `ask`，否则用脚本的声明，再否则全局）。`allow` = AI 可发起真跑（仍走审批与审计）；`ask`（默认）= AI 只能 dry-run / 出计划，真跑被拒、由人在界面执行；`deny` = 连 dry-run 也拒。写死的 deny：关键系统服务写、vault / 密钥材料、审计与策略文件。
- **全局「AI 参与程度」**：设置 → AI 页「执行策略」段的选择器：`ask 只规划`（默认）/ `allow 可执行` / `deny 仅人处理`，存在加密配置的 `ai.policy.participation`；只在脚本 / 步骤未声明 `ai` 时作为缺省口径。
- **脚本 AI 标记**：脚本卡片与详情多一个 pill：`AI 可执行`（allow）/ `需人确认`（ask）/ `仅人处理`（deny），取该脚本的 `ai` 声明（Runbook 会合并每步）与全局的合成结果，即 `runbook_run` 真正会执行的口径。
- **MCP 与参与程度**：`hufu-ssh mcp` 不读加密配置、默认 `ask`；用 `HUFU_AI_PARTICIPATION=allow|ask|deny` 显式指定（非法值忽略并打日志、仍按 `ask`）；窗口「复制 MCP 配置」已带上当前生效值的 `env`（vault 锁着时写 `ask`）。
- **记忆**：可选的长期记忆文件，默认在应用数据目录下。

面板需要先在设置里启用并配置 API 端点与密钥（见下文 `ai` 配置）。AI 的所有动作仍要经过
策略、审批与审计，与 MCP 走同一套约束。

### 设置

标签条右侧的 `⚙`（或 `Ctrl+Shift+E`）在主窗口标签栏里打开「设置」页面标签，左侧导航、右侧内容（`Esc` 回到会话区，不关标签）：

| 页面 | 内容 |
|---|---|
| 语言 | 中文 / English / 跟随系统；立即应用到窗口、菜单和对话框 |
| 外观 | 跟随系统 / 白 / 黑 + 6 个主题（暖纸/薄荷/墨蓝/暖炭纯色，树影/灯火带背景图）；标题栏主题按钮一键选全部 9 个。带背景图的主题在主窗口、各页面（资产 / 命令补全 / 设置 / 审计 / 脚本库 / 帮助，以及会话里的「脚本」面板）和拖出的独立窗口里铺背景图，只有弹窗保持纯色；帮助页（原生纯文本视图）的配色跟随所选主题（切主题即重绘） |
| 终端 | 终端配色（默认跟随主题）、16 色预览、字体说明 |
| 安全 | 验证当前密码并重新加密 vault（不需要锁定或重启） |
| AI Copilot | 端点 / 密钥 / 模型 / 审批口径 / 终端策略（`fill` / `execute` / `off`）/ 全局「AI 参与程度」（`ask 只规划` / `allow 可执行` / `deny 仅人处理`）/ 上下文 / 记忆 |
| 关于 | 版本、检查更新、自动更新开关、开源项目列表 |

`关于` 页从 GitHub Releases 检查更新（默认启动时每天一次，可关闭），也可以手动检查。
发现新版本后可以下载并安装；更新包会校验发布页的 `SHA256SUMS.txt` 和包内校验和，
替换当前可执行文件，重启后生效。自动下载安装默认关闭。
设置页右边的内容由顶部的「本客户端 | 本服务端」分段开关分成两半：**本客户端**只在这台机器上生效（`gui.json`：语言、外观、终端、快捷键、更新等）；**本服务端**随服务端走、同服务端的其他客户端也看到。已连接服务端且本设备有 `admin` 权能时，「本服务端」是可编辑的六张卡片 —— AI（`ai.*`）、MCP（`mcp.*`）、通知（`notify.*`）、监控（`defaults.health.monitor`）、健康采样（`defaults.health`）与少量 `defaults` 键（命令超时、最大输出、审批模式）；每张卡片自己的保存按钮把改动经服务端已有的配置编辑 op（`ai_save` / `mcp_save` / `notify_save` / `monitor_save` / `defaults_save`，审批 + 审计 + `if_rev`）写回 vault，保存结果就写在那张卡片里（「已保存 …」/「保存失败：…」/「没有改动」）。未连接服务端、或本设备没有 `admin` 时，「本服务端」保持只读并写明原因（「服务端未连接：服务端设置只读…」/「本设备未授予 admin 权能：服务端设置只读」）。密钥字段（AI 的 API Key、通知的 Webhook URL）留空即不改动：`config_get` 返回的是脱敏快照，保存只带改过的键，不会把脱敏后的空串写回去把密钥抹掉；`mcp_save` 是整块写回，脱敏的 header / env 值由服务端按同名服务器保留原值。

服务器/客户端模式下，窗口多了三个页面标签：**服务端**（这台窗口能连的服务端：本机内嵌与配对过的远端；配对、切换当前服务端、解除配对都在这里，见上文「服务端页面」；它替掉了原来的**总览**）、**审批收件箱**（服务端上挂起的审批，按 id 排序，点一行展开原命令与 批准 / 拒绝 / 只做预检，可就地作答）、**监控**（这台服务端的主机，跨主机采样要服务端的常驻采集、尚未接入，数值列留空）。权能不足时页面不会消失，而是说明原因：缺 `read` 时所有读服务端的页面都不可用；缺 `approve` 时审批收件箱只能看不能答；缺 `audit` 时审计页与 AI 对话记录读不了；缺 `exec` 时脚本库与命令策略页不给改动按钮。服务端页不受 `read` 权能影响：它读写的是本机的 `servers.json`，缺任何权能都照常能打开。

## 服务器 / 客户端

同一个二进制有两种形态，用子命令区分：

- **客户端形态**：`hufu-ssh`（无参数）或 `hufu-ssh gui` 打开桌面窗口；`hufu-ssh mcp` 与 `exec` / `hosts` / `cluster` 等 CLI 子命令也是客户端，靠 `--endpoint` / `HUFU_ENDPOINT` 找服务端。
- **服务端形态**：`hufu-ssh serve`，前台常驻、持有 vault 与凭据（也就是以前的本地 agent）。同一台机器零配置用的「客户端自带服务端」是 `hufu-ssh server embedded`——CLI / MCP 在本地端点没人应答时按需拉起它，诊断写 `~/.hufu-ssh/agent.log`，不接受 `--listen`。
- **旧名字保留**：`hufu-ssh daemon` 等价 `serve`，`hufu-ssh agent --auto` 等价 `server embedded`（旧客户端仍按这个名字拉起它）；`HUFU_NO_AUTOSTART` 语义不变——设了它只探测、不自动拉起。

**一套协议，三种连接。** 桌面窗口、CLI、MCP 与浏览器都是服务端的客户端：发同一套 wire 帧（hello + NDJSON mux）与同一张 op 表（`internal/opcap` 的 op → 权能表，未知 op 一律拒绝）。窗口不再是进程内 agent 宿主（`agent.Open` / `ag.Serve` / `a.ag` / `OpLock` 在窗口里都不再有；headless 的 `hufu-ssh agent --auto` 路径仍用 `agent.Open` / `ag.Serve`）：连接层在 `internal/gui/serverclient.go` 与 `localconn.go`，三种到达服务端的方式是：

- **本地 IPC**（unix socket / named pipe）：窗口用 `ipc.DialMuxAs` 连本机服务端，hello 带 `client.name=hufu-gui`，服务端把这条连接的请求记成 `source=gui`；本地端点没人应答（`ErrNoDaemon`）时经 `internal/onagent.Ensure` 按需拉起同一个二进制的内嵌服务端——窗口拉起的是 **`server embedded --no-unlock`**（锁定启动、不弹自己的密码窗），随后由窗口在本地 IPC 上发 `unlock`（首次带 `create:true` 建 vault）；会自己弹密码窗的 `hufu-ssh agent --auto` 只留给 CLI / 旧客户端按需拉起。
- **远程 TLS**：配对过的窗口与服务端走同一套 mux 帧（`tls://host:port`），断了会自己重连。
- **浏览器 WebSocket**：`serve --web` 在同一进程里起静态页面与 `/mux`（见下）。

在本地 IPC 上 hello 可以声明客户端名字，服务端只接受 `gui` 与 `cli` 两种归属（`hufu-gui` / `hufu-gui/<版本>` → `source=gui`，其余 → `cli`）；TLS 与浏览器连接的来源由台账设备的 kind 决定，请求里的 `source` 字段一概不看。

**桌面窗口不持凭据。** 服务端（`serve` / `server embedded`）持有 vault 密钥与所有凭据；窗口只在解锁时把主密码发给服务端一次，不保留、不写日志、不进审计。本地 IPC 连接随时可以 `unlock`（socket 的文件权限 / 命名管道的 SDDL 就是认证，不受 `allow_remote_unlock` 约束），也可以带 `create:true` 建第一个 vault；远程 TLS 设备的 `unlock` 仍只受 `server.json` 的 `allow_remote_unlock` 管（默认关，且要 human + admin）；浏览器连接没有本地例外，同样受 `allow_remote_unlock` 管，也不接受 `create`。

**锁定语义。** 标题栏的锁按钮与空闲锁都发 `vault_lock`（admin，human-only）：只丢掉服务端内存里的密钥，进程与监听都不退，解锁走 `unlock`（本地 IPC）或重启服务端；`lock` 这个 op 已从协议里废除（收到回 `unsupported`，本地那条老的一次性路径仍认它，见「版本兼容」）。`vault_passwd` 是重设主密码的 op（admin，human-only；新旧口令都不落日志 / 审计）。

**浏览器入口（`serve --web`）。** `hufu-ssh serve --web [--web-addr 127.0.0.1:7444]` 在同一 daemon 里起 HTTP：`/` 回内嵌的静态页面（`internal/webui`，`make wasm` 产出），`/mux` 是 WebSocket（`internal/webgate`，自己做 RFC 6455），转发的是同一条 mux 字节流。浏览器拿 bearer token 连 `/mux`：`Authorization: Bearer …` 或查询参数 `?access_token=…`（`?token=` 是同一个东西的短名，也认；浏览器 WebSocket 不能设头，所以页面地址上的 `?access_token=` 是实际走的那条）。令牌由 `hufu-ssh server web-token --device NAME --kind desktop|cli|agent|ai|mcp --caps a,b [--data-dir DIR] [--json]` 签发：它把设备写进台账（同名设备再签发就是轮换，旧令牌失效），只把令牌的 SHA-256 存进 `<data-dir>/web-tokens.json`（0600；POSIX 上权限不对就整份不采信，fail closed），令牌只在签发时打印一次，日志与审计从不记它。每次 WebSocket 升级都按哈希 + 台账重新解析设备，所以 `server device revoke` 在下一次升级就生效。浏览器连接的 identity 永远来自台账（kind / caps），**不会是本地 socket 的 kind=local**——这条规则写在 `internal/daemon/webmux.go` 里，同一个开关也让它不能 `unlock`（除非 `allow_remote_unlock`）、不能 `create`。静态页面不需要令牌。`--web-addr` 不是回环地址要再加 `--allow-remote`（启动日志会提示 token 在 `ws://` 上是明文，请在前面套 TLS）；只给 `--web-addr` 不给 `--web` 会被拒绝（避免拼错时什么都没起）。

浏览器端目前的真实状态：**浏览器里的终端已经实现**——`internal/vtscreen`（浏览器侧的 VT 解析器，纯 Go，带对 ghostty 的差分测试 `//go:build !js`）解析 `session.out` 字节，`internal/gui` 的 `termWidget` 接缝在浏览器侧（`termweb_js.go`）用 mygo 的 `ui` 画格（`termwidget_desktop.go` 仍包 mygo 的终端，桌面渲染路径一字未改；跨平台的键编码与样式映射在 `termkeys.go` / `termview.go`）。v1 只有「渲染 + 键盘 + resize」：无选区 / 复制、无鼠标上报、无超链接、无粘贴（`bracketedPaste` 帮手已备，`InputCommand "paste"` 还没接）、无光标闪烁，回滚上限 2000 行。**浏览器端到端仍未在真浏览器里验证过**（解锁、打字含大写 / 数字 / CJK / Ctrl+C / 方向键、vim `:q`、resize 都还要实机过一遍）。桌面能力（文件对话框、本地 shell、本地文件写、自更新）在浏览器里由 `internal/gui/clientenv_js.go` 明确报错而不是假装成功；桌面实现 `internal/gui/clientenv_desktop.go` 行为不变。

**Windows 上跑 CLI 与 `serve --web`。** `make build` / `make desktop` / `make package`（以及 Windows 上的 `make build-dev`）产出的 `hufu-ssh.exe` 是 **windowsgui 子系统**（双击不弹黑窗），所以在 Git Bash (mintty)、PowerShell、cmd 里敲 `hufu-ssh server web-token …`、`hufu-ssh serve …`、`hufu-ssh -h`，**stdout 看不到**（命令其实执行了，输出写进了没有控制台的进程）。要在终端里用 CLI / MCP / `serve`，就构建**控制台子系统**的同一份程序：`make cli` → `build/hufu-ssh-cli.exe`（`stdout`/`stderr` 与主密码提示在 cmd / PowerShell / mintty 都正常，同样内嵌终端库）；也可以手工 `go build -o build/hufu-cli.exe .`（不加 `-H=windowsgui`，但不内嵌终端库，备查）。继续用 windowsgui 的 `hufu-ssh.exe` 时还有两条绕法：① 重定向到文件再看——`hufu-ssh server web-token --device web --kind desktop --caps read,exec,session,approve,admin > token.txt 2>&1` 再 `cat token.txt`；`serve` 同理 `hufu-ssh serve --web > serve.log 2>&1 &` 再 `tail -f serve.log`；② 主密码走环境变量：`HUFU_MASTER_PASSWORD=… hufu-ssh serve --web > serve.log 2>&1 &` 再 `tail -f serve.log`（windowsgui 构建在 mintty / cmd 里读不了终端，`term.ReadPassword` 会报 `read passphrase: Access is denied`）。

**服务端新增的 op。** 窗口变成 mux 客户端以后，原来连着进程内 agent 直接做的事都成了服务端 op（能力门与权能见 `internal/opcap`）：

- `config_get`：脱敏的只读目录视图（defaults、hosts、ai.*、mcp.*、notify.*、monitor.*）与目录 `rev`；字面量密钥回 `""` 并带 `<key>_set=true`，只有 `env:` / `file:` 引用原样回（见下「保存语义」）；
- `config_edit` 新增动作：`ai_save` / `mcp_save` / `defaults_save` / `notify_save` / `monitor_save` / `policy_save` / `policy_delete`；`host_save` 新增 `host_key` / `ai` / `ai_confirm` / `ai_confirm_window` / `passphrase_ref` / `elevate`；另有 `host_set_secret`（存字面量口令，口令不进日志 / 审计 / 审批摘要）与 `host_import_sshconfig`（导入服务端机器的 `~/.ssh/config`）。这些动作和原有目录编辑一样过审批门、写审计、认 `if_rev`；
- `temp_host_save` / `temp_host_get` / `temp_host_forget` / `temp_host_set_password` / `temp_host_trust`（窗口的临时连接，只活在服务端内存）、`vault_passwd`、`host_test`（拨号一个还没保存的草稿主机）；
- `ops_status_get` / `ops_status_save`（巡检工作台状态）、`ai_session_read` / `ai_session_save` / `ai_session_list` / `ai_session_delete`（AI 对话）、`ai_memory_save`、`ai_models`；
- `upload_dir` / `download_dir` / `write_string` / `fs_home`（会话上的整目录传输、写文本文件与主目录，与 `fs_*` 同属 session 权能、human-only）；
- `script_list` / `script_save` / `script_delete` / `script_import` / `script_export`（脚本库，与 MCP / AI 同一份共享实现）、`script_show`（服务端侧的只读 op：把一份脚本文档整份读出来，read + human-only）、`completer_state` / `completer_import` / `completer_records_get` / `completer_record_add` / `completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`、`policy_list` / `policy_save` / `policy_delete`、`device_list` / `device_revoke`、`settings_get` / `settings_set`；
- `copilot_send`（整轮对话，见下）。

保存语义：`ai_save` / `policy_save` / `defaults_save` / `notify_save` / `monitor_save` 是**补丁**——按对象深合并，数组与标量整表替换，没写到的键保持原值，写 `null` 或 `""` 清空（`config_get` 里字面量密钥回 `""` 并带 `<key>_set=true`，回写快照不会抹掉密钥）；`mcp_save` 是**整块替换**——`{}` 清空整块，`servers[]` 与 `permissions` 不逐键合并，唯一的保留是同一个 server 的 header / env 键写成 `""` 时保留旧字面值，省略的键等于删除。

**状态搬到服务端与一次性迁移。** AI 对话（`ai-sessions/`）、巡检工作台状态（`ops-status.json`）、脚本库（`runbooks/`）、窗口的外观 / 语言偏好（`settings_get` / `settings_set`）与命令补全的记录（`completer_records_get` / `completer_record_add`）现在都存服务端：前两者走 `ai_session_*` / `ops_status_*`，脚本库走 `script_*`。升级时旧的本机文件会被**导入一次**：服务端还没有数据而本机有旧文件时才导入，导入完把旧目录改名成 `.imported`（`ai-sessions.imported` / `runbooks.imported` / `complete.imported`）防止重来；`ops-status` 只在服务端为空时把旧文件存进去一次。窗口里改主题 / 终端配色 / 界面语言就是 `settings_set`（admin 权能，成功后重读 `settings_get`），本机 `gui.json` 只留窗口几何、最近连接、更新与监控面板状态（窗口本身不再读写其中的主题 / 语言键）；命令补全页读写服务端那份（`completer_state` / `completer_records_get` / `completer_record_add` / `completer_clear_host` / `completer_import`），窗口里只有内存缓存，不再写 `~/.hufu-ssh/complete/`。没有 admin 或没连上时这些页面只读（「本设备未授予 admin 权能：偏好只读」/「…补全历史只读」）。

**`ClientEnv`。** 只属于人自己这台机器的能力（文件对话框、本地 shell、本地文件、自更新、清理旧更新、应用目录）收进 `internal/gui/clientenv.go` 的接口，桌面实现是 `clientenv_desktop.go`（与以前同名行为），浏览器实现是 `clientenv_js.go`（每一样都回明确错误）。属于服务端的东西（vault、目录、会话、主机文件）不在这里，它们是 mux op。

**网络监听（TLS 1.3）。** `hufu-ssh serve --listen 127.0.0.1:7443` 让服务端在自己的 IPC 端点之外再开一个 TLS 1.3 的监听端口；不带 `--listen` 时只服务本地端点，`--listen` 是显式的 opt-in。绑非回环地址（含 `:7443`、`0.0.0.0:7443`）必须再加 `--allow-remote`——把凭据持有者暴露到网络是一个决定，不是默认值。配对过的设备用 `--endpoint tls://host:port` 连它，本地 IPC 端点同时照常服务；`tls://` 端点不会自动拉起 agent：网络那头是别人机器上的服务端，连不上就是连不上。

**配对与设备。** 在服务端那台机器上：`hufu-ssh server pair --device NAME --kind desktop|cli|mcp|ai|agent --caps a,b --addr HOST:PORT [--data-dir DIR]` 打一个 JSON（`pair_url` / `pin` / `expires_at`），配对串形如 `hufu-pair://host:port#<base32(pin‖secret)>`，一次性、10 分钟过期。在客户端那台机器上：`hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]` 先核对服务端的 pin（不符就失败，退出码 2），再送一次性 secret，**成功后**才写 `device.key` 与 `servers.json`（都是 0600）。`hufu-ssh server device list` 看台账，`hufu-ssh server device revoke <id>` 吊销一个设备——**即时生效**，它下一次握手就被拒。

**七枚权能。** `read` / `exec` / `session` / `forward` / `approve` / `audit` / `admin`。`mcp` 与 `ai` 是机器类型，永远不能持有 `approve` / `audit` / `session` / `forward` / `admin`：配对时就拒，台账里写了也会在每次调用时再拒一次。

**`server_info` / `unlock` / `vault_lock`。** vault 锁着时只放行这三个 op，其余一律回 `locked`。`unlock` 对本地 IPC 连接随时可用（socket 的文件权限 / 命名管道的 SDDL 就是认证，不看 `allow_remote_unlock`，还可带 `create:true` 建第一个 vault；见上「桌面窗口不持凭据」）；远程 TLS 与浏览器连接要求 `server.json` 的 `allow_remote_unlock` 为 `true`（**默认关**）且设备是 human + `admin`。口令从请求里读，不写日志、不进审计。`vault_lock` 只丢掉内存里的密钥，**进程与监听都不退**。`server.json` 的权限检查在 POSIX 上是硬的：不是 0600 就连设备台账与远程解锁开关都不采信（并告警）；Windows 上核对不了权限，只打一行 `warning:` 并**强制关闭远程解锁**（设备台账仍按文件内容采用，ACL 校验待补）。

**服务单元。** `hufu-ssh server --print-unit systemd|launchd|windows` 把 unit / plist / Windows 服务定义的文本打到 stdout（只打印、不落盘），重定向到哪个文件由你决定。

**协议能力（客户端可见的部分）。** 网络路径是 NDJSON 的 `hello` + 多路复用帧，可订阅 8 个主题：`approvals` / `audit` / `sessions` / `forwards` / `alerts` / `monitor` / `jobs` / `config`（每个主题还要对得上的权能）。今天真有事件的是 `approvals`、`sessions`、`forwards`、`jobs`、`config`，以及随告警与审计落地一起上线的 `alerts`、`audit`；`monitor` 主题是**保留**的——订阅它不报错，但目前没有发布者。交互会话是协议能力：`session_open` / `attach_session` / `session_input` / `session_resize` / `session_lease` / `session_close`——桌面窗口就经这组 op 打开终端（本地 IPC、远程 TLS、浏览器同一套），CLI 还没有对应命令；`session` 权能 human-only，机器类型（`mcp` / `ai`）永不持有，所以 AI 没有打开终端的操作。
**只读查询与并发约定。** `audit_query` 读审计（`{since, until, host, actor, source, op, tool, session, result, device, format, limit, cursor}`，`format` 是 `json` / `jsonl` / `csv`，CSV 仍是 19 列）；`alerts_query` 读告警事件（`read` 权能，按 `host` / `severity` / `state` / `since` / `until` 过滤，默认 200 条、最多 1000）。写配置的 `config_edit` 可以带 `if_rev`：目录在上次读取之后被改过就回 `config_stale`（退出码 1，响应里带当前 `rev`，改动**没有**生效）；成功的读写响应都带 `rev`，目录一改就广播 `config_changed`。
**监控与告警在服务端。** `monitor.mode` 决定什么时候采样：`while_session`（默认，和以前一样——有会话才采）、`always`（服务端常驻采样，谁都不必连着）、`off`（不采）。样本仍落在 `~/.hufu-ssh/monitor/`（`raw-<日>.<pid>.jsonl.gz`），`monitor.retain_days` 大于 0 时按天裁剪。告警的 Fresh / Cleared 各落一行 `alerts-YYYY-MM-DD.jsonl.gz`（与样本共用 `retain_days`）。外发 webhook 默认关：`notify.webhook{url, enabled, min_severity}`，`min_severity` 是 `warning`（默认）或 `critical`；4xx 不重试，5xx 退避重试 3 次后放弃并**只写一条审计**（`op=notify`、`tool=webhook`、`actor=system`）；URL 存在 vault 里，`config show` 显示为 `***`，`doctor` 不解锁 vault，所以这一项它永远只报 `webhook: unknown`（并提示去看配置里的 `notify.webhook`）。webhook 只能由 admin 的 `config_edit` `notify_save` 改（过审批门、记审计）；配对的机器类设备（`ai` / `mcp`）不持 `admin`，所以没有任何 AI 写工具能改它。
**服务端调度器。** `schedule_list` / `schedule_save` / `schedule_delete` 把「定时跑一次只读检查」放到服务端：目标只有两种——`health`（采一次健康快照）和 `runbook`（跑一个脚本库脚本的 dry-run），所以定时跑**永远不会改主机**。`schedule_list` 要 `read` 权能，存 / 删要 `admin`。节奏是 `every`（如 `5m`，从上一次计划时间或创建时算）或 `at`（服务器本地时区的 `HH:MM`），二者只能给一个。每条报 `state`（`pending` / `ok` / `failed` / `missed`）、起到的 `job`、`last_planned_at` / `last_run_at` / `next_at` 与 `error`；服务端停机期间**错过的槽位不补跑**（记 `missed`，下一次就是下一个槽位），改 `every` / `at` 不会把没跑的槽误报成 `missed`。调度表落在数据目录的 `schedules.json`，原子写。
**备份与恢复。** `hufu-ssh server backup --out FILE [--data-dir DIR] [--no-ai-sessions] [--no-facts] [--monitor-days N]` 把服务端数据目录打成一个 tar.gz，`hufu-ssh server restore FILE --data-dir DIR [--force]` 恢复它。备份里有 vault（密文，所以打包不需要主密码）、`server.json`、`jobs.json`、`schedules.json`、审计日志与轮转档、`policies/`、`runbooks/`、`ops-status.json`、`scheduler/jobs.json`（老数据目录的兼容项）、`scheduler/runs/`（若存在）、`ai-sessions/`、`facts/`、`monitor/`；**没有** `server-state.json`（可丢弃的运行态，恢复它会复活过期的锁）。恢复是严格的：每个文件先按 MANIFEST 里的 sha256 校验、schema 比本版本新就拒、目标非空要 `--force`、有服务端正在用的目录直接拒，解出来的树一律 0700 目录 / 0600 文件。**`server.key` 不在备份里**：恢复到一台没有 `server.key` 的机器（或空目录）时，新起的 `serve` 会自己生成新的服务器密钥，已 pin 过旧指纹的客户端需要重新配对；恢复不会删目标目录里已有的 `server.key`，所以原机就地覆盖恢复通常还留着原来的 pin。要保住原密钥就自己按 0600 单独备份它。恢复的输出 JSON 里带一个 `server_key` 字段说明这件事（备份的 MANIFEST 里对应 `not_carried: ["server.key"]`；`excluded` 仍然只列 `server-state.json`）。

**会话上的 SFTP（`fs_*`）。** 会话打开后，列目录、看属性、改名、建目录、删文件都是服务端 op：`fs_list` / `fs_stat` / `fs_rename` / `fs_mkdir` / `fs_rm`，每个都带 `session`，走该会话自己的 SFTP 通道（`session` 权能、human-only）；`fs_mkdir` 有 `all`（连父目录一起建），`fs_rm` 有 `recursive`。写类各记一条带 device 的审计；会话不存在或已回收回 `session_gone`。

**`audit query` 的输出形状。** 和其它 CLI 一样是一个 JSON 对象：`{ok, action, audit:{format, entries[] | csv, next_cursor, truncated}, duration_ms}`——所以 `--format csv` 的正文在 `audit.csv` 里（`jq -r .audit.csv`），JSONL 在 `audit.entries` 里；要裸文件用 `--out FILE`（写出 0600）。

**AI Copilot 在服务端。** `copilot_send`（`{"text": "…", "conversation_id"?: "…"}`）把一轮对话交给服务端：模型调用、工具调用与 transcript 都在服务端，这一轮的结果在同一个应答里整轮回来（`copilot{conversation_id, reply, tool_calls[], messages}`，不再逐字流式；流式帧 `copilot.delta` 等是后续版本），这一轮本身也记一条审计（`copilot_send`）。MCP 工具审批走服务端审批门；终端里的 `ai` 命令也是整轮返回后一次落地；设置页的模型列表由 `ai_models` 从服务端取（用服务端的密钥）。

**单实例。** 端点目录下有一个 `agent.lock` 文件锁：已有活着的服务端在监听同一个端点时，第二个 `serve` 会被拒绝启动，而不再把别人的 socket 删掉顶替；只有没人应答的 socket（上次异常退出留下的）才会被清掉重建。Windows 上同名命名管道本身建不出来，结果一样是起不了第二个。

**端点守卫。** 在 unix socket 端点（Linux / macOS）上，`serve` 每 30 秒核对一次自己绑的 socket 身份（inode / dev）：发现它被别的进程换掉或删掉，就写一条审计（`op` 是 `endpoint_stolen`，`actor=system`）并停止监听——宁可停，也不让两个进程长期各持一份 vault。Windows 用的是命名管道，别的进程顶替不了它（同名管道建不出来），所以这项检查在 Windows 上不开。

**版本兼容。**

- 0.3.1 的 CLI / MCP 走本地 IPC 照旧可用（同一份 `Request` / `Response` 协议，退出码不变）；本地这条老路径仍接受 `lock`（会停掉服务端），所以下一条禁令还在。
- **0.3.x 的桌面窗口不得与 0.4 的 `serve` 同机同端点并用。** 旧窗口的连接接管会先向端点发 `lock`、再自己绑上去；本地老路径仍会响应 `lock` 并退出，于是旧窗口赢、`serve` 停掉。请升级窗口，或让 `serve` 独占这个端点。
- `tls://` 端点需要 ≥ 0.4 的客户端：0.3.1 的客户端不认这个写法，会把它当成 unix socket 路径去连接，得到「agent 不可用」（退出码 6）。
- 网络路径（协议 2）里 `lock` 已废除：收到会回 `unsupported`，请用 `vault_lock`（丢密钥、不退进程）。

## MCP

把这段配置给支持 MCP 的 AI host：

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

窗口右上角的 MCP 图标会复制本机实际路径的配置。

默认只暴露 5 个工具，其余操作收进一个入口按需展开（宿主会把每个工具的名字、描述和 JSON schema 都塞进模型上下文，几十个工具是纯开销）：

- **`ssh_hosts`**、**`ssh_ping`**、**`ssh_exec`**：主机列表、连通性、执行命令（`ssh_exec` 支持 `sudo`、PTY、超时和输出截断）；`ssh_hosts` 只列「允许 AI 操作」开着的主机，关掉的主机不在列表里，点名它的 MCP 操作也会被 daemon 拒绝
- **`ssh_transfer`**：收发文件，`{host, direction: "upload"|"download", local, remote, mkdir?, mode?, verify?}`（`upload` 时 `local` 是本机、`remote` 是远端，`download` 反之；原来 `ssh_upload` / `ssh_download` 两个工具合成了它）
- **`hufu_op`**：`{op, args}`，一个入口包下 108 个操作：
  - 不写 `op` 或 `op: "list"`：返回目录 `{count, ops: [{name, group, summary}, …]}`（按 `name` 排序，`summary` 只是原描述的第一句）；`args.group` 可按 `health` / `monitor` / `safe` / `ops` / `script` / `cluster` / `host` / `forward` / `system` / `firewall` / `container` / `image` / `file` / `k8s` / `compose` / `batch` / `completer` / `settings` / `ai` 过滤
  - `op: "help"` + `args: {"name": "<op>"}`：返回该操作的完整描述与参数 schema（`{name, description, input_schema}`）；名字不认识时明确报错
  - `op: "<名字>"` + `args`：执行，效果和结果与原来的独立工具完全一样。名字也就是原来的工具名：`ssh_health`、`ssh_sample`、`monitor_history`、`facts_get`、`check_run`、`runbook_list` / `runbook_show` / `runbook_run`、16 个 `ssh_safe_*` 写操作封装（参数先校验再执行）、7 个 `ssh_container_*`（3 个只读 list / images / logs + 4 个写 start / stop / restart / rm）、`ssh_k8s_*`、6 个 `ssh_compose_*`（`ssh_compose_create` 单列在下面的 35 个写操作里），以及 35 个会改主机的写操作 —— `ssh_service_*` / `ssh_timer_*` / `ssh_crontab_write`（system 12）、`ssh_firewall_write`（firewall 1）、`ssh_container_create` / `import` / `upgrade` / `edit` / `commit` / `export` 与 `ssh_container_network_*` / `volume_*` / `config_*`（container 13）、`ssh_image_*`（image 8）、`ssh_compose_create`（compose 1），以及 B 轮新增的 —— `script_list` / `script_save` / `script_delete` / `script_import` / `script_export`（script 5，`script_list` 只读）、`cluster_list` / `cluster_monitor` / `cluster_diff` / `cluster_run` / `cluster_save` / `cluster_delete`（cluster 6，前三个只读、`cluster_run` 会改主机）、`host_save` / `host_delete` / `group_save` / `group_delete` / `host_move_group`（host 5）、`forward_save` / `forward_delete`（forward 2）、`monitor_purge`（monitor 1）、`file_mkdir` / `file_rename`（file 2）、`batch_upload`（batch 1），以及 P3 尾巴的 —— `completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`（completer 4）、`settings_get` / `settings_set`（settings 2）、`ai_session_list` / `ai_session_delete`（ai 2）

那 65 个同名操作与 AI Copilot 的同名工具是**同一份实现**（`internal/opstools`）：一套命令（都来自界面确认条用的同一批构建器）、一个闸门（`DecideWrite` + `AI 参与程度`：`deny` 连计划也拒、`ask` 只允许 dry-run、`allow` 允许真跑）、一个计划形状（`ok` / `tool` / `host` / `dry_run` / `plan` / `command` / `approval_required`，真跑再带 `approval` / `exit_code` / `output` / `truncated` / `duration_ms`）。这 65 个按「改什么」分五路：40 个远端命令（`OpExec` / `OpUpload` / `OpMonitorPurge`，真跑带 `RequireApproval`）；10 个共享写（`script_save` / `script_delete` / `script_import` / `script_export` 写 `~/.hufu-ssh/{runbooks,policies,exports}`；`completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` / `completer_clear_host` 写 `~/.hufu-ssh/complete/`；`settings_set` 写 `<vault 目录>/gui.json`；`ai_session_delete` 写 `~/.hufu-ssh/ai-sessions/`——在 AI / MCP 这一面由共享实现就地执行，不经 daemon：没有审批弹窗、也不写 daemon 审计，人工同意 = 设为 `allow`；桌面窗口走 mux 时同一个 op 由服务端代跑并记审计）；9 个连接目录（`host_*` / `group_*` / `forward_*` / `cluster_save` / `cluster_delete`，走 `OpConfigEdit`：daemon 审批 + 审计、approval 摘要只含目标名、明文口令只收 `env:` / `file:` 引用）；以及 6 个只读（`script_list`、`cluster_list` / `cluster_monitor` / `cluster_diff`、`settings_get`、`ai_session_list`，跳过闸门）。

运维类操作与面板 / `ai` 是同一个 `internal/opstools` 实现；`runbook_run` 的 `dry_run` 默认
true；MCP 进程不读加密配置、默认按 `ask`，`dry_run=false` 会被拒，用环境变量
`HUFU_AI_PARTICIPATION=allow|ask|deny` 显式放开。所有动作受全局 `policy`（内置策略 + `block` / `review`）、
`approval` 和可选的路径根限制；MCP 调用方还可通过
`mcp.permissions` 按 `server` / `server.tool` / `*` 设 `allow` / `approval` / `deny`。

宿主不支持按需展开时，用 `hufu-ssh mcp --flat-tools`：工具面回到旧的平铺模式（每个操作一个独立工具，`ssh_upload` / `ssh_download` 也分开；共 113 个 = 5 个顶层 + 108 个目录操作），其它行为不变。

`hufu-ssh mcp --expose-addr` 会把主机地址也放进 `ssh_hosts` 的返回里；默认关闭 —— 这些内容会进
AI 的上下文，可能发给第三方模型提供方。

## 配置

唯一的配置文件是加密的 **vault**（默认 `~/.hufu-ssh/vault`，Windows 为
`C:\Users\<你>\.hufu-ssh\vault`），从创建第一刻起就是密文。没有明文配置阶段。

GUI 的连接表单、`hufu-ssh config edit`、`hufu-ssh config import` 都可以改配置。
vault 内的 JSON 结构：

```json
{
  "defaults": {
    "groups": ["生产", "测试"],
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
      "group": "生产",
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
      "notes": "对外服务"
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

- `auth.type`：`key` 或 `password`。
- 口令、私钥口令、sudo 密码可以写 `env:NAME` / `file:PATH`，保存时保留引用，不会烘焙明文。
- `host_key`：`tofu`（默认）、`known_hosts`、一个 known_hosts 路径、`insecure`（危险，仅测试）
  或 `SHA256:...` 固定指纹（多个用逗号分隔）。指纹就存在这里，所以
  **不需要 `~/.ssh/known_hosts`**；`known_hosts` 模式找不到文件时按“首次连接”处理，不报错，
  但那个文件属于 OpenSSH，hufu-ssh 只读不写。
- `approval`：`auto` / `elevate` / `always`。
- `approval_timeout`（默认 120s）：已经弹出去的审批在最后一个前端（窗口 / 终端 / 附着流）断开之后**不会**立刻被拒，而是等到这个时限，超时以 `approval_timeout` 失败（CLI 退出码 124）；一个前端都没有时**新**到的审批请求仍然立刻回 `approval_unavailable`（退出码 5）。
- `hosts.<别名>.ai` / `ai_confirm` / `ai_confirm_window`：每台主机的 AI 开关，只约束 AI Copilot 与 MCP
  （人的 CLI / GUI 请求不走这道闸）。`ai` 缺省或 `"allow"` = 允许 AI 操作这台主机；`"deny"` = 这台主机对
  AI 不可见（`ssh_hosts` 里不出现），点名它的每个 AI / MCP 请求都被 daemon 拒绝（「AI 不允许操作主机 <别名>…」，
  原文透传给模型）。`ai_confirm` 打开后，AI 连接这台主机前先弹审批窗让人确认；批准后 `ai_confirm_window`
  （缺省继承 `ai.policy.confirm_window`，再缺省 15 分钟；必须 > 0 且 ≤ 24 小时）内不再询问，窗口到期、
  或这台的开关 / 窗口被改过就重新确认。批准写一条 `ai_confirm` 审计（「AI 确认空窗期开启 <别名> N 分钟」）。
  窗口里在**资产**页改：宽窗详情栏 / 窄窗展开行的「AI」节有「允许 AI 操作」「AI 连接时需要确认」两个勾选框
  + 「确认空窗期（分钟）」（留空＝继承全局，整数分钟 1..1440，只在「需要确认」勾着时可填）+「保存」；
  列表与详情上会标「AI 不可见」/「需确认」。AI 写终端（`terminal_fill` / `terminal_exec`）不过 daemon，
  窗口自己按同一对开关判（`deny` 回同一句拒绝文案，`ai_confirm` 弹窗确认并记窗口自己的一份空窗期）。两边的空窗期**各自独立**：
  终端这边批准一次只放开 `terminal_fill` / `terminal_exec`，同一主机走 daemon 的操作（`ssh_exec` 等）仍按 daemon 的审批与空窗期来，互不代签。
  AI / MCP 看到的 clusters 也按同一开关裁剪：成员 / 声明 / 角色里被关掉的主机不出现，一个可见成员都不剩的 cluster 整条不返回。
  配置里照旧可以写（`hufu-ssh config edit`）。
- `upload_roots` / `download_roots`：本地文件路径的可选白名单。留空表示不限制目录
  （vault、审计日志和 `~/.ssh` 仍禁止）；填写后 AI / CLI 的本地文件只能位于这些目录下。
- `defaults.policy`：全局 shell 命令策略，基于 AST 解析，daemon 在每次 `OpExec` 上按它裁决（人、AI、MCP
  三个来源用的是同一份）。生效的策略 = **内置策略**（`enabled` 按 id 选）+ **你自己的规则**：`block` 命中
  直接拒绝，`review` 命中弹出审批窗口让人确认，两个列表之外的命令直接放行。窗口里在标题栏的「命令策略」页就能改它（内置策略勾选 + 自定义规则增删），配置里照旧可以写。
  - `enabled`：启用的内置策略 id 列表。**缺省（没有这个键，或写 `null`）等于默认集**，显式写 `[]` 才是全关，
    写不认识的 id 会被配置校验拒绝。所以老配置升级后默认集里那 4 条 `block` 内置策略立刻生效。
  - 内置策略（只看你启用哪几条，不改写你自己的规则）：
    - `block`，默认开：`rm-rf-root`（`rm` + `-rf` + 路径正好是 `/`）、`mkfs`（`mkfs*`）、
      `dd-write-device`（`dd` + 参数含 `of=/dev/`）、`wipefs`。
    - `review`，默认关：`power-control`（`reboot` / `shutdown` / `poweroff` / `halt`）、`chmod-777`（`chmod` + `777`）、
      `firewall-flush`（`iptables -F` / `ufw disable`）、`sshd-stop`（`systemctl` / `service` / `pkill` / `killall` + `sshd`）、
      `docker-prune`（`docker` + `prune`）、`kubectl-delete`（`kubectl` + `delete`）、
      `sql-drop-table`（参数含 `DROP TABLE` / `drop table`）。
  - 规则字段：`cmd`（命令名）、`arg`（参数）、`path`（路径参数），为空则不限制；每个字段认三种写法：
    `=` 开头是**精确匹配**（如 `path: "=/"` 只命中根目录）、含 `*` 是**通配**（`path.Match` 全值匹配，`*` 不跨 `/`，
    如 `cmd: "mkfs*"`）、两者都不是时保持原语义（`cmd` 精确、`arg` 参数子串、`path` 路径前缀）；`=` 优先于 `*`。
  - 含变量或嵌套过深的命令无法静态分析，一律进入 review。
- `defaults.groups` 决定分组顺序；主机上的 `group` 会自动补进去。
- `clusters`：具名集群，键是集群名。`members` 是显式成员（按声明顺序在前）；`tags` / `group` / `keyword` 是选择器（与 `exec --tag/--group` 和菜单筛选同一套语义，设了的字段都要命中），命中的主机按目录顺序补在后面并去掉重复；`roles` 是「别名 → 角色」（自由文本，不要求别名已存在）；`notes` 是备注。显式写的别名即使不在目录里也保留、不会被静默丢掉（错误会在成员行里报出）；名字与成员去空白、空名丢弃。
- `ai`：内置 Copilot 的配置。`enabled` 打开面板；`endpoint` / `api_key` 指向模型服务
  （密钥同样支持 `env:` / `file:` 引用）；`models` 列出可选模型，`active_model` 指定当前使用的；
  `ai.policy.approval` 是 AI 动作的审批口径（`auto` / `elevate` / `always`），`max_concurrent`
  限并发；`ai.policy.confirm_window` 是「AI 连接时需要确认」的确认空窗期（默认 15 分钟，最大 24 小时；主机可用 `ai_confirm_window` 覆盖）；`ai.policy.terminal` 决定 AI 能否写当前终端（`fill` 默认只允许 `terminal_fill` 只填 / `execute` 再允许 `terminal_exec` 确认后执行 / `off` 关闭）；`ai.policy.participation` 是全局「AI 参与程度」（`ask` 默认只让 AI 规划 / dry-run、`allow` 允许 AI 执行（每次改动仍弹审批）、`deny` AI 不碰改动；只在脚本 / 步骤未声明 `ai` 时生效）；`context` 决定模型能看到哪些主机信息与健康摘要（`include_server_info` / `include_health`；旧的 `include_recent_output` / `recent_lines` 已不再生效，旧配置里留着它们会被忽略、不报错，下次保存后自动消失）；`memory` 是长期记忆文件的开关与路径。

配置命令：

```bash
hufu-ssh config show      # 打印（字面量密钥显示为 ***）
hufu-ssh config edit      # $EDITOR 编辑后重新加密
hufu-ssh config import <file|-> [--force]
```

修改主密码：

```bash
hufu-ssh passwd           # 先锁定窗口或停掉 daemon
```

窗口里的「设置 → 安全」把当前密码与新密码发给服务端（`vault_passwd` op，admin + human-only）重加密，不需要锁定；`hufu-ssh passwd` 仍是离线改文件，要先锁窗口或停服务端。
## 安全模型

**已经做到的：**

- vault 用 Argon2id（3 次、64 MiB、4 并行）派生密钥，AES-256-GCM 加密；
- 主密码只进入服务端进程（`serve` / 内嵌服务端）：桌面窗口、CLI、MCP、AI 与浏览器都是客户端，不持有主密码、私钥或登录口令（窗口只在校验解锁时把主密码发给服务端一次，不保留、不进日志 / 审计）；
- 交互式 shell 由服务端经 `session_*` op 打开，窗口只是 mux 客户端；`session` 权能 human-only，机器类型（`mcp` / `ai`）永不持有，所以 AI 没有任何打开终端的操作；
- 浏览器连接是台账设备（kind / caps 来自台账），永远不是 `kind=local`；浏览器不能 `unlock`（除非 `allow_remote_unlock`）、不能 `create` 第一个 vault；
- AI 只能发受限操作（执行、上传、下载、状态读取与安全封装等），受全局命令策略
  （`defaults.policy` 的内置策略与 `block` / `review`）、`ai.policy.approval`、可选的路径根和审批控制；
- 每台主机还有自己的 AI 开关：`hosts.<别名>.ai: "deny"` 让 AI / MCP 根本看不到它，`ai_confirm: true` 让 AI 连接前先经人确认（确认后空窗期内不再问）；
- 审批弹窗、审计日志、host key 校验都不经过 AI；
- 首次连接的主机密钥：窗口在时由人核对后钉住；没有窗口时（AI / MCP / 脚本）由 daemon
  信任一次并写审计（`host_key_trust`，含指纹），同时把指钉进 `host_key`，
  随后一律按指纹校验；密钥变化永远报错，不会自动信任；
- 本地 shell 不需要 vault，也不经过服务端。

**没有做到的（诚实说明）：**

- 没有硬件根签名 / TPM / Secure Enclave 支持；
- 发布包尚未做代码签名和 macOS notarization，系统可能提示未知开发者；
- 运行中的进程和已解锁的 agent 内存仍可能被同用户权限的恶意程序读取；
- AI 首次连上一台未固定的主机时不会被拦住（否则无人值守的机器上 AI 寸步难行），
  这一次信任记录在审计日志里，事后可查；
- 本地文件路径默认不设目录白名单：除了 vault、审计日志和 `~/.ssh`，AI 可以上传/下载任意
  本机文件；需要限制时配置 `upload_roots` / `download_roots`；
- 自动更新依赖 GitHub Releases；仓库还没发布版本时只会在设置页显示提示；
- 浏览器里的终端 v1 只有渲染 + 键盘 + resize（用仓库自带的 `internal/vtscreen` 解析字节、mygo 的 `ui` 画格，不是 libghostty-vt——它没有 js 构建；桌面仍用 libghostty-vt、渲染路径未变）：无选区 / 复制、无鼠标上报、无超链接、无粘贴（`InputCommand "paste"` 未接）、无光标闪烁；浏览器端到端还没有在真浏览器里验证过。

## 环境变量

| 变量 | 用途 |
|---|---|
| `HUFU_VAULT` | 覆盖 vault 路径 |
| `HUFU_ENDPOINT` | 覆盖 IPC 端点（named pipe / unix socket） |
| `HUFU_MASTER_PASSWORD` | 无人值守时提供主密码（显式降级） |
| `HUFU_ASKPASS` / `SSH_ASKPASS` | 无 TTY 时的外部取密码程序 |
| `HUFU_NO_AUTOSTART` | 禁止 CLI/MCP 自动拉起 agent |
| `HUFU_AI_PARTICIPATION` | 把全局 AI 参与程度交给 `hufu-ssh mcp` 进程：`allow` / `ask` / `deny`（大小写与空白容忍；未设或非法值按 `ask`，非法值打日志） |
| `HUFU_LOCAL_SHELLS` | 本地 shell 自定义项：`标签=命令 参数…`，多项用系统路径分隔符 |
| `MYGO_GHOSTTY_VT` | 指定 libghostty-vt 路径（覆盖内嵌库） |
| `MYGO_MIRROR` | `make native` 的下载镜像前缀 |
| `HUFU_AUDIT_MAX_BYTES` | 审计日志单文件字节上限（默认 16 MiB），超了轮转 |
| `HUFU_AUDIT_ROTATE_HOURS` | 审计日志轮转周期（默认 24 小时） |
| `HUFU_AUDIT_RETENTION_DAYS` | 轮转出去的审计文件保留天数（默认 30 天） |
| `HUFU_LOG_LEVEL` | 服务端日志级别下限：`debug` / `info`（默认）/ `warn` / `error` |
| `HUFU_LOG_MAX_BYTES` | 服务端日志单文件字节上限（默认 16 MiB） |
| `HUFU_LOG_ROTATE_HOURS` | 服务端日志轮转周期（默认 24 小时） |
| `HUFU_LOG_RETENTION_DAYS` | 服务端日志保留天数（默认 30 天） |
| `HUFU_UPDATE_SOURCE` | 自更新的发布源：替换 `https://api.github.com/repos/<Repo>` 这一段（服务端要回 GitHub 那份 release JSON），不设就是 GitHub |

## 构建与发布

Makefile 只有一个输出目录：

- **`build/` 是唯一输出目录**：开发二进制、各平台 staging、临时下载、发布压缩包、
  校验和都在这里。
- `build/` 被 `.gitignore` 忽略，不会提交。

```bash
make build                      # 自包含的 build/hufu-ssh(.exe)（= make desktop，GUI 子系统）
make desktop                    # 同 make build：GUI 子系统（Windows 双击开窗、不弹控制台）
make cli                        # build/hufu-ssh-cli(.exe)：控制台子系统，CLI / MCP / serve 用（同样内嵌终端库）
make build-dev                  # 快速开发构建，终端库运行时下载
make wasm                       # 浏览器前端（wasm，gzip 后约 11.6 MiB）→ internal/webui/dist/，被二进制内嵌
make run                        # 构建并运行（ARGS=...）
make package VERSION=0.1.0         # 当前平台一个发布包
make package VERSION=0.1.0 GOOS=linux GOARCH=arm64
make checksums                  # build/SHA256SUMS.txt
make icon                       # logo.svg → ico/icns/png（+ Windows syso）
make native / make embed        # 只取/嵌入终端库
make test / vet / fmt
make clean
```

`build/` 里可能长这样：

```text
build/
├── hufu-ssh(.exe)                                  # make build / make desktop（GUI 子系统）
├── hufu-ssh-cli(.exe)                                  # make cli（控制台子系统）
├── hufu-ssh-0.1.0-windows-amd64.zip                # make package
├── hufu-ssh-0.1.0-linux-amd64.tar.gz
├── hufu-ssh-0.1.0-linux-arm64.tar.gz
├── hufu-ssh-0.1.0-darwin-arm64.tar.gz
├── SHA256SUMS.txt                                # make checksums
├── <goos>-<goarch>/hufu-ssh(.exe)                  # 打包用中间二进制
├── pkg/<goos>-<goarch>/                          # staging
└── native/<goos>-<goarch>/                       # 下载的终端库
```

压缩包内可执行文件不带平台后缀，平台/版本只在外层包名：

```text
# Windows zip
hufu-ssh.exe  logo.ico  README.md  README.en.md  OFL-*.txt  SHA256SUMS.txt

# Linux tar.gz
hufu-ssh  hufu-ssh.desktop  hufu-ssh.png  install-icons.sh
README.md  README.en.md  OFL-Inter.txt  OFL-JetBrainsMono.txt  SHA256SUMS.txt

# macOS tar.gz
hufu-ssh  hufu-ssh.app/  README.md  README.en.md  OFL-*.txt  SHA256SUMS.txt
hufu-ssh.app/Contents/{Info.plist,MacOS/hufu-ssh,Resources/logo.icns}
```

包内 `SHA256SUMS.txt` 覆盖包内可执行文件；发布页的 `SHA256SUMS.txt`（本地在 `build/SHA256SUMS.txt`）覆盖全部压缩包。

### 终端库（libghostty-vt）

自包含构建（`make build`、`make package`）会为目标平台下载并嵌入对应的库：

| 平台 | 嵌入文件名 |
|---|---|
| Windows amd64 / arm64 | `ghostty-vt-<goos>-<goarch>.dll` |
| Linux amd64 / arm64 | `libghostty-vt-linux-<arch>.so` |
| macOS amd64 / arm64 | `libghostty-vt-darwin-<arch>.dylib` |

`make native` 用 `scripts/fetchnative` 从 mygo 的 manifest 下载并校验 sha256，
`make embed` 把它放到 `internal/vtlib/`，构建标签 `hufu_ssh_embedvt` 将它编进二进制。
首次打开终端时会释放到 `~/.hufu-ssh/lib/vt/<sha256>/`，之后复用；`MYGO_GHOSTTY_VT`
可以覆盖。`make build` 会先为目标平台下载并嵌入库；`make build-dev` 和 `go test`
不要求本机有库（运行终端时由 mygo 缓存/下载）。

### GitHub Actions

`.github/workflows/release.yml`：

- 推送 `v*` tag 触发；
- 先跑 `make vet test`；
- 矩阵构建 `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`、`windows/arm64`；
- 每个 job 上传自己的压缩包 artifact；
- release job 下载全部 artifact，运行 `make checksums`，自动创建 GitHub Release 并上传
  压缩包和 `SHA256SUMS.txt`。
- tag 的 `v` 前缀会在版本里去掉：`v0.1.0` → `hufu-ssh-0.1.0-*`。

同一个仓库还有 `.github/workflows/ci.yml`，对每个 pull request 和推到 main 的提交跑门禁：`gofmt -l`（只列已跟踪的 `.go` 文件，不写回）、`go vet ./...`、`go test ./...`、`CGO_ENABLED=1 go test -race`（在 workflow 里显式打开 cgo——Makefile 顶层的 `export CGO_ENABLED := 0` 是给静态发布包用的，race 探针需要 cgo），以及 6 个平台的 `go build ./...`（不带 embed 标签，不联网下载终端库）。`internal/gui` 与 `internal/op*` 两个包今天有已知的数据竞态，跑在非阻断的 `race-known` job 里，其余包在阻断的 `race` job 里；文件注释写了修好之后怎么收。

## 使用的开源项目

| 项目 | 许可证 | 用途 |
|---|---|---|
| [Go](https://go.dev) | BSD-3-Clause | 语言与运行时 |
| [mygo](https://github.com/egoist/mygo) | MIT | 窗口、UI 组件、终端控件 |
| [Ghostty / libghostty-vt](https://github.com/ghostty-org/ghostty) | MIT | 终端解析与渲染 |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | BSD-3-Clause | SSH 客户端、host key |
| [golang.org/x/term](https://pkg.go.dev/golang.org/x/term) | BSD-3-Clause | 无回显密码输入 |
| [golang.org/x/sys, net, text, image](https://pkg.go.dev/golang.org/x) | BSD-3-Clause | 平台、网络、文本、图像支持 |
| [github.com/pkg/sftp](https://github.com/pkg/sftp) | BSD-2-Clause | SFTP 传输 |
| [github.com/Microsoft/go-winio](https://github.com/microsoft/go-winio) | MIT | Windows named pipe IPC |
| [github.com/ebitengine/purego](https://github.com/ebitengine/purego) | Apache-2.0 | 无 cgo 加载 libghostty-vt |
| [github.com/go-text/typesetting](https://github.com/go-text/typesetting) | BSD-3-Clause / Unlicense | 终端字体排版 |
| [github.com/kr/fs](https://github.com/kr/fs) | BSD-3-Clause | 本地文件遍历 |
| [Inter](https://rsms.me/inter/) | SIL OFL 1.1 | 界面字体 |
| [JetBrains Mono](https://www.jetbrains.com/lp/mono/) | SIL OFL 1.1 | 终端字体 |

完整的版本和传递依赖见 `go.mod` / `go.sum`；字体许可证以
`OFL-Inter.txt`、`OFL-JetBrainsMono.txt` 随发布包分发。

## 项目结构

```text
main.go                 入口：窗口、CLI、MCP、agent 按参数分发
internal/agent          解锁 vault、持有凭据、组装 daemon
internal/config         主机目录、策略、分组、secret 引用
internal/vault          Argon2id + AES-256-GCM
internal/daemon         SSH、执行、传输、转发、审批、审计
internal/gui            桌面窗口、设置、更新、本地 shell、文件面板
internal/localshell     本机 shell 探测
internal/update         GitHub Releases 检查、下载校验、替换可执行文件
internal/vtlib          嵌入 libghostty-vt 并释放
internal/mcp            MCP stdio 服务器（薄代理，无凭据）
internal/client         AI 侧唯一客户端
internal/ipc            named pipe / unix socket，mux 会话（DialMux / DialMuxAs / DialMuxConn）
internal/wire           hello 帧与 NDJSON mux 帧
internal/opcap          op → 权能表（fail closed；机器类型不持 human-only 权能）
internal/onagent        本地端点没人应答时按需拉起内嵌服务端
internal/webui          内嵌浏览器前端（wasm，gzip）
internal/webgate        浏览器网关：静态页面 + WebSocket /mux + bearer token 校验
internal/proto          请求、响应、错误码
scripts/buildtool       跨平台 staging、zip/tar.gz、SHA256SUMS
scripts/fetchnative     按目标平台下载终端库
scripts/genicon         logo.svg → ico / icns / png
packaging/              Linux desktop/install、macOS Info.plist
.github/workflows/      ci（PR 与 main 门禁）、release（tag 测试、矩阵构建、发布）
```

## 已知限制

- 预编译包还没有代码签名 / notarization；
- 自动更新的“安装”在下次启动生效，运行中的进程不会热替换；
- 更新需要当前用户对可执行文件所在目录有写权限；
- 从 GitHub API 检查更新受匿名速率限制（默认每天一次足够）；
- Windows 的 `windowsgui` 二进制在 PowerShell 中不会阻塞，脚本请用 `cmd /c` 或
  `Start-Process -Wait`；
- 容器升级无法精确还原的配置会被拒绝并逐条列出原因（健康检查、compose 管理的容器、按镜像 ID 创建、特权 / 自定义网络 / 资源限额 / 日志驱动等），不会做猜测性重建；
- 防火墙只对 firewalld / ufw 可写（逐条删一条规则 + 开 / 关端口表单，都是计划先行）；nftables / iptables 只读，本版本不提供直接写入；
- 服务列表用 `systemctl list-units --type=service --all --no-pager --plain --no-legend`，老版本 systemd 不认 `--plain` 时不猜状态（只认列表里的列，容忍表头与 ● 标记）；关键系统服务（sshd、网络栈、systemd 核心、dbus、防火墙、auditd）在「服务」页没有任何写操作，要动它们请在终端自己敲 `systemctl`；
- 定时任务 / 防火墙 / 服务的专用页面在会话的「系统」页（读的是当前会话连的那台主机）；脚本库页面只维护脚本、不连主机，不含这三张子页；
- `net-firewall` 的两条检查在判定不了时是 SKIP（防火墙块没回答、语法认不出、nft 规则集没有挂在 input 上的链、块的行数达到采集上限可能被截断、旧快照缺派生字段），既不当成 PASS 也不当成 FAIL；规则顺序（DROP 写在 ACCEPT 前面）与源地址 / 网卡匹配不模拟；
- 漏洞检查（`cve-baseline`）只做能明确判定的版本比较：不联网、没有回移（backport）与 epoch 知识；带 epoch / 字母约定不同 / 段数对不上 / 同一包多版本 / 没有包列表（无 `dpkg-query` 或 `rpm`）/ 清单为空 / 旧缓存快照（schema 4 之前）/ 包列表顶到 2000 行采集上限时一律 SKIP，既不当 PASS 也不当 FAIL；「已装 < fixed」会把只影响某个版本区间（如 regreSSHion 8.5p1–9.7p1）的更老版本也标出来，回移补丁后仍可能误报；内置清单是手工整理的起步清单、未联网核对，请以发行版公告为准，可在 `~/.hufu-ssh/cve/` 用同 id 条目覆盖；
- 体检历史每台主机只留最近 20 次（`ops-status.json` v3，更早的自动滚掉）；只有真正跑的体检才追加，「用上次采集离线复算」不追加（但会更新这台主机的「上次结论」）；v2 的上次结论迁移为 1 条历史，没有计数或没有目标包的老快照不做对比；换了策略包 / 配置档时不做「上次 vs 本次」；「已修复」只算上次 FAIL 且本次 PASS（本次 SKIP / WARN 或包里已无该 id 不算）；
- AI 参与程度默认 `ask`：写工具与 `runbook_run` 的真跑默认被拒（AI 只能 dry-run / 出计划，由人在界面执行），要放开必须有该脚本 / 步骤的 `ai: allow`，或把全局设为 `allow`（每次改动仍弹审批）；`hufu-ssh mcp` 不读加密配置、默认 `ask`，要用 `HUFU_AI_PARTICIPATION` 显式设，非法值仍按 `ask`；
- 关键系统服务（sshd、网络栈、systemd 核心、dbus、防火墙、auditd）除服务子页外，AI 的服务 / timer 写工具也一律拒绝（任何 `ai` 声明与全局设置都放不开）——要动请自己在终端敲 `systemctl`；
- 「AI 参与程度」只加在 59 个 plan-first 写工具与 `runbook_run` 上（AI 与 `hufu_op` 两面同一道闸门）；`ssh_exec` / `ssh_upload` / `ssh_download` / `ssh_safe_*` 与既有的容器 / K8s / Compose 写工具照旧只由主机策略、审批门与审计约束；vault / 密钥、审计日志、daemon 策略与审批配置、窗口命令策略没有任何 AI 写工具（也不允许添加）；明确没开放的操作：打开 / 停止端口转发（隧道只在窗口里开，AI 只能改 `forwards` 配置）、AI / MCP 设置本身（`ai.*` / `mcp.*`，自我扩权，硬禁）、钉主机密钥、临时主机、在面板里新开 / 实时对话的 AI 会话（`ai_session_delete` 只删已保存的会话文件）；本机文件的写（`script_save` / `script_delete` / `script_import` / `script_export`、`completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`、`settings_set`、`ai_session_delete`）：在 MCP / AI 这一面由共享实现就地执行，不经 daemon，因此没有审批弹窗、也不进 daemon 审计；桌面窗口走 mux 时同一个 op 由服务端代跑（过能力门、记审计），但共享实现本身仍然没有审批弹窗（已知限制）；
- 同一主机只读一次 shell 的历史文件；两个会话标签几乎同时打开、第一次读还没回来时可能各读一次（多读一次，无害）；
- 远端会话只设置 `TERM`，不设置 `LANG` / `LC_ALL`：远端账号的 locale 不是 UTF-8 时，中文等非 ASCII 输入字节正确但回显可能显示 `?` 或乱码，请在远端 shell 的 profile（如 `~/.bashrc`）里设 `LANG=…UTF-8`；
- 浏览器里的终端是 v1（渲染 + 键盘 + resize，含回滚 2000 行、DSR/DA 回复、SyncOutput 攒帧、标题）：无选区 / 复制、无鼠标上报、无超链接、无粘贴（`bracketedPaste` 帮手已备，`InputCommand "paste"` 未接）、无光标闪烁；它用仓库自带的 `internal/vtscreen` 解析字节、mygo 的 `ui` 画格（桌面仍用 libghostty-vt，渲染路径未变）；浏览器端到端还没有在真浏览器里验证过；浏览器连接不能 `unlock`（除非 `allow_remote_unlock`）、不能 `create` vault，桌面能力（文件对话框、本地 shell、本地文件写、自更新）在浏览器里明确报错；
- Windows 的 `hufu-ssh.exe`（`make build` / `make desktop` / `make package`）是 windowsgui 子系统：在 mintty / PowerShell / cmd 里 `server web-token`、`serve`、`-h` 的 stdout 看不到、主密码提示读不了（`read passphrase: Access is denied`）——用 `make cli`（`build/hufu-ssh-cli.exe`，控制台子系统）在终端里跑 CLI / MCP / `serve`，或者把 windowsgui 的输出重定向到文件、主密码走 `HUFU_MASTER_PASSWORD=…` 环境变量。
- 崩溃防护：主窗口与拖出窗口的每一帧绘制都包了 recover——一帧抛 panic 只掉那一帧（屏上写「界面绘制出错（已记入崩溃日志）」+ 位置 + 路径，程序继续运行），记录追加到 `~/.hufu-ssh/crash.log`（时间 / 版本 / pid / 位置 / panic 值 / goroutine 栈；找不到主目录时退到系统临时目录）；主入口 panic 记入同一文件后退出码 3；运行时的致命错误（并发写 map、没人 recover 的 goroutine panic）也指向这个文件；启动时若 crash.log 在 24 小时内被写过，首页写「上次异常退出（MM-DD HH:MM），详情见 <路径>」；帧层 panic 目前没有节流。
