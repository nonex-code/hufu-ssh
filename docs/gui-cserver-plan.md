# internal/gui 改走「服务端 mux 客户端」施工图

**性质**：只读盘点 + 施工图（本文件是这次唯一改动）。基线 `main@00c7848`，本文件写在分支
`agent/gui-plan-hufu-ssh`。行号都对着 `00c7848` 的工作区（`internal/gui` 下 266 个 `.go`，其中非测试
文件是被盘点的对象）。

**读者**：接下来写 `gui-switch` 的人（按第 6 节的批次施工），以及被第 8 节点名要补 op 的 srv-ops。

**硬约束（贯穿全文）**：现有 GUI 的 UI 视觉表现（布局 / 配色 / 字体 / 文案 / 交互视觉）一律不改。
下文凡会影响可见行为的点，写成「⚠️ 行为会变」，并汇总在第 7 节。

---

## 0. 结论摘要

1. **GUI 与业务/本机的耦合一共 3 类，口径可数**：
   - `agent` 包 API 调用点 **66 处 / 24 个文件**（业务方法 54 处 + 进程内生命周期 12 处），另 `agentRef()`
     访问器 31 处；还有 4 个 `internal/agent` 的类型被 gui 直接引用（编译期耦合，改 `tb.shell` 会连带改）。
   - 本机文件/路径访问 **17 项**（表见 §2）。
   - 本机能力（localshell / localfs / 本地 xfer / 文件对话框 / update / crash）见 §3，收进一个 `ClientEnv`。
2. **gui 里有一半的路根本不在 agent 上**：9 处 `client.Call(a.opts.Endpoint, …)`（§1.10）走的是 legacy 一次性
   协议，只允许本地 unix/pipe（`serializeLegacy`/`wire.LegacyAllowed`），而且写死了「永远和本机内嵌服务端
   说话」。切到「一套 mux 协议 + 可切服务端」时，这 9 处 + Copilot 的 34 处 `aiEng`（§1.11）必须一起改，
   否则页面对远程服务端就是坏的。
3. **本地路径几乎等于 remote 路径**：`remoteconn.go` 已经是 mux 客户端（`ipc.DialMux` + hello +
   `subscribe(approvals)` + `approval_list` + `vault_lock`/`unlock`），本地要做的是同一套代码换一个 endpoint。
   建议把 `remoteConn` 里与地址无关的部分抽成共用（§5.2），本地不必新写一套。
4. **未就绪依赖不小**：srv-ops 承诺的 op 在 `main@00c7848` 上**一个都没有落地**（`agent/srv-ops-hufu-ssh`
   分支此刻仍等于 `00c7848`）。此外盘点中还发现 **10 个 brief 里没提、但会阻塞 GUI 的缺口**（§8.2，G1–G10），
   例如 `config_edit.host_save` 只收 `env:`/`file:` 引用不收字面密码、`HostEdit` 没有 `host_key`/AI 开关字段、
   hostkey 错误在 wire 上没有指纹字段。

---

## 1. agent API 调用点全表

### 1.1 计数（可复现命令见 §9）

| 类别 | 处数 | 文件数 |
|---|---:|---:|
| `a.ag.<M>(…)` 直接调 | 17 | 7 |
| 局部 `ag := a.agentRef()` 后 `ag.<M>(…)` 业务方法 | 37 | 22 |
| 小计：**业务方法调用** | **54** | 24 |
| 进程内生命周期 / 构造（`agent.Open`×3、`agent.CreateVault`×1、`agent.Prompter`×1、`ag.Serve`×3、`ag.Ready`×3、`ag.Lock`×1） | 12 | 2 |
| **合计 agent API 调用点** | **66** | **24** |
| `a.agentRef()` 访问器调用 | 31 | 24 |

按方法的分布：

| 方法 | 处数 | 去向 |
|---|---:|---|
| `Config()` | 27 | `config_get`（读整份，Client 侧缓存） |
| `UpdateConfig(fn)` | 14 | `config_edit`（逐点动作见 §1.3） |
| `OpenSession` | 1 | `session_open` + `attach_session`（§4.1） |
| `OpenFiles` | 2 | `fs_list`/`fs_*` + `upload`/`download`（§4.3） |
| `StartForward` | 2 | `forward_start` / `forward_stop` / `forward_list`（已就绪） |
| `RegisterTempHost` / `TempHostSpec` / `ForgetTempHost` / `SetTempHostPassword` / `TrustTempHostKey` | 1 / 2 / 1 / 1 / 1 | 临时主机 5 个 op（srv-ops，未落地） |
| `TestHost` | 1 | `host_test`（srv-ops，未落地） |
| `ChangePassword` | 1 | `vault_passwd`（srv-ops，未落地） |
| `Serve` / `Ready` / `Lock` | 3 / 3 / 1 | **删**（GUI 不再起 agent） |
| `ConfigCopy` / `SetConfig` / `OpenShell` | 0 | **gui 里没有调用点**（见 §1.7） |

> 口径注：`Config()` 27 处 = `a.ag.Config()` 14 + 局部 `ag.Config()` 13。
> `UpdateConfig` 14 处 = `a.ag.UpdateConfig` 3 + 局部 `ag.UpdateConfig` 11（另 3 行是注释里的 `ag.UpdateConfig`，不算调用）。
> 两项加起来 41 = 54 − 13（13 = `OpenSession` 1 + `OpenFiles` 2 + `StartForward` 2 + 临时主机 6 + `TestHost` 1 + `ChangePassword` 1）。

### 1.2 `Config()` — 27 处，全部换 `config_get`（或客户端共享的 Config 快照）

读的都是 `*config.Config`：`Hosts`、`Defaults.Groups`、`Defaults.Bookmarks`、`Defaults.Policy`、
`Defaults.AuditLog`、`AI`、`MCP`。替代方案统一为：**客户端持一份 `config_get` 回来的快照**
（`a.cfg *config.Config` 或等价的读模型），登录/切换服务端/`config` 主题事件（`wire.TopicConfig`）时刷新。
`config_get` 必须是脱敏的（secret 只回引用），所以凡是需要「明文密码/引用」的地方要看 §1.3 的备注。

| 文件:行 | 读来做什么 | 替代 |
|---|---|---|
| `aipanel.go:591` | AI 面板拿 `cfg.AI`（默认模型、策略提示） | `config_get` 快照（`ai.*`） |
| `aipanel.go:1010` | 进入面板时 `cfg.AI.Memory.Enabled` | 同上 |
| `ai_context.go:38` | 给模型拼上下文（主机/策略摘要） | `config_get` 快照 |
| `ai_terminal.go:244` | 终端 `ai` 命令读 `cfg.AI.Policy.Terminal` | 同上 |
| `app.go:531` | `snapshot()` 里 `Defaults.Groups` | 同上（别在锁里发请求：快照字段改在 `config` 主题事件里更新） |
| `policy.go:65` | `policyNow()` 画「命令策略」页 | 同上（`defaults.policy`） |
| `settings_ai.go:27` | AI 设置页表单初值 | `config_get`（`ai.*`） |
| `settings_ai.go:455` | 检测模型后保存前读一次 | 同上 |
| `settings_ai.go:592` | 保存后重建引擎用的 `newCfg` | 同上（保存走 `config_edit ai_save`，返回值里带新 `rev`） |
| `settings_mcp.go:27` | MCP 设置页初值 | `config_get`（`mcp.*`） |
| `settings_mcp.go:196` | 导出 MCP JSON 生成内容 | 同上 |
| `settings_mcp.go:317` | 列表渲染 | 同上 |
| `settings_mcp.go:343` | 同上 | 同上 |
| `settings_mcp.go:402` | 读 `AI.Policy.Participation` 提示 | 同上 |
| `ai_terminal.go:197` | 终端 `ai` 命令取 `cfg`（同文件 244 的另一半） | `config_get` 快照 |
| `app.go:681` | 解锁成功后读 `cfg.AI` 建引擎、`SetAIParticipation` | **删**（引擎搬服务端，见 §1.11） |
| `app_hosts.go:37` | `bootstrapInfo` 取 `Defaults.AuditLog` | `config_get` 的 `rev`/`defaults.audit_log`；审计改走 `audit_query`（§2 第 10 项） |
| `cluster.go:197` | 集群页取主机表/集群声明 | `config_get` 快照（或 `hosts` op，它已带 `clusters[]`） |
| `completer.go:128` | 补全器读历史配置 | `config_get` / `completer_prefs` |
| `connectfail.go:44` | `hostConfig(alias)` 取该主机的 spec 来措辞失败页 | `config_get` 快照里的 `Hosts[alias]`（注意临时主机不在里面，走 §1.4） |
| `editor.go:63` | 连接表单取现有主机填表 | `config_get` 快照 |
| `editor.go:328` | 测试连接前取 `existing` 主机 | 同上 |
| `forward.go:551` | 按当前主机读「配置里的转发」来重建 | `config_get` 快照（或 `forward_list`） |
| `policy.go:103` | `setBuiltin` 先读当前 `EnabledPolicyIDs` | `config_get` 快照的 `policy` |
| `quick.go:234` | 快捷连接输入 `user@host` 时匹配已存主机 | `config_get` 快照 |
| `servers.go:243` | 服务端管理器读 `cfg`（分组/标签/转发摘要） | 快照 + `hosts` op（`hosts` 已带 tags/group/jump） |
| `sessions.go:56` | `bookmarkOrder()` 读 `Defaults.Bookmarks` | `config_get` 快照 |

（本节 27 行：`a.ag.Config()` 14 处 + 局部 `ag.Config()` 13 处；其中 `app.go:681` 是「删」、其余 26 处换 `config_get`。）

### 1.3 `UpdateConfig(fn)` — 14 处，逐点映射到 `config_edit` 动作

`config_edit` 现有 9 个动作（`internal/proto/config.go:18`：`host_save/host_delete/group_save/group_delete/
host_move_group/forward_save/forward_delete/cluster_save/cluster_delete`），srv-ops 承诺再加
`ai_save/mcp_save/defaults_save/notify_save/monitor_save/policy_save/policy_delete`。**注意**：现在的
`config_edit` 只收 `HostEdit.PasswordRef`（`env:`/`file:`），不收字面密码 —— 见 §8.2 的 G1。

| 文件:行 | 现在写的什么 | 替代动作 | 就绪？ |
|---|---|---|---|
| `connectauth.go:221` | 给已存主机写字面密码（`setHostPassword`，`connectauth.go:58`） | **G1**：需要 `host_save` 收字面 secret 或新动作 `host_set_password`（审计/日志不得落值） | ❌ 未就绪 |
| `editor.go:438` | 连接表单保存（`applyDraft`：新增/编辑主机，含密码/密钥/标签/组/备注/工作目录/可收藏/转发） | `config_edit` → `host_save`（+ G1 的密码字段）；转发部分走 `forward_save` | ⚠️ 需扩 HostEdit（G1/G2） |
| `editor.go:496` | `deleteHost()` 删除主机 | `config_edit` → `host_delete` | ✅ 已实现 |
| `groups.go:118` | 新建分组 `AddGroup` | `config_edit` → `group_save`（`Name`） | ✅ |
| `groups.go:150` | 重命名分组 `RenameGroup` | `config_edit` → `group_save`（`From`+`Name`） | ✅ |
| `groups.go:334` | 新建/重命名分组并在同一事务里把某主机挪进该组 | `group_save` + `host_move_group`（两步，非原子；或 srv-ops 让 `group_save` 带 `alias`） | ⚠️ 语义要定 |
| `hostkey.go:197` | 把指纹写进主机 `h.HostKey` | **G2**：`HostEdit` 没有 `host_key` 字段 → 需扩字段或新动作 `host_pin_key` | ❌ 未就绪 |
| `policy.go:50` | `policyEdit(fn)` 写 `Defaults.Policy` | `config_edit` → `policy_save` / `policy_delete` | ❌ 未就绪（opcap 已有名字，无 handler） |
| `servers.go:789` | 服务端管理器 `deleteHostByAlias` | `config_edit` → `host_delete` | ✅ |
| `servers_ai.go:87` | 写主机的 AI 开关（`h.AI`/`h.AIConfirm`/窗口分钟） | **G3**：`HostEdit` 没有 AI 字段 → 扩字段（`ai`、`ai_confirm`、`ai_confirm_window`） | ❌ 未就绪 |
| `sessions.go:100` | `importSSHConfig`：读 `~/.ssh/config` 后批量合并进目录 | 见 §2 第 13 项：建议服务端动作 `config_edit` → `host_import_sshconfig`（或客户端读文件后逐个 `host_save`，非原子、有 rev 竞争） | ❌ 未就绪 |
| `settings_ai.go:539` | `updateAIConfig` 写 `cfg.AI.*` | `config_edit` → `ai_save` | ❌ 未就绪 |
| `settings_mcp.go:172`、`:183` | MCP 服务器增删改 | `config_edit` → `mcp_save`（含删除语义：整份 `mcp.servers` 覆盖） | ❌ 未就绪 |

（本节 14 行：`a.ag.UpdateConfig` 3 处（`settings_ai.go:539`、`settings_mcp.go:172`、`:183`）+ 局部 `ag.UpdateConfig` 11 处。）

写入路径的通用改造（所有 14 处共用）：现在的 `UpdateConfig(fn)` 是「读-改-写」闭包，客户端持有目录快照
即可算新值；请求改成一条 `config_edit`，带上读时的 `if_rev`（`proto.ConfigEdit.IfRev`），失败拿
`config_stale`（`proto.ErrConfigStale`）→ ⚠️ 行为会变：并发编辑从「串行必成功」变成「可能被拒、要重试」。

### 1.4 临时主机 5 个方法 — 8 处

| 文件:行 | 方法 | 替代 op（srv-ops 未落地） |
|---|---|---|
| `quick.go:191` | `RegisterTempHost(name, host)` | `temp_host_register`（返回 alias 与 spec） |
| `quick.go:274` | `ForgetTempHost(tb.host)` | `temp_host_forget` |
| `editor.go:427` | `TempHostSpec(alias) != nil`（判断「该名字被临时连接占用」） | `temp_host_get`（或 `hosts` 的 `temporary` 标记 —— `proto.HostInfo.Temporary` 已存在，`app_hosts.go:45` 现在靠它过滤） |
| `hostkey.go:194` | `TempHostSpec(tb.host)`（信任指纹后取回带 pin 的 spec） | `temp_host_get` |
| `connectauth.go:219` | `SetTempHostPassword(alias, pw)`（临时连接改密码，返回新 spec） | `temp_host_set_password` |
| `hostkey.go:190` | `TrustTempHostKey(alias, fp)` | `temp_host_trust_key` |

> 兼容点：临时主机在服务端内存里，进程死了就没了（今天也是）。⚠️ 行为会变：GUI 不再持有 spec 副本时，
> 「tab 上带的 `tb.temp`」（`terminal.go:58-62`）改由 op 返回的 spec 填充；`adoptTempSpec`（`connectauth.go:229`、
> `hostkey.go:217`）保留，只是数据来源变成 op 返回值。

### 1.5 其余业务方法 — 7 处

| 文件:行 | 方法 | 替代 |
|---|---|---|
| `terminal.go:138` | `OpenSession(ctx, host, 80, 24)` | `session_open` + `attach_session`（§4.1） |
| `app_hosts.go:516` | `OpenFiles(ctx, host)`（批量上/下载用） | `upload` / `download` / `upload_dir` / `download_dir`（取决于 dir 与否，`app_hosts.go:524` 已经判了 `os.Stat(local)`） |
| `files.go:215` | `OpenFiles(ctx, tb.host)`（文件面板） | `fs_list` / `fs_stat` / `fs_mkdir` / `fs_rename` / `fs_rm` + 传输 op（§4.3） |
| `forward.go:510` | `StartForward(host, kind, listen, target)`（手动开隧道） | `forward_start`（已实现，返回 `forward_id`） |
| `forward.go:561` | `StartForward`（按配置自动重建隧道） | `forward_start` + `forward_list`（`forward.go:547` 之后那段改为读 `forward_list` 的 `forwards[]`） |
| `editor.go:375` | `TestHost(ctx, h)`（表单「测试连接」） | `host_test`（⚠️ 未就绪）；**注意** 它还会返回 hostkey 错误类型（`editor.go:378`/`:391`）→ 见 §4.2 |
| `passwd.go:96` | `ChangePassword(old, next)` | `vault_passwd`（⚠️ 未就绪） |

### 1.6 进程内 agent 生命周期 — 12 处 → 全部删

| 文件:行 | 现在 | 删掉后 |
|---|---|---|
| `app.go:586` | `agent.Open(agent.Options{VaultPath, Endpoint, Logger, Prompt, MFAPrompt})` | 删。GUI 不再解 vault；改 `onagent.Ensure` + `ipc.DialMux` + `unlock` op（§5.2） |
| `app.go:615` | `go ag.Serve(ctx)` | 删（server 由自己/另一进程持有端点） |
| `app.go:621` | `waitServing(ag, serveDone)`（`:807`） | 删；换成 hello 的成功/版本协商（`ipc.DialMux` 已经做完） |
| `app.go:637-648` | 监听 agent 是否停（空闲锁 / 被接管）→ `onAgentStopped`（`:826`） | 改成监听 mux 会话断开（`MuxSession` 的 `ErrSessionClosed`，或 `subscribe` 的 `TopicConfig`/`approvals` 断流）→ 同一个 `agentStoppedScreen` 文案（不改文案） |
| `app.go:673-681` | `a.ag = ag`；`ag.Config()` 建引擎 | 删；`a.cfg` 来自 `config_get`，引擎改 `copilot_send`（§1.11） |
| `app.go:737` | `go ag.Lock()` | 换 `vault_lock` op（本地/远程都要） |
| `app.go:807-819` | `waitServing` | 删 |
| `app.go:809` | `ag.Ready()`（在 `waitServing` 里） | 删 |
| `app.go:614` | `takeOverEndpoint(ctx)`（`:776-801`，发 `proto.OpLock`） | **删**（`OpLock` 已在 proto 2 移除，见 `opcap.IsRemoved`；改 `vault_lock`，且不再抢端点 —— 端点归 server 进程） |
| `app_hosts.go:27-46` | `bootstrapInfo(ctx, ag)`：等 `ag.Ready()`、`client.Call(OpHosts)`、`ag.Config().Defaults.AuditLog` | 改成「连上之后拉一次 `hosts` + `config_get`」；`auditPath` 删（改 `audit_query`） |
| `app_hosts.go:29` | `<-ag.Ready()` | 删 |
| `auto.go:81`/`:187`、`:181`、`:95`/`:211`/`:213` | `RunAuto` 内部 `agent.Open` / `agent.CreateVault` / `ag.Serve` / `ag.Ready` | **保留在 `auto.go`（它本身就是 `agent --auto` 那个 server 进程的 GUI 外壳）**，但 `gui` 主窗口不再调用它。⚠️ 注意：`RunAuto` 属于「自启 server」这条线（§5.3），`gui-plan` 里不改它；`auto.go:373` 的 `attach`（`u.attach`）按 §4.4 换成 `subscribe(approvals)` + `approval_list` + `decide` |

`agent.Prompter`（`auto.go:74`）与 `agent.CreateVault`（`auto.go:181`）是 server 进程自己的事，不动。

### 1.7 brief 点名但 gui 里没有的

- `ConfigCopy`：gui 非测试代码 0 处（全仓只在 `internal/agent/agent.go:164` 定义）。
- `SetConfig`：不存在这个名字（对应的是 `UpdateConfig`）。
- `OpenShell`：gui 0 处；它在 `internal/agent/session.go:17` 被 `OpenSession` 调；gui 只调 `OpenSession`。
  （`internal/gui/xferdeps.go:278` 有句注释提到 OpenShell，不是调用。）

### 1.8 `agentRef()` — 31 处，访问器本身删

`terminal.go:252` 的 `agentRef()` 返回 `*agent.Agent`。改完后 `a.ag` 字段（`app.go:285`）删掉，换成
`a.srv *serverClient`（本地/远程统一）。所有 `ag == nil` 的守卫（如 `aipanel.go:590`、`ai_context.go:35`、
`cluster.go:194`、`connectauth.go:202`、`editor.go:323/352/417/489`、`forward.go:485/548`、`groups.go:112/144/318`、
`hostkey.go:181`、`policy.go:45/97`、`quick.go:180/231/273`、`servers.go:240/783`、`servers_ai.go:81`、
`sessions.go:53/73`、`terminal.go:130`）改成「连接未就绪」守卫。
⚠️ 文案：这些守卫今天的文案是 `agent 未就绪`（如 `terminal.go:131`、`editor.go:419`、`files.go:206`、
`policy.go:47`），**视觉不许改** → 改后的连接守卫建议保留同一句文案，或只在明确要改时统一改（需用户点头）。

### 1.9 类型层耦合（改 `tb.shell` 会连带改）

`internal/gui` 直接引用 `internal/agent` 的导出类型 7 个：

| 类型 | gui 引用点（非测试） | 切走之后 |
|---|---|---|
| `agent.Agent` | `app.go:285`, `:807`, `app_hosts.go:27`, `auto.go:138`, `terminal.go:252` | 删（除 `auto.go` 的 server 外壳） |
| `agent.Session`（= `daemon.Shell`） | `terminal.go:55`（`tb.shell`） | 换成 `gui` 自己的 `sessionShell` 接口（§4.1） |
| `agent.FileEntry` | `filecolor.go:42/86/108/125`, `files.go:34/60/128/134/154/249/270/286/303/306`, `files_panel.go:435/699/700/717/718/756/769`, `localfs.go:16/21/27/62` | 自带 `fsEntry` 模型（与 `proto.FSFile` 对齐），`filecolor`/`files_panel` 只换类型名 |
| `agent.Files` | `files.go:154`, `queue.go:33` | 换成 `fsClient` 接口（§4.3） |
| `agent.Forward` | `forward.go:40/55/75/80/87/…`（20+ 处） | 换成 `proto.ForwardInfo`（`forward_list` 已经回它） |
| `agent.Transfer` | `queue.go:180`, `app_hosts.go:527` | 换成 `proto` 的传输参数（或 op 参数） |
| `agent.ForwardLocal/Remote/Dynamic` 常量 | `forward.go:80/87/272/274/357/364/371/382/384/393/400/407/420/427/570/720/791/793/795` | 换成本地常量（值一样：`local|remote|dynamic`） |

> 这一步不是「行为」而是「类型搬家」：**建议**在 `internal/gui` 里建 `fsclient.go` / `sessionclient.go` /
> `serverclient.go` 三个文件放新类型，页面文件只改类型与调用，不改视图代码 —— 这样最容易守住视觉约束。

### 1.10 顺带：`client.Call` — 9 处（同属「本机进程内」耦合，brief 没列但必须一起改）

`client.Call(ctx, a.opts.Endpoint, req)` 走 `ipc.RoundTrip` → legacy 一次性 JSON，**只允许本地 unix/pipe**
（`wire.LegacyAllowed`）。9 处全部写死 `a.opts.Endpoint`，即「只跟本机内嵌服务端说话」：

| 文件:行 | 用途 |
|---|---|
| `app_hosts.go:35` | `bootstrapInfo` 拉 `hosts` |
| `app_hosts.go:481` | 批量执行的单主机调用 |
| `cluster.go:398` | 集群成员健康读（`clusterFetch` 的默认实现，`app.go:191`） |
| `cluster.go:1027` | `clusterRunProd` 的 transport（`cluster.Run` 的 `call`） |
| `containers.go:498`、`:1352` | 容器列表 / 操作 |
| `editor.go:522` | 刷新主机列表（`refreshHosts`） |
| `forward.go:170` | 转发列表 / 探测 |
| `script.go:220` | `opsCall`（脚本/检查/事实/runbook 执行，`script.go:216`） |

替代：全部改成**当前服务端连接的 mux 请求**（`sess.Do(ctx, req)`）；本地 = 本地 mux 会话，远程 = `remoteConn`
的会话。⚠️ 行为会变：这些页面**今天只能作用于内嵌服务端**，改完之后它们跟着「当前服务端」走（这正是
「一套协议」的目的，但确实是一处可见变化，且必须在 §6 的批次里和「切换服务端」一起验收）。

### 1.11 顺带：Copilot 进程内引擎 — `a.aiEng` 34 处 / 9 文件

`ai.NewEngineWithMCP(…, a.opts.Endpoint, a.approveMCPTool)` 在 `app.go:692` 和 `settings_ai.go:608` 建引擎，
引擎的工具用 `client.Call(ep)`（`internal/ai/gate.go:61`）→ 同样是 legacy 本地路。服务端已有 `copilot_send`
（`internal/daemon/copilot.go:191`，一轮一次响应，非流式）。替代：GUI 侧删引擎，`aipanel` 改调 `copilot_send`。
引用点：`ai_context.go`(2) `ai_export.go`(3) `ai_termcmd.go`(1) `aipanel.go`(4) `aisessions.go`(6) `app.go`(5)
`pages.go`(1) `settings_ai.go`(7) `views.go`(1)。
⚠️ 行为会变：**Copilot 不再流式**（一整个回答一次到）；上下文/工具回调（`a.registerAITools()`、`a.aiContextText`、
`a.approveMCPTool`）都在客户端，服务端 Copilot 看不到 —— 这些要重新决定（见 §7、§8.2 G7）。

---

## 2. 本机文件 / 路径访问（17 项）

分类：**留**＝客户端纯 UI 状态（留在 GUI 进程）；**换**＝改成服务端 op；**删**＝不再需要。

| # | 位置（文件:行） | 现在读写什么 | 归类 | 替代 / 备注 |
|---:|---|---|---|---|
| 1 | `app.go:355-357`、`aisessions.go:105-294`（`List`/`Save`/`Delete`/`Load`，`index.json` + `<id>.json`） | `~/.hufu-ssh/ai-sessions/` | **换** | `ai_session_list` / `ai_session_read` / `ai_session_delete`（opcap 已有名字，daemon 无 handler）+ `ai_session_save`（srv-ops）；⚠️ 已有数据要**迁移**（§7） |
| 2 | `geometry.go:76`（`statePath`）、`:106`（`loadWindowState`）、`:142`（`saveWindowState`）；`app.go:353`、`app.go:391/429-440` 的 `saveGeometry` | `gui.json`（`filepath.Join(dir(vaultPath), "gui.json")`）：窗口尺寸/位置/主题/语言/`recent`/更新开关/监控折叠 | **留** | 纯客户端 UI 状态。注意它今天挂在 `vaultPath` 旁边（`statePath`）—— vault 搬到服务端进程后本文件的定位要重新说清（建议仍按 vault 路径，或 `appdir.Dir()`） |
| 3 | `servers_store.go:57-72`（`pairing.LoadServers(appdir.Dir())`）、`pairing.ServersPath`、`device.key` | `servers.json`（已配对服务端清单）+ 本机设备私钥 | **留** | 客户端的「我配对过谁 / 我是哪台设备」，绝不搬服务端 |
| 4 | `ops_bench.go:147`（`opsStatusPath`）、`:155`（`loadOpsStatusFile`）、`:183`（`saveOpsStatusFile`） | `ops-status.json`（v3：主机结论 / 场景运行 / 检查历史） | **换** | `ops_status_get` / `ops_status_save`（srv-ops）；⚠️ v1/v2/v3 历史要**迁移**（`ops_bench.go:139-146` 有 `migrateHistory`） |
| 5 | `ops_bench.go:1083`（`opsExportDir`）、`:1109`（`opsWriteExport`）；`script.go:587-620`（导出报告 / 快照） | `~/.hufu-ssh/exports/<host>` | **换** | 内容由服务端生成（`script_export` 已有 opcap 名字），落盘二选一：服务端 exports 目录（`write_string`？需 srv-ops 明确）**或**客户端 `SaveDialog` 选路径后本机写（更像桌面软件）。⚠️ 要定，否则远程服务端下会写到服务端机器上 |
| 6 | `completer.go:18-35`（`completeStore` → `completer.Open(filepath.Join(dir,"complete"))`）、`app.go:211-213` | `~/.hufu-ssh/complete/`（命令补全历史/缩写） | **换** | `completer_abbr_add` / `completer_abbr_delete` / `completer_prefs` / `completer_clear_host`。
**冲突要处理**：opcap 现在把这 4 个 + `settings_get/set` 标成 `local`（`opcap.go:224-225`，含义是「客户端自答、不过网」）。若改由服务端实现，opcap 的 `local` 标记与 `muxGate` 的路由必须一起改（srv-ops 的活）。 |
| 7 | `ops.go:186-208`（`checks.ListPacks/ListProfiles/LoadPack/LoadProfile` + `runbook.List`）、`ops.go:372`（`runbook.LoadByName`）、`ops.go:849`（`runbook.Save`）、`ops.go:1249`（`runbook.Save` / `checks.SavePack`）、`ops.go:1299`（`runbook.LoadByName`）、`cluster.go:893`（`runbook.List`）、`script.go:319`（`runbook.LoadByName`） | 内置包/流程（二进制内嵌）+ 用户目录 `~/.hufu-ssh/runbooks/<id>.json` | **换** | `script_list` / `script_show` / `script_save` / `script_delete` / `script_import` / `script_export`（opcap 名字齐了，daemon 无 handler）。⚠️ `ops.go` 的「已保存到 ~/.hufu-ssh/runbooks/...」文案在 `lang_ops_runbook.go:32`，视觉不许改 → 服务端路径语义要跟文案一致（含 `~` 的显示） |
| 8 | `crash.go:42`（`crashLogPath`）、`:54`（`RecordCrash`）、`:88`（`EnableFatalCrashOutput`）、`:146-163`（启动时读 `crash.log` 判上次崩溃）；`main.go` 调 `gui.EnableFatalCrashOutput` | `~/.hufu-ssh/crash.log`（回退 `$TMPDIR`） | **留** | 这是 GUI 进程自己的崩溃日志，与凭据无关。`app.go:99` 的 `crashAtStart` 横幅也留 |
| 9 | `updates.go:86-94`（`update.Download(ctx, &rel, filepath.Join(dir,"update"))`、`os.Remove`）、`app.go:395`（`update.CleanupOld()`） | `~/.hufu-ssh/update/` | **留** | 桌面端自己更新自己；wasm 下没有（`ClientEnv` 给空实现） |
| 10 | `app_hosts.go:37-40`（`Defaults.AuditLog` 或 `appdir.AuditLogPath()`）、`audit.go:107`（`readAudit`）/`:113`（`readAuditAll`）、`app.go:1046-1051`（`auditLoop` 每 1.5s 读 tail）、`activity.go:148-173`（全量读 + 导出写文件） | 审计日志文件（tail 读 + 全量读 + 导出） | **换** | `audit_query`（已实现，返回一页 `AuditPage`）+ `audit` 订阅主题（`wire.TopicAudit`）。`audit.go` 的 `WriteJSONL/WriteCSV`（`:121-141`）保留在客户端（格式化服务端给的数据）；导出落盘走 `SaveDialog`。
⚠️ 行为会变：`activity.go:49` 显示的那行「审计日志路径」今天读的是本地文件路径 —— 服务端化后要么显示服务端返回的路径，要么删掉这行（**删行=视觉变化**，需用户点头，见 §7） |
| 11 | `completer_history.go:95-118`（`readLocalShellHistory` → `$HISTFILE`、`~/.bash_history`、`~/.zsh_history`） | 本机 shell 历史 | **留** | 只喂本地 shell tab 的补全（远程 tab 的历史走 SFTP 分支 `completer_history.go:80-90`，那是会话侧，见 §4.3 的 fs_* 替代） |
| 12 | `settings_ai.go:406`（`os.ReadFile`）、`:426-430`（`MkdirAll`+`WriteFile`） | AI 长期记忆文件（默认 `~/.hufu-ssh/ai-memory.md`，路径来自 `ai.memory.path`） | **换** | 记忆由服务端副本/模型读，客户端不该直接写服务端机器的文件 → 建议 `config_get` 带 `ai.memory`（含内容或 `write_string` 类 op 写回）。**未就绪**（G4） |
| 13 | `sessions.go:80`（`sshconfig.Load(sshconfig.DefaultPath())`） | `~/.ssh/config` | **换（或留）** | 本地 IPC（同机）下客户端读没问题；远程服务端下应读**服务端**的 `~/.ssh/config` → 建议 `config_edit` 新动作 `host_import_sshconfig`。**未就绪**（G5） |
| 14 | `app.go:1068-1071`（`fileExists`）、`app.go:1074`（`needsBootstrap`）、`app.go:348` | 判断 vault 文件是否存在（决定显示「创建 vault」还是「解锁」） | **删/换** | vault 在服务端。改看 hello 的 `Unlocked`（`wire.ServerInfo.Unlocked`）+ `unlock` op 的 `ErrUnlockRequired`/失败码；「首次要创建」的提示来源要重新定（G6） |
| 15 | `localfs.go:16-59`（`localList`/`localMkdir`/`localRename`/`localRemove`/`localHome`）、`files.go:649`（`isLocalDir`）、`files.go:306`（`localList`） | 文件面板「本地」一侧 + 本地 tab 的 xup/xdn 侧 | **留** | 这是**客户端机器**的文件，永远留在客户端（`ClientEnv`）。⚠️ 远程服务端下的语义已在 §1.10/§7 说 |
| 16 | 文件对话框与选路径后的本机写：`activity.go:150,173`、`ai_export.go:33,48`、`app_health.go:614,623`、`cluster.go:811,820,1195,1204`、`app_hosts.go:377`、`settings_mcp.go:289,296,353,361`、`xferdeps.go:121,133`、`editor.go:177` | `mygo.Dialog.Open/Save` 选本机路径 + 本机写文件（导出报告/配置/健康快照/密钥选取） | **留** | 桌面能力（`ClientEnv`）。内容来源改服务端 op |
| 17 | `containers_images.go:256,287`（`filepath.Base(local)` + `os.Stat(local)`，镜像 build 上下文） | 本机 build 上下文路径校验 | **换（依赖）** | 今天 in-process 所以「本地 = 服务端同机」。远程服务端下 build 上下文要在服务端 → 与 `upload_dir` 语义绑定（srv-ops）。**未就绪** |

> 补充：`app.go:355`、`servers_store.go:59`、`completer.go:23`、`crash.go:43`、`ops_bench.go:148`、`:1084`、
> `updates.go:86` 都是 `appdir.Dir()`；`appdir` 本身留在客户端（`gui.json`、`servers.json`、`crash.log`、`update/` 还要它）。

---

## 3. 本机能力 → `ClientEnv` 接口切分建议

目标：GUI 里「只有人类这台机器才做得到、与凭据无关」的事情收进一个接口，桌面实现上面向 `mygo`/`os`，
wasm 实现返回不可用（`available_js.go` 已经给了 `guiAvailable() bool` 的先例）。

```go
// ClientEnv 是窗口里“必须留在人类这台机器上”的全部能力。它绝不上网，也绝不碰凭据。
// App 持有一个 a.env ClientEnv（默认 desktopEnv{}，测试/浏览器注入自己的）。
type ClientEnv interface {
	// --- 窗口与外观（gui.json / 系统剪贴板 / 系统对话框）---
	LoadWindowState(path string) windowState      // geometry.go:106
	SaveWindowState(path string, st windowState) error // geometry.go:142
	Clipboard(text string)                         // app.go:349-351（mygo.Clipboard）
	SaveDialog(o SaveDialogOptions) (string, error)     // activity.go:150, ai_export.go:33, app_health.go:614,
	                                                   // cluster.go:811/1195, app_hosts.go:377,
	                                                   // settings_mcp.go:353, xferdeps.go:121
	OpenDialog(o OpenDialogOptions) ([]string, error)   // editor.go:177, settings_mcp.go:289, xferdeps.go:133
	MessageDialog(o MessageDialogOptions) (int, error)  // ai_mcp.go:17, ai_terminal.go:161/698

	// --- 本机 shell（本地 tab）---
	DetectShells() []localshell.Shell              // localshell.Detect / Default（terminal shell 选择）
	StartLocalShell(sh localshell.Shell, cols, rows int) (LocalShell, error)
	                                               // termcmd_local.go:14 startLocalShell
	                                               // -> localshell.Start(PtyOptions)
	LocalShellHistory() map[string][]byte          // completer_history.go:95（只本地 tab 用）

	// --- 本机文件（文件面板「本地」侧、本地 tab 的 xup/xdn、build 上下文）---
	Home() (string, error)                         // localfs.go:42
	ListLocal(dir string) ([]LocalEntry, error)    // localfs.go:16（返回 proto 对齐的条目）
	StatLocal(p string) (os.FileInfo, error)       // files.go:649, app_hosts.go:524,
	                                               // containers_images.go:287
	MkdirLocal / RenameLocal / RemoveLocal         // localfs.go:51-59
	LocalRemote(tb *terminalTab) xfer.Remote       // xferdeps_local.go:32 localRemote + pathmap

	// --- 本机进程自身 ---
	CrashLogPath() string                          // crash.go:42/82
	RecordCrash(where string, r any, stack []byte) string // crash.go:54
	CheckForUpdate(ctx context.Context) (*update.Release, error) // updates.go
	InstallUpdate(ctx context.Context, rel *update.Release) error
	CleanupOldUpdate()                             // app.go:395
	AppDir() (string, error)                       // appdir.Dir（gui.json / servers.json / crash.log / update/）
}
```

切分要点与取舍：

1. **`localshell`（探测 + pty）**：`terminal.go:679-700` 之外，真正的入口是 `termcmd_local.go:14`
   （`startLocalShell` 变量，测试替换它）。探测在 `terminal shell 选择` 里（`localshell.Detect/Default`）。
   归 `ClientEnv` 后：`App` 不再直接 import `internal/localshell`（`terminal.go:17`、`app.go:33` 可去掉）。
   wasm 实现：`StartLocalShell` 返回 `errors.ErrUnsupported`（与 `internal/onagent/spawn_js.go` 同一风格）。
2. **`localfs.go`**：`localList` 返回的是 `agent.FileEntry`（§1.9），接口里改成 gui 自己的 `LocalEntry`
   （或直接 `proto.FSFile`）以去掉 `internal/agent` 依赖。
3. **`xferdeps_local.go`**：`localRemote()` 与 `mapPath`（`localshell.Shell.LocalPath`）都在客户端；
   `xferDeps.Remote()`（`xferdeps.go:38`）的远程分支（`:43-50`，`tb.shell.SFTP()`）走服务端（§4.3）。
   所以一次切分把「本地 tab」与「远程 tab」的 xfer 拆到两边，**这是 §4.3 的前置**。
4. **文件选择对话框**：现在全是直接调 `mygo.Dialog.*`（8 个文件 13 处），归 `ClientEnv` 后可以注入假实现，
   顺带把 `app_hosts.go:82 saveBatchFn`、`app_health.go:640`、`cluster.go:742/791` 这些「测不了对话框」的
   测试缝统一掉（不改视觉）。
5. **`update` / `crash`**：桌面进程自己的事，归 `ClientEnv`。浏览器里分别是空实现 + 写到内存/控制台。
6. `appdir.Dir()` 仍由 `ClientEnv` 暴露，因为 `geometry.go`、`servers_store.go`、`completer.go`、`crash.go`、
   `ops_bench.go`、`updates.go` 都在用它；其中只有 `completer.go`、`ops_bench.go` 会随 §2 搬走，剩下 4 个留在客户端。
7. **不要把「解 vault / 拿主密码」放进 `ClientEnv`**：本地解锁改走 `unlock` op（srv-ops 的「本地 unlock 放行」）。

---

## 4. 会话与审批

### 4.1 `terminal.go:138 ag.OpenSession` → `session_open` + 适配器

**现状**：`dialPane`（`terminal.go:128`）在 goroutine 里 `ag.OpenSession(ctx, host, 80, 24)`，返回 `*agent.Session`
（= `*daemon.Shell`，`internal/daemon/shell.go`），交给 `terminal.Options{Conn: shell}`（`terminal.go:162`）。
mygo 的 `Options.Conn` 是 `io.ReadWriteCloser`，并按方法断言可选能力
（`$(go env GOMODCACHE)/github.com/egoist/mygo@v0.11.1/plugins/terminal/terminal.go:105/97/102`）：
`Resize(cols, rows int) error`、`UseTheme(*terminal.Theme) error`。

**适配器签名**（新文件建议 `internal/gui/sessionclient.go`）：

```go
// sessionShell 把一条 mux 会话包成 mygo 终端要的 Conn。
type sessionShell struct {
	sess   *ipc.MuxSession
	id     string                       // session_open 回的 session id
	out    <-chan ipc.StreamChunk        // OpenStream(id) 的通道
	off    func()                        // 注销 stream
	buf    []byte                        // Read 的半包缓冲
	closed atomic.Bool
	reason string                        // session.closed 的 reason
	writeMu sync.Mutex
}

func (s *sessionShell) Read(p []byte) (int, error)         // session.out → base64 解码 → 字节；session.closed → io.EOF
func (s *sessionShell) Write(p []byte) (int, error)        // session_input {session, data}
func (s *sessionShell) Close() error                       // session_close + off()
func (s *sessionShell) Resize(cols, rows int) error         // session_resize
func (s *sessionShell) UseTheme(*terminal.Theme) error      // 直接 return nil（颜色是客户端的事）
```

**开一条会话的顺序（有坑，照做）**：

1. `sess.Do(ctx, proto.Request{Op:"session_open", Host: alias})` —— 参数在 raw 行里：
   `{"op":"session_open","host":…,"cols":80,"rows":24}`（`internal/daemon/sessions.go:414-440`）。
   回 `{session, writer:true}`；此时**这条连接是写租约持有者，但还不是读者**（`internal/daemon/sessions.go:431` 建的
   `outs` 是空 map）。
2. `ch, off := sess.OpenStream(sessionID)` —— 流的 key 是**会话 id**（`internal/daemon/sessions.go:182`
   `outFrame(se.id, …)`；`internal/ipc/mux.go:244-262` 按 `frame.Stream.Sub` 投递）。
3. `sess.Do(ctx, {Op:"attach_session", session: id, since_seq: 0})` —— 注册读者**并回放环形缓冲**
   （`internal/daemon/sessions.go:442-453`）。**不做第 3 步会丢掉 shell 的第一屏（MOTD/banner）**。
4. 返回 `{seq_from, truncated, writer}`；`truncated`（`internal/daemon/sessions.go:452`）表示回放起点比 `since_seq` 晚。
5. 通道里的 `StreamChunk`：
   - `chunk.Stream == wire.StreamSessionOut`（`"session.out"`）→ `chunk.Data` 是 base64 的 JSON 字符串
     （`internal/daemon/sessions.go:182`），解码成字节给 `Read`。`chunk.Gap != 0` 表示上游因读得慢丢了块
     （`mux.go:270-276`）→ ⚠️ 屏幕会有缺口；处理：`attach_session{since_seq: chunk.Seq - 已收字节}`
     重放补齐，或直接容忍（记一条日志）。
   - `chunk.Stream == wire.StreamSessionClosed`（`"session.closed"`，`chunk.Reason` = `exited`|`killed`）
     → `Read` 返回 `io.EOF`；`reason` 留给失败页/日志。
6. `Write` → `session_input`（`internal/daemon/sessions.go:455-472`）。**注意**：① 需要写租约（不持有会拿
   `codeNotWriter`）；② 数据是 JSON 字符串（`data`），非 UTF-8 字节会被 Go 的 JSON 编码替换成 U+FFFD ——
   键盘输入与 UTF-8 文本没问题，**二进制粘贴**不行（今天 `daemon.Shell.Write` 是裸字节）。这条不算阻塞，但要写进注释。
7. `Resize` → `session_resize`（`internal/daemon/sessions.go:473-487`）。`wireCommands` 的挂钩在 `termcmd.go:246-252`：
   `if r, ok := shell.(interface{ Resize(cols, rows int) error })` —— 适配器实现它就会被接上，**不用改 termcmd.go**。
8. `Close` → `session_close`（`internal/daemon/sessions.go:513-531`，会 `finish("killed")` 并写一条审计行）。
   今天 `releasePane`（`terminal.go:304-307`）调的 `tb.shell.Close()` 语义一样。
9. `UseTheme` 直接 `return nil`：mygo 会把视图主题推给 Conn（`terminal.go:102-104`），客户端侧无需转发。

失败与错误码（替换 `terminal.go:139-155`）：见 §4.2。

**`tb.shell` 的其它 4 个消费者**（`tb.shell` 类型从 `*agent.Session` 换成上面的接口/结构体时一并改）：

| 位置 | 现在 | 替代 |
|---|---|---|
| `app_health.go:50` `tb.shell.HealthInterval()`、`:90` `HealthSnapshot()`、`:105` `SampleHealthNow()` | 读服务端会话里的采样器内存快照 | `health` op（已实现）定时拉；`SampleHealthNow` → `sample` op（已实现）。**采样间隔**今天来自会话（`HealthInterval()`），改由 `config_get` 的 `monitor.*` 或固定值 |
| `monitor_history.go:28/50/62` `MonitorHistory(...)`、`PurgeMonitor(...)` | 会话上的监控历史 | `monitor_history` / `monitor_purge`（都已实现） |
| `termcmd.go:248` | resize 回退到 `tb.shell` | 适配器本身就是 `shell`，回退可直接删 |
| `xferdeps.go:46` `tb.shell.SFTP()` | 终端里 `xup`/`xdn` 的远端通道 | 见 §4.3（**缺口**） |

### 4.2 `terminal.go:145-155` 的 hostkey 类型分支 → 错误码

**现状**：`errors.As(err, &daemon.UnknownHostKeyError)` → `a.promptHostKey(tb, unk)`（`hostkey.go:29`），
`errors.As(err, &daemon.HostKeyMismatchError)` → `a.promptHostKeyChange(tb, mm)`（`hostkey.go:43`）。
两个窗口要的东西：
- 首次见面（`UnknownHostKeyError`）：`Host`、`Fingerprint`（`internal/daemon/ssh.go:412-418`）；
- 密钥变化（`HostKeyMismatchError`）：`Host`、`Got`、`Want`（`errors.go:50-57`）。

**服务端现状（缺口）**：
1. `internal/daemon/errors.go:23-43` 的 `codeOf` 把 `UnknownHostKeyError` 与 `HostKeyMismatchError` **都**映射成
   `proto.ErrHostKey`（`"host_key_mismatch"`）；`ErrUnknownHost`（`"unknown_host"`，`proto.go:181`）是
   「主机不在目录里」的意思（`shell.go:45`）。→ **需要服务端把「首次见面的密钥」与「不在目录」分开**：
   建议 `unknown_host_key`（或复用 `unknown_host` 但必须与「主机不存在」区分，否则 GUI 会弹错窗口）。
2. `proto.Error` 只有 `{Code, Message, Host}`（`proto.go:211-217`），**没有指纹字段** → GUI 拿不到
   `Fingerprint/Got/Want` 来画窗口。→ **需要给 wire 错误加结构化载荷**（例如 `proto.Error.HostKey *HostKeyInfo
   {Host, Fingerprint, Got, Want}`），或把指纹放进 `Message`（不推荐：文案会进窗口，`hostkey.go` 是直接显示
   指纹框的）。

**客户端的改法**（等上面两条就绪）：
```go
switch codeOfResp(resp) {           // resp.Error.Code
case proto.ErrHostKey:              // 密钥变化：Got/Want
    a.promptHostKeyChange(tb, &daemon.HostKeyMismatchError{...}) // 或换成本地 struct
case "unknown_host_key":            // 首次见面：Fingerprint
    a.promptHostKey(tb, ...)
}
```
`hostkey.go` 的 `hostKeyRequest`（`:14-22`）现在字段类型是 `*daemon.UnknownHostKeyError` /
`*daemon.HostKeyMismatchError` → 换成 gui 自己的两个小 struct，视图代码（`hostkey.go:60-175`）不动。
同一套映射也要用在 `editor.go:378/391`（测试连接）与 `connectfail.go:26-33`（`codeOfErr`）。

### 4.3 `OpenFiles` / 文件面板 / 传输（§1.5 的两个 `OpenFiles`）

**现状**：`files.go:215` 打开一个 `*agent.Files`（SFTP 通道）持有在 `fp.files`；`queue.go:33` 的
`transferJob.files` 也是它；`agent.Files` 有 `Home/List/Mkdir/Rename/Remove/Upload/Download/UploadDir/
DownloadDir/Close`（`internal/daemon/files.go`）。

**替代**（op 都有，见 opcap）：
- `Home()` → `fs_stat{path:"."}` 或 `fs_list{path:"."}` 的 home；`List` → `fs_list`；`Mkdir` → `fs_mkdir`；
  `Rename` → `fs_rename`；`Remove` → `fs_rm`。
- `Upload/Download/UploadDir/DownloadDir` → `upload` / `download` / `upload_dir` / `download_dir`（后两个
  srv-ops 未落地，`upload`/`download` 已实现但语义要注意，见下）。
- **无 SFTP 会话对象**：`fs_*` 不带 session 参数时挂在「最近活跃会话」上（`internal/daemon/sessions.go:402-406` 的
  `openSessionPTY`，内部就是 `s.OpenShell`），⚠️ 这是**行为差异**：今天文件面板新建一个 SFTP 连到 `tb.host`，现在依赖服务端的默认会话 ——
  若 `fs_*` 支持显式 `host` 参数就用它（需 srv-ops 确认）。

**两个缺口（§8.2 G8）**：
1. **传输进度**：`queue.go:160-176` 的 `progress` 回调按字节更新进度条。`upload`/`download` 是一次请求
   一次响应（只有结尾的 `Bytes`），没有进度流 → 进度条要么只能显示「进行中」的假进度（**外观可保留、
   数值不再连续**），要么要求服务端在响应里发 `stream` 帧（要 srv-ops 加）。**这会影响进度条视觉**，
   必须先在板上定。
2. **`xup`/`xdn`（终端内命令）的 `xfer.Remote`**：`xfer.Remote`（`internal/xfer/remote.go:39-57`）要 14 个
   方法，其中 `Open`/`Create` 是**字节流**（`io.ReadCloser`/`io.WriteCloser`）。mux 上没有「按路径读写字节流」
   的 op（`upload`/`download` 走路径）。→ 要么 srv-ops 加字节流 op，要么 `xup`/`xdn` 只在本机 IPC
   （同机，路径语义成立）下可用、远程服务端下用文件面板的 `upload`/`download`。
   `xferDeps.Remote()` 本地分支（`xferdeps.go:40`）已由 `ClientEnv` 接管（§3）。

### 4.4 审批：`app.go:852` / `auto.go:380` 的 `attach` → `subscribe(approvals)` + `approval_list` + `decide`

**现状（本地内嵌服务端）**：
- `app.go:845-864` `attach(ctx)`：`json.NewEncoder(conn).Encode(proto.Request{Op: proto.OpAttach, Source: gui})`
  → 拿 ack → `go a.readEvents(conn, dec)`（`:866-887`）→ `EventApprovalRequest` / `EventApprovalClosed`。
- `app.go:890-899` `sendOn(conn)` 写回 `proto.Decision`；`a.decider`（`app.go:316`, `:658`, `:989`）。
- `auto.go:373-391` `autoUI.attach`：`OpAttach` + `Role: agent`（`auto.go:380`），`readEvents`（`:393`），
  `decide`（`:432-454`）写 `proto.Decision{Op: OpDecide, …}`。
- `approval_list`、`decide` 在 mux 上已经实现（`internal/daemon/net.go:297`、`:320`），`subscribe(approvals)` 也实现
  （`internal/daemon/events.go:249`，主题权能 `opcap.go:288` `approvals → capApprove`）。
- **现成的模板就在 gui 里**：`remoteconn.go:155-186 subscribeApprovals`（`remoteSubscribe` + `drain` +
  `approval_list` 补拉）+ `:291-318 Owns/Answer`。本地照抄即可。

**改法**：
1. 删 `app.go:845-899`（`attach`/`readEvents`/`sendOn`）与 `a.uiConn`/`a.decider`（`app.go:314-316`, `:654-661`,
   `:742-747`, `:986-994`）。
2. 本地连接与远程共用 `serverConn` 的两个方法：`SubscribeApprovals(ctx, a)` / `Answer(id, allow)`；
   `a.decide`（`app.go:968-996`）已经按 `owner` 找连接（`:972-985`），本地那半直接落到 `localConn` 的
   `approvalAnswerer` 实现上（**`decide` 的主干不用改**）。
3. `decide` 现在用 `proto.Decision{Op: proto.OpDecide}`（legacy 形状）；mux 上的 `decide` 请求体是
   `{"approval":"<id>","allow":bool}`（`internal/daemon/net.go:321-332`）→ 新实现发
   `Do(ctx, proto.Request{Op:"decide", Args: ...})` 或 raw 行 `{op:"decide", approval:id, allow:bool}`。
   `Args` 字段类型要看 `proto.Request.Args` 的 JSON 形态（`proto.Request` 有 `Args json.RawMessage`，见
   `internal/daemon/copilot.go:175` 的用法）。
4. `auto.go:373-454` 同样改：`autoUI.attach` → 用 `ipc.DialMux` 到自己的 endpoint（它就在 server 进程里，
   也可以直接调 hub —— 但为了「一套协议」建议也走 mux，这样两条前端路径只有一份代码）。
5. `denyAllPending()`（`approval.go:89`）在锁屏/退出时用：改成本地连接上逐条 `decide(false)`（或直接关连接，
   服务端 `vault_lock` 会关掉挂起审批，`internal/daemon/vault.go:36`）。
6. ⚠️ `pendingOwner` / `ownerOfApproval`（`app.go:906-955`）这套「审批归属哪个服务端」的机制**保留**，
   `localServerID`（`servers_store.go:30`）继续用。

### 4.5 `app.go:776-783` `takeOverEndpoint` / `OpLock` → 删

`app.go:776-801`：`takeOverEndpoint` 向同一端点发 `proto.OpLock`（`proto.go:19`，proto 2 已移除，
`opcap.IsRemoved("lock")` 为真）然后等端点空出来。

**删掉**理由（三条）：
1. GUI 不再持有端点（`agent.Open`/`Serve` 全删，§1.6）→ 没有「我来接管端点」这件事。
2. `lock` 在 proto 2 已移除（`opcap.go:110-120` 的 `Removed`，`internal/daemon/caps.go:21`）→ 发出去也是被拒。
3. 锁语义改成 `vault_lock`（`internal/daemon/net.go:305-310`；`remoteconn.go:377 LockVault`）：
   **`vault_lock` 只锁 vault，不关进程、不关监听**（`internal/daemon/vault.go:36`），所以远端/本地的「锁定」都由
   `vault_lock` op 表达。`app.go:711-767 lock()` 里 `go ag.Lock()`（`:737`）换成
   `Do(vault_lock)`；`agentStoppedScreen` 的文案（`app.go:838`「agent 已停止（空闲锁定，或已被另一个窗口接管），
   请重新解锁」）**属于文案，视觉不许改** → 保留原文案（虽然「被另一个窗口接管」不再发生，改文案需用户点头）。

---

## 5. 三种连接方式（用户硬约束 #1）与接入点

三者的共同终点：一个 `*ipc.MuxSession`（`ipc.DialMux`），本地/远程只是 `ipc.Endpoint` 不同
（`ipc.Endpoint{Network, Addr}`，`internal/ipc/ipc.go:20`；`ipc.FromAddr("tls://host:7443")` 解析 TLS，
`tls.go:134 DialMux` 内部按 `ep.Network` 走 `dialRetry`）。

### 5.1 远程（TLS）—— 已经做完，只当模板

| 接入点 | 位置 | 说明 |
|---|---|---|
| 注册表 | `servers_store.go:57-72 loadServers` | `pairing.LoadServers` → `serverEntry{Kind:"tls", conn: newRemoteConnFor(...)}`（`:523`） |
| 拨号 | `servers_store.go:174 connectRemote` / `:191 dialRemote` → `remoteconn.go:190 Connect` | `ipc.DialMux(ctx, ipc.FromAddr("tls://"+rc.addr))`，之后读 `sess.Info`（`Caps`/`Version`/`Unlocked`） |
| 审批 | `remoteconn.go:155 subscribeApprovals`、`:217 drain`、`:291 Owns`、`:300 Answer` | `subscribe(["approvals"])` + `approval_list` 补拉 |
| 锁/解锁 | `remoteconn.go:377 LockVault`（`vault_lock`）、`:407 Unlock`（`MuxSession.Unlock`，`ipc/tls.go:227`）、`app.go:432 remoteUnlock` | 已按 op 走 |
| 失败态 | `remoteconn.go:118 connStateFromDialError`、`:137 connStateFromHello`（2s/5s/15s 退避 `:205`） | 「未认证/离线/版本不匹配/vault 已锁」，与 `stateGuidance`（`connstate.go:83`）一致 |

**结论**：不必重写。

### 5.2 本地（本地 IPC mux）

**接哪**：`a.opts.Endpoint`（`app.go:43`，`gui.Run` 默认 `ipc.Default()`，`main.go:637`）。

| 现在 | 改后 | 接入点 |
|---|---|---|
| `app.go:570-707 unlock()`：`agent.Open` → `ag.Serve` → `waitServing` → `bootstrapInfo` → `attach` | `onagent.Ensure`（可选）→ `ipc.DialMux(a.opts.Endpoint)` → 读 `sess.Info` → `!Unlocked` 则显示解锁屏 → `sess.Unlock(passphrase)`（`ipc/tls.go:227`，发 `{op:"unlock", passphrase}`，服务端 `internal/daemon/net.go:338 handleUnlock`）→ `config_get`+`hosts` → `subscribe(["approvals"])`+`approval_list` | `app.go:570` 整个函数；`ipc/tls.go:134 DialMux` |
| `servers_store.go:43 localServerEntry()` 的 `placeholderConn{state: ConnConnected}`（`connstate.go:50`） | 换成真连接对象（与 `remoteConn` 同一 `serverConn` 接口：`State/Reason/Pending`）+ `approvalAnswerer` | `servers_store.go:43-50`、`connstate.go:26-44` |
| `app.go:845 attach` + `a.decider` | 删（§4.4） | — |
| `caps.go:49-70 serverCaps()`：`Kind=="local"` → `allCaps`（硬编码） | 改用 hello 的 `sess.Info.Device.Caps`（本地是 `kind=local` 七枚权能，`internal/daemon/net.go:55`） | `caps.go:49` |
| `app_hosts.go:35` 等 9 处 `client.Call(a.opts.Endpoint)` | 改走这个本地 session 的 `Do` | §1.10 |
| 解锁需要的「创建 vault」 | 见 §8.2 G6（今天 `auto.go:181 agent.CreateVault` 在 server 进程里） | — |

**关键事实**：本地 IPC 的 mux 路径已就绪（`internal/daemon/net.go:149 serveMux`，`device = kind=local`），
wire 成员已证明 `ipc.DialMux` 在 unix socket / Windows named pipe 上能 hello+请求（board #7/#14）。
**所以本地 = 换一个 endpoint 的 remoteConn**。

### 5.3 自启（本地端点没人应答时拉起 server）

**现有机制（`internal/onagent`，可直接用）**：

```go
// internal/onagent/onagent.go:51
func Ensure(ctx context.Context, o Options) error
type Options struct {
	VaultPath   string        // 哪个 vault（决定 spawn 锁文件，:174-186）
	Endpoint    ipc.Endpoint  // 要等的端点
	Logger      *log.Logger
	Timeout     time.Duration // 默认 5 分钟（等人类输主密码）
	NoAutostart bool          // 只探不打（HUFU_NO_AUTOSTART 同效）
}
```
行为：`running()` 探测（`:147-156`，400ms 拨一次）→ 若空，先 `waitListening(settleWait=400ms)` 等交接空窗
（`:40`, `:164-179`）→ `tryLock(spawnLockPath)` 保证只弹一个解锁窗（`:174-186`、`lock_unix.go`/`lock_windows.go`）
→ `spawnProc(o)` 拉起**同一个二进制** `hufu-ssh agent --auto`（`spawn_unix.go:17` / `spawn_windows.go:15`，
`agentArgs` 在 `onagent.go:258`，带 `HUFU_AGENT_CHILD=1`）→ `waitReady` 轮询（`:127-146`）直到端点有人应答
或超时（`ErrTimeout`）或 `ErrNoAutostart`。

被拉起的进程：`agent --auto` → `gui.RunAuto`（`main.go:690`、`auto.go:49`）→ `runAutoGUI`（`auto.go:101`）
→ `agent.Open`（`auto.go:187`，用**它自己的** mygo 窗口问主密码，`auto.go:247-281`）→ `ag.Serve`。

**GUI 侧接入点**：在 `unlock()`（`app.go:570`）里，`DialMux` 之前：

```go
err := onagent.Ensure(ctx, onagent.Options{VaultPath: a.opts.VaultPath, Endpoint: a.opts.Endpoint, Logger: …})
// 之后 DialMux；拿 ErrNoAutostart/ErrTimeout 走原来的错误提示路径（文案保留）
```

**必须处理的冲突（§8.2 G6）**：`agent --auto` 自己会弹「解锁/创建 vault」窗口（`auto.go:247-355`），而 GUI
也有解锁屏（`views.go`）→ **会出现两个解锁窗口**，而且「首次创建 vault」的动作在 server 侧（`agent.Open`
里 `unlock()` 会创建）。两条路可选，需在板上定：
- **A（推荐）**：给 `agent --auto` / `server embedded` 加 `--no-unlock`（或 `--locked`）：只监听、不碰 vault，
  `lockedRefuses`（`internal/daemon/net.go:117-130`）本来就支持「锁着也能服务」，客户端用 `unlock` op 解锁
  （需要 srv-ops 的「本地 unlock 放行」+ 一个 `vault_create` 或让 `unlock` 在 vault 不存在时以 `create:true` 建）。
  GUI 只显示自己的解锁屏，视觉不变。
- **B**：GUI 不自启；没有 server 就显示「没有服务端」的引导（`connstate.go:86` 的 `ConnNoServer` 文案已有）。
  但这会破坏「零配置双击即用」（`servers_store.go:29` / `:110` 的 invariant 1）。

**wasm / 浏览器**：`onagent.spawn_js.go` 直接报错（没有进程可拉）；浏览器前端由 `internal/webgate`
（`Handler{MuxPath:"/mux", …}`）连到**已经存在**的 server。GUI 代码里 `available_js.go` 已给 `guiAvailable()=false`。

---

## 6. 施工批次（互不重叠的文件清单 + 依赖 op）

原则：每批「文件不重叠、可单独编译通过、可单独评审」；批内先做依赖已就绪的。**批 0 是所有批的前置**。
（文件：都是 `internal/gui/…`，除非另注。）

### 批 0 — 连接层骨架（本地 mux 客户端，不改任何页面）
- 新增：`serverclient.go`（`serverConn` 扩展 + 共用 `subscribeApprovals/drain/approvalList`，从 `remoteconn.go` 抽出）、
  `localconn.go`（本地 `ipc.DialMux` 客户端，形状同 `remoteConn`）、`sessionclient.go`（§4.1 适配器）。
- 改：`remoteconn.go`（只抽公共部分，行为不变）、`connstate.go`、`servers_store.go`（`localServerEntry` 真连接）、
  `caps.go`（`Kind=="local"` 用 hello caps）、`app.go`（**仅** unlock/lock/attach 那几段：570-707、711-767、
  844-899、314-316；删 `takeOverEndpoint` 776-801、`waitServing` 807-819 的 agent 用法）。
- 依赖 op：`unlock`（已实现）、`vault_lock`（已实现）、`subscribe(approvals)`（已实现）、`approval_list`（已实现）、
  `decide`（已实现）、`hosts`（已实现）、**`config_get`（未就绪）**、**本地 unlock 放行（未就绪）**、
  `onagent.Ensure`（已就绪，可选）。
- 验收：本地内置服务端上能解锁 → 看到主机列表 → 审批弹窗能收/能答；`go test ./internal/gui` 现有测试要过
  （测试大量依赖 `readyApp()` 假 `a.ag`，见 §9 注）。

### 批 1 — 目录读模型（`Config()` 27 处）
- 文件：`aipanel.go`, `ai_context.go`, `ai_terminal.go`, `app.go`(仅 531/681), `app_hosts.go`(37), `cluster.go`(197),
  `completer.go`(128), `connectfail.go`(44), `editor.go`(63/328), `forward.go`(551), `policy.go`(65/103), `quick.go`(234),
  `servers.go`(243), `sessions.go`(56), `settings_ai.go`(27/455/592), `settings_mcp.go`(27/196/317/343/402)。
- 依赖 op：`config_get`（**未就绪**）、`config` 订阅主题（已实现，`wire.TopicConfig`）。
- 注意：`app.go:531` 在锁里读 → 改成读缓存的 `a.cfg`（不要发请求）。

### 批 2 — 目录写入（`UpdateConfig` 14 处）
- 文件：`connectauth.go`(221), `editor.go`(438/496), `groups.go`(118/150/334), `hostkey.go`(197),
  `policy.go`(50), `servers.go`(789), `servers_ai.go`(87), `sessions.go`(100), `settings_ai.go`(539),
  `settings_mcp.go`(172/183)。
- 依赖 op：`config_edit` + `host_delete/group_save/host_move_group`（已实现）、`ai_save/mcp_save/policy_save/
  policy_delete`（**未就绪**）、**G1（字面密码）、G2（host_key 字段）、G3（AI 开关字段）、G5（sshconfig 导入）**。
- 验收点：`if_rev` + `config_stale` 的重试路径；审计行/审批闸门（`config_edit` 本来就有）。
- ⚠️ 行为变化：并发编辑可能被拒；`config_edit` 带审批闸门时人工编辑也要过审批（见 §7）。

### 批 3 — 临时主机 5 op + host 测试 + 改主密码（8+2 处）
- 文件：`quick.go`(179-280), `editor.go`(351-405 测试连接), `hostkey.go`(180-230), `connectauth.go`(201-240),
  `passwd.go`(81-120), `promote.go`（读 `tb.temp` 的地方）。
- 依赖 op：5 个临时主机 op、`host_test`、`vault_passwd`（**全部未就绪**）、§4.2 的 hostkey 错误码/指纹字段（**未就绪**）。

### 批 4 — 会话（`terminal.go` + 会话相关的 4 个消费者）
- 文件：`terminal.go`, `app_health.go`, `monitor_history.go`, `termcmd.go`(仅 246-252 的 resize 回退),
  `termcmd_local.go`（只换 `ClientEnv` 钩子，若批 6 未做则保留 localshell 引用）, `connectfail.go`(18-35 `codeOfErr`)。
- 依赖 op：`session_open/attach_session/session_input/session_resize/session_lease/session_close`（**已实现**）、
  `health`/`sample`/`monitor_history`/`monitor_purge`（已实现）、§4.2 的 hostkey 错误码（**未就绪**）。
- ⚠️ 行为：会话变成服务端资源（可被 `attach_session` 重连、可被别的设备 `session_lease` 夺租约、连接断了 PTY 不死）。

### 批 5 — 文件面板 / 传输 / 转发 / 批量（`agent.Files`/`agent.Forward`/`agent.Transfer`）
- 文件：`files.go`, `files_panel.go`, `filecolor.go`, `queue.go`, `forward.go`, `app_hosts.go`(476-535 批量),
  `xferdeps.go`(38-50 远程分支), `localfs.go`（换成 `ClientEnv` 的本地入口）, `containers_images.go`(256-290)。
- 依赖 op：`fs_list/fs_stat/fs_mkdir/fs_rename/fs_rm`、`upload`/`download`、`forward_start/stop/list`（**已实现**）、
  `upload_dir`/`download_dir`（**未就绪**）、**G8（进度流 / xfer.Remote 字节流）**、`fs_*` 的显式 host 参数（**未就绪**）。

### 批 6 — `ClientEnv` 切分（本机能力）
- 新增：`clientenv.go`（接口）、`clientenv_desktop.go`（`//go:build !js`）、`clientenv_js.go`（`//go:build js`）。
- 改：`geometry.go`, `crash.go`, `updates.go`, `localfs.go`, `termcmd_local.go`, `completer_history.go`,
  `app.go`(349-351 剪贴板 / 395 更新清理), 以及 13 个对话框调用点（§2 第 16 项）。
- 依赖：无服务端 op。可在任何时间做（建议在批 1 之后做，这样批 4/5 落新代码时已用接口）。

### 批 7 — 本机状态搬服务端（4 个 store）
- 文件：`aisessions.go`（`newAISessionStore/List/Save/Delete/Load` → op）、`app.go`(355-357),
  `ops_bench.go`(147-201, 1083-1121), `script.go`(587-620), `ops.go`(186-208/372/849/1249/1299), `cluster.go`(893),
  `script.go`(319), `completer.go`, `settings_ai.go`(400-435 AI 记忆), `sessions.go`(80 `~/.ssh/config`), `audit.go`(105-114) +
  `activity.go`(148-173) + `app.go`(1040-1063 `auditLoop`)。
- 依赖 op：`ai_session_save/list/read/delete`、`ops_status_get/save`、`script_*`、`completer_*`、`policy_*`、
  `audit_query`（已实现）+ `audit` 主题（已实现）、`write_string`（AI 记忆/导出）、`upload_dir`（build 上下文）——
  **多数未就绪**。
- ⚠️ 需要**数据迁移**（§7）。

### 批 8 — legacy 9 处 `client.Call` + Copilot
- 文件：`app_hosts.go`(481), `cluster.go`(398/1027), `containers.go`(498/1352), `editor.go`(522), `forward.go`(170),
  `script.go`(216-220), `app.go`(692), `settings_ai.go`(608), `aipanel.go`, `ai_context.go`, `ai_export.go`,
  `ai_termcmd.go`, `aisessions.go`(6 处 aiEng), `pages.go`, `views.go`, `ai_mcp.go`, `ai_terminal.go`。
- 依赖 op：现有 op（`hosts`/`container`/`cluster_run`/`runbook_run`/`exec` 等）+ `copilot_send`（已实现，非流式）。
- ⚠️ 行为：Copilot 不再流式；容器/集群/脚本页从「只对内嵌服务端」变成「跟当前服务端」。

### 优先级建议
`批 0 → 批 1 → 批 4 → 批 6 → 批 2 → 批 3 → 批 5 → 批 7 → 批 8`。
（0/1/4 打通「本地 mux 上能解锁、看目录、开终端」这条主链；6 是纯客户端且零依赖；2/3/5/7 卡 srv-ops；8 可最后。）

---

## 7. 行为会变的点（汇总，逐条含「视觉是否受影响」）

1. **锁定语义**：`OpLock`/`takeOverEndpoint` 删（§4.5）。锁定 = `vault_lock`（只锁 vault，不停进程、不关监听）。
   - 今天：锁窗口 = 杀进程内 agent（`app.go:733-738`：`cancel()` + `ag.Lock()`），会话跟着没了（虽然注释说
     「Sessions 是人类的，锁屏不杀」（`app.go:749-752`）—— 今天其实是靠进程内 agent 活着）。
   - 之后：锁屏后 server 还在，已开的 PTY 在服务端继续跑；别的客户端可以 `unlock` 后再 `attach_session` 接回来。
   - 若服务端进程被别的途径关掉（空闲锁 `IdleLock` 仍然会用）→ GUI 走 `agentStoppedScreen`（文案不变）。
   - **视觉**：不变（解锁屏/提示文字保留）。
2. **审计 source 归属**：本地 IPC 连接在 mux 上是 `device kind = local`，`opcap.SourceFor("local")` 目前返回
   **`"cli"`**（`internal/opcap/opcap.go:343-344`），而今天 GUI 的请求带 `Source: gui`（`proto.SourceGUI`，
   如 `app_hosts.go:35`、`app.go:852`）→ 切完后 GUI 的审计行会从 `gui` 变成 `cli`（**审计口径变了**）。
   这是 srv-ops 的「source 归属」那一项（board #22 背景），GUI 侧无需改代码，但验收要盯。
3. **配置写多审计 / 审批**：`config_edit` 走审批闸门 + 写审计（`internal/proto/config.go:8-13`）。今天窗口里
   改一个主机是本地闭包 `UpdateConfig`（无审批、无审计行）。切完后**人工在 GUI 里改配置会留下审计行**；
   若闸门策略对 `gui` 也要求审批，还会弹一个审批框（配置到底要不要弹，需在板上定）。**视觉**：可能多一个
   弹窗（属于交互视觉变化，需用户同意）。→ 建议 `source=gui` 的 `config_edit` 默认免审批、只记审计。
4. **状态搬服务端需迁移**：`ai-sessions/`（`aisessions.go`）、`ops-status.json`（`ops_bench.go`，含 v1→v3
   形状 `migrateHistory`，`:139-146`）、`complete/`（`completer.go`）、用户 runbooks（`~/.hufu-ssh/runbooks/`）、
   `exports/`。今天都在 `~/.hufu-ssh`，搬到服务端后：**同机升级**要读一次旧文件导入服务端；**远程服务端**
   下这些是服务端自己的数据。⚠️ 需要一次性迁移代码（gui-switch 或 srv-ops 出 `--import-legacy`）。
5. **Copilot 不再流式**：客户端引擎（`a.aiEng`）删 → `copilot_send` 一轮一响应（`internal/daemon/copilot.go:191`）。
   回答不是逐字出现；`a.approveMCPTool`/`a.aiContextText`/`registerAITools`（窗口自己的 AI 工具，如
   `ai_mcp.go`/`ai_termcmd.go`）服务端看不到 → 这些能力要么删要么另行设计。**视觉**：回答出现方式变了。
6. **并发编辑可能被拒**：`if_rev` + `config_stale`（§1.3）→ 今天必成功的保存可能提示「目录已变，重试」。
7. **文件面板/传输**：
   - `OpenFiles` 的 SFTP 通道 → `fs_*` op（挂在服务端默认会话上，⚠️ 若 `fs_*` 不支持指定 host，多个 tab
     不同主机时会打到「最近活跃会话」）。
   - 进度条可能退化为不确定态（G8）。
   - 远程服务端下 `upload`/`download` 的「本地路径」是**服务端机器**的路径，不是用户桌面机的路径 →
     `files.go` 的「本地」一侧在远程服务端上语义会拧（见 G8 与 §2 第 15 项）。
8. **会话是服务端资源**：可 `attach_session` 重连、可被 `session_lease` 夺租约（`:488-512`）、
   `session_close` 才杀 PTY；终端 `Write` 走 JSON 字符串（非 UTF-8 字节会被替换）。
   `Gap`（丢块）会让屏幕有缺口。
9. **首次启动/解锁**：`needsBootstrap`（`app.go:1074`）离开本地文件系统；「创建 vault」的入口要重定（G6）。
   若选 §5.3 的方案 A（`--no-unlock`），解锁屏只有一个；方案 B 会多一个「没有服务端」的引导态。
10. **健康/监控刷新来源**：`app_health.go` 今天读服务端**会话内存里的快照**（`HealthSnapshot()`，免费、即时），
    改成定时 `health` op（有网络/序列化开销）或 `health` 订阅 → 刷新节奏可能变；**视觉**不变（数字仍画在
    原面板），但「详情」页的即时性略降。
11. **文字/文案**（不得改，列出来是因为容易顺手改）：
    - `agent 未就绪`（`terminal.go:131`、`editor.go:419`、`files.go:206`、`policy.go:47`、`sessions.go:74`、
      `connectauth.go:204` 等 8+ 处）——切完后语义变成「服务端未就绪」，但**先保留原文案**；
    - `app.go:838`「agent 已停止（空闲锁定，或已被另一个窗口接管），请重新解锁」；
    - `ops.go:849`「已保存自定义流程 %s：%s」带路径（服务端路径会显示在窗口里）。
    - `activity.go:49` 审计日志路径那一行。

---

## 8. 未就绪依赖清单

### 8.1 对照 brief「已就绪」清单的核实（`main@00c7848` / `agent/srv-ops-hufu-ssh` = 同一 commit）

`git log --oneline main..agent/srv-ops-hufu-ssh` **空**。逐项：

| 依赖 | 现状 | 用在 |
|---|---|---|
| `config_get` | ❌ 无（opcap 表里也没有这个名字） | 批 0/1 全部 `Config()` |
| `config_edit` 扩 `ai_save/mcp_save/defaults_save/notify_save/monitor_save/policy_save/policy_delete` | ❌ 只有 9 个动作（`proto/config.go:18`） | 批 2 |
| 临时主机 5 个 op | ❌ 无 | 批 3 |
| `vault_passwd` | ❌ 无（opcap 无） | 批 3 `passwd.go:96` |
| `host_test` | ❌ 无 | 批 3 `editor.go:375` |
| `ops_status_get` / `ops_status_save` | ❌ 无 | 批 7 |
| `ai_session_save` | ❌ 无；`ai_session_list/read/delete` **opcap 有名字、daemon 无 handler**（`opcap.go:188`，`net.go` 的 `muxDispatch` 无分支） | 批 7 |
| `settings_get/set` | ⚠️ 在 opcap 里标成 **local**（`opcap.go:224-225`，「客户端自答」）→ 与「服务端 op」矛盾，需要改表 | 若客户端设置（语言/主题/快捷键）仍留 gui.json，则**不用** op |
| `completer_*` 4 个 | ⚠️ 同上标成 local（`opcap.go:225`） | 批 7 |
| `script_list/show/save/delete/import/export` | ⚠️ opcap 有名字（`script_list`/`script_export` `:157`，`script_save/delete/import` `:214`），**daemon 无 handler**（走 `dispatch` 的 legacy 分支没有这些） | 批 7（runbooks/scripts） |
| `ai_session_*` | 同上（见 `ai_session_*` 行） | 批 7 |
| `policy_list/save/delete` | ⚠️ opcap 有名字（`:160`/`:216`），无 handler | 批 2/7 |
| `device_list/device_revoke` | ⚠️ opcap 有名字（`:217-218`），无 handler | GUI 暂时没用到（`servers_ui` 可后续） |
| `upload_dir` / `download_dir` / `write_string` | ❌ opcap 无、daemon 无 | 批 5/7 |
| 本地 `unlock` 放行 | ❌ `handleUnlock` 要求 `s.net != nil && s.net.RemoteUnlock`（`internal/daemon/net.go:345-348`）→ **本地 unlock 目前会被拒** | 批 0/5.2 |
| `source` 归属（本地 mux 的 GUI 记 `gui`） | ❌ `opcap.SourceFor("local")` 返回 `"cli"`（`opcap.go:343`） | §7.2 |
| 锁定 → `vault_lock` | ✅ `vault_lock` op 已实现（`internal/daemon/net.go:305`） | §4.5 |
| 会话 op（`session_*` + `session.out/closed`） | ✅ 已实现（`internal/daemon/sessions.go:412-531`） | 批 4 |
| `subscribe` / `approval_list` / `decide` | ✅ 已实现（`internal/daemon/events.go:249` / `net.go:297,320`） | 批 0/4.4 |
| `audit_query` | ✅ 已实现（`proto.OpAuditQuery`，`server.go:951`） | 批 7 |
| `health` / `sample` / `monitor_history` / `monitor_purge` | ✅ 已实现（`server.go:939-947`） | 批 4 |
| `fs_list/fs_stat/fs_mkdir/fs_rename/fs_rm` | ✅ 有 handler（`internal/daemon/net.go:292`） | 批 5 |
| `forward_start/stop/list` | ✅ 有 handler（`net.go:294`） | 批 5 |
| `upload` / `download` | ✅ 有 handler（legacy dispatch） | 批 5 |
| `copilot_send` | ✅ 已实现（`internal/daemon/copilot.go:191`，**非流式**） | 批 8 |
| `internal/webgate` / `internal/webui` | ✅ 已交（board #7/#20/#17） | 不影响 `internal/gui`，仅浏览器前端共用 |

### 8.2 盘点中新发现的缺口（brief 里没写，但会挡路）

| 编号 | 缺口 | 证据 | 求谁 |
|---|---|---|---|
| **G1** | `config_edit.host_save` 只收字面密码之外的引用（`HostEdit.PasswordRef` 注释「env:NAME \| file:PATH only, never a literal」），而 GUI 的「改密码」（`connectauth.go:221`）与连接表单保存密码要写**字面** secret | `internal/proto/config.go:62-70` | srv-ops：加 `host_set_password` 动作或 `HostEdit` 的 secret 字段（审计/日志绝不落值）；或 GUI 存 `file:` 引用（**会改变 vault 里存的东西**） |
| **G2** | `HostEdit` 没有 `host_key`（信任指纹要写 `h.HostKey`）；也没有 `ai`/`ai_confirm`/`ai_confirm_window` | `proto/config.go:62-72`；`hostkey.go:197`、`servers_ai.go:87` | srv-ops |
| **G3** | 同 G2 的 AI 字段（拆开写是因为它可以做成 `host_ai` 动作） | 同上 | srv-ops |
| **G4** | AI 记忆文件（`~/.hufu-ssh/ai-memory.md`）的读写在客户端直连磁盘；服务端没有 op | `settings_ai.go:406/426/430` | srv-ops：`config_get` 带 `ai.memory` 内容 + `write_string` 或 `ai_memory_save` |
| **G5** | `~/.ssh/config` 导入：远程服务端下客户端读的是**自己**的文件 | `sessions.go:80` | srv-ops：`config_edit` 动作 `host_import_sshconfig` |
| **G6** | 本地自启时「谁解锁 / 谁创建 vault」：`agent --auto`（`auto.go:187`）自带解锁窗口，会和 GUI 解锁屏重复；没有 `vault_create` op；`needsBootstrap` 依赖本地 vault 文件 | `auto.go:187`、`app.go:1074`、`internal/daemon/net.go:345` | srv-ops + 协调者定：`--no-unlock` + `unlock{create:true}`（推荐）或 GUI 不自启 |
| **G7** | hostkey 错误在路上没有结构化指纹：`proto.Error` 只有 `{Code,Message,Host}`；且 `codeOf` 把 `UnknownHostKeyError` 也映射成 `host_key_mismatch` | `proto.go:211-217`、`internal/daemon/errors.go:23-43` | srv-ops/proto：加 `ErrUnknownHostKey` 码 + `proto.Error.HostKey{Host,Fingerprint,Got,Want}` |
| **G8** | 传输进度没有进度流；`xup`/`xdn` 的 `xfer.Remote` 需要字节流 op；`fs_*` 是否支持显式 host | `queue.go:160-176`、`internal/xfer/remote.go:39-57`、`internal/daemon/sessions.go:402-406` | srv-ops + 协调者定（视觉影响：进度条） |
| **G9** | `opcap` 把 `settings_get/set`、`completer_*` 标成 `local`（`opcap.go:224-225`）；若改由服务端实现，`local` 标记、`muxGate`、`IsLocal`、MCP 目录比对测试（`opcap_test.go`）都要跟着改 | `opcap.go:224-225`、`:222-226` 区块注释 | srv-ops |
| **G10** | `internal/gui` 现有 266 个 `.go` 里约一半测试以「假 `a.ag` / `readyApp()`」或 `injectAgent` 为夹具（如 `views_test.go:1424`、`connectauth_flow_test.go:41`、`attach_test.go`），删 `a.ag` 会连带改很多**测试**文件 | grep `a.ag`/`agentRef`| gui-switch（需把「假 agent」换成「假 mux server」夹具，建议批 0 顺手做） |

---

## 9. 复现命令（本盘点的口径）

```sh
# 1) agent API 调用点（24 文件）
grep -rl 'a\.ag\b\|\bag\.[A-Z]\|agentRef()\|agent\.Open\|agent\.CreateVault\|agent\.Prompter\|\*agent\.Agent' internal/gui --include='*.go' | grep -v _test.go | sort
#    a.ag.* ：grep -rn 'a\.ag\.' internal/gui --include='*.go' | grep -v _test.go      → 17
#    局部 ag ：grep -rn '\bag\.[A-Z]' internal/gui --include='*.go' | grep -v _test.go | grep -v 'a\.ag\.'  → 47 行（3 注释 + 7 生命周期 + 37 业务）
#    agentRef：grep -rn 'agentRef()' internal/gui --include='*.go' | grep -v _test.go   → 31
# 2) 本机文件/路径
grep -rn 'appdir\.\|os\.\(ReadFile\|WriteFile\|Open\|Stat\|Getenv\|Remove\|Rename\|MkdirAll\|ReadDir\|UserHomeDir\)\|filepath\.Join\|mygo\.Dialog\.' internal/gui --include='*.go' | grep -v _test.go
# 3) legacy 一次性请求（只允许本地）
grep -rn 'client\.Call' internal/gui --include='*.go' | grep -v _test.go            → 9
# 4) Copilot 进程内引擎
grep -rn 'a\.aiEng\|ai\.NewEngine' internal/gui --include='*.go' | grep -v _test.go   → 34 行 / 9 文件
# 5) 控制台入口与我引用的服务端事实
grep -n 'serveMux\|muxDispatch\|handleUnlock\|handleSessionOp' internal/daemon/*.go
grep -n 'func DialMux\|func (s \*MuxSession) Do\b\|func (s \*MuxSession) Subscribe\|func (s \*MuxSession) OpenStream\|func (s \*MuxSession) Unlock' internal/ipc/*.go
grep -n 'type Conn\|Resize(cols, rows int)\|UseTheme(' $(go env GOMODCACHE)/github.com/egoist/mygo@v0.11.1/plugins/terminal/terminal.go
```

**未做/未验证**（诚实说明）：
- 没在真机上跑过 GUI（本任务只读盘点、不改代码），行号都是对 `00c7848` 的静态位置。
- `mux` 请求的 raw 行（`session_open` 的 `host/cols/rows`、`decide` 的 `approval/allow`）是读 daemon 的
  `json.Unmarshal(raw, …)` 得到的，`proto.Request.Args` 怎么塞进 raw 行要看 `proto.Request` 的 `Args` 字段
  与 `wire.Request` 的编码（`internal/ipc/mux.go:494 requestWithLine` 用的是 `map[string]any` 行），
  gui-switch 落代码时按 `requestWithLine` 的写法发带额外字段的行最稳。
- `opcap` 里「有名字无 handler」的判断依据是 `internal/daemon/net.go` 的 `muxDispatch` 分支 + `server.go:929-957`
  的 legacy `dispatch` 分支（两处都没有的才算无 handler）。
