# 当前通讯模型（hufu-ssh）

**性质**：现状描述（读代码画的图，不改代码）。基线 `main@621f3c8`（工作树分支 `agent/gui-plan-hufu-ssh`）。
行号都对着这个 commit。

**一句话**：**一套协议（wire 的 hello + NDJSON 帧 + 一张 op 表），四条连接路径**——
桌面窗口走本地 IPC 或 TLS，浏览器走 WebSocket 经 `serve --web` 的网关（网关用 **in-process `net.Pipe`** 把
每个浏览器连接交给同一个 daemon，**不是回拨本地 socket**）。窗口进程里不再有 vault，也没有 agent。

- 图 1 组件与连接总图（§1）
- 图 2 四条连接路径（§2：A 本地 IPC / B 远程 TLS / C 浏览器→serve --web / D 浏览器→远程 serve --web）
- 图 3 典型会话时序（§3：浏览器里开一个终端）
- 附表（§4）：帧类型 / 流 / 订阅主题 / op 与权能 / 身份与密钥 / 解锁规则
- 现状注记（§5）：几处「与直觉不同」的地方（读代码发现，附证据）
- 复现与源码索引（§6）

---

## 1. 组件与连接总图

图例：`═══` = NDJSON wire 帧（hello + request/response/stream/event/closed）；`───` = 其他（HTTP / TLS / SSH）；
方括号 `[...]` = 进程边界。

```
                ┌──────────────────────────── 人类这台机器（desktop）─────────────────────────────┐
                │                                                                              │
                │  [ hufu-ssh 桌面窗口  internal/gui ]                                          │
                │    App + serverClient (serverclient.go)                                       │
                │      ├── localClient()   kind="local" ── ep = ipc.Default()                   │
                │      └── serverClient    kind="tls"   ── addr 来自 servers.json               │
                │         · Config()/Do()/Subscribe()/OpenStream() → ipc.MuxSession              │
                │         · 终端：sessionShell（sessionclient.go）                                │
                └───────┬────────────────────────────────────────────────┬──────────────────────┘
                        │ E1  A: 本地 IPC  mux                           │ E2  B: TLS 1.3  mux
                        │     ═══  hello(client.name="hufu-gui")         │     ═══  设备证书 + 固定 pin
                        │     unix socket ~/.hufu-ssh/agent.sock         │     pin 在 servers.json
                        │     或 Windows named pipe                      │     私钥 device.key
                        ▼                                                ▼
        ┌────────────────────────────────┐                    ┌───────────────────────────────┐
        │ 本地 IPC 端点                   │                    │ 远程机器上的 server            │
        │ ipc.Endpoint{unix|pipe}        │                    │ hufu-ssh serve --listen :7443  │
        │ 权限 0700/0600（POSIX）        │                    │ 设备台账 server.json            │
        │ 或 pipe SDDL（Windows）         │                    │ 每个设备 kind + caps           │
        └───────────────┬────────────────┘                    └───────────────┬───────────────┘
                        │ E1' daemon.Server.Serve(ctx)                          │
                        │   accept(ln, ep.Network) → serveConn → serveMux(true) │ accept(netLn,"tls")
                        ▼                                                       ▼ serveConn→serveMux(false)
        ┌───────────────────────────────────────────────────────────────────────────────────────┐
        │                        daemon.Server（同一个进程：vault 密钥 + op 表）                  │
        │   vault（VaultPath，内存里解开的 Config） · 会话表 sessions · 转发表 · 作业表 · 事件总线 bus │
        │   serveMux(conn, rest, hello, dev, writeMu, local)  ←  唯一的 mux 入口（net.go:162）     │
        │       local=true  → dev=localDevice()（kind=local、七权能）、source=SourceForLocal()     │
        │       local=false → dev=台账设备（kind/caps 来自 server.json）、source=SourceFor()       │
        │       op 表 = internal/opcap（fail-closed，174 个 op 名，见 §4.4）                      │
        └───────────────────────────────▲───────────────────────────────────────────────────────┘
                                        │ E4  in-process  net.Pipe()（一对内存连接，不走 socket）
                                        │     ═══ 同一条 NDJSON mux（local=false）
                                        │
        ┌───────────────────────────────┴───────────────────────────────────────────────────────┐
        │   [ hufu-ssh serve --web 的 http.Server :7444 ]    webHTTP（webhttp.go:47 NewWebHandler）│
        │     GET /             → index.html（静态，无鉴权）                                       │
        │     GET /hufu-ssh.wasm→ wasm 产物（Content-Encoding: gzip，webui.Encoding）              │
        │     GET /wasm_exec.js → Go 的 wasm 加载器（同样 gzip）                                   │
        │     WS  /mux?access_token=…  → webHTTP.ServeHTTP(:62) → WebDeviceFromToken(token)        │
        │            → webgate.Handler{Token:…, Dial: net.Pipe+ServeWebMux} → 验 token → 升级 101  │
        │            → 字节双向转发（webgate/ws.go + bridge.go）                                   │
        └───────────────────────────────▲───────────────────────────────────────────────────────┘
                                        │ E3  C: HTTP + WebSocket（同源）
                                        │     页面 ?access_token=<令牌> → WS /mux?access_token=…
                                        │     字节流 = NDJSON（webgate 只发 binary 帧）
        ┌───────────────────────────────┴───────────────────────────────────────────────────────┐
        │ [ 浏览器：wasm GUI ]  GOOS=js GOARCH=wasm 的同一份 internal/gui                        │
        │   webConn（webconn_js.go:133）: WebSocket → net.Conn（Read/Write = 字节流，不看分帧）     │
        │   → ipc.DialMuxConn（internal/ipc/tls.go:171）→ wire.Reader → NDJSON                           │
        │   → 同一套 serverClient（同 desktop；dialLocalMuxSession=dialWebSocket）                │
        │   终端：vtscreen 解 VT 字节 + termweb_js.go 用 mygo ui 画格（无 libghostty-vt）           │
        └───────────────┬───────────────────────────────────────────────────────────────────────┘
                        │ E5  两条路径都是它：daemon ↔ 远端 SSH 主机
                        │     SSH（golang.org/x/crypto/ssh，host key / 密码 / 密钥）
                        ▼
                 ┌──────────────────────┐
                 │ 远端 SSH 主机         │  （exec / pty / sftp，全在 daemon 进程里做）
                 └──────────────────────┘

         另外两条「启动」边（不是通讯协议）：
           E6  桌面窗口 → 自启 server： onagent.Ensure → spawn 本机二进制 `hufu-ssh server embedded --no-unlock`
                （窗口按需自启，见 §2.A；拉起后再走 E1）。browser 没有这条边（onagent/spawn_js.go 直接报错）。
           E7  桌面窗口 → 远程 server：没有任何自启；只有 E2 的 TCP 拨号 + 2s/5s/15s 退避重拨。
```

### 边的协议表

| 边 | 从 → 到 | 传输 | 协议 | 认证 / 身份 | 代码 |
|---|---|---|---|---|---|
| **E1** | 桌面窗口 → 本地 IPC 端点 | unix socket（POSIX）/ named pipe（Windows） | **NDJSON wire 帧**（`hello` 起，proto 2） | 端点文件权限 0700/0600 / pipe SDDL；设备 = `localDevice()`（`kind=local`、七权能）；source = `opcap.SourceForLocal(hello.client.name)` | `internal/gui/localconn_desktop.go:20` `ipc.DialMuxAs` → `internal/ipc/tls.go:148`；`internal/daemon/net.go:162` `serveMux(local=true)`；`:57` `localDevice`；`internal/opcap/opcap.go:389` |
| **E2** | 桌面窗口 → 远程 server | TCP + TLS 1.3 | **NDJSON wire 帧** | 服务器 **SPKI pin**（`servers.json` 的 `pin`）+ 客户端**设备证书**（私钥 `device.key`，台账 `server.json` 里查） | `internal/gui/localconn_desktop.go:25` → `internal/ipc/tls.go:148` / `:86 tlsDial` / `:56 clientTLSConfig`；`internal/serverauth/tls.go:56,79`（`MinVersion: tls.VersionTLS13`）；`internal/daemon/net.go:74 deviceOfConn` |
| **E3** | 浏览器 → `serve --web` | HTTP/1.1 + WebSocket（同源） | 静态文件（HTML/wasm/js）+ WS 二进制帧，**帧里装的就是 NDJSON 字节** | Bearer token：`?access_token=`（或 `?token=`；能设头时 `Authorization: Bearer`）→ SHA-256 比对 `web-tokens.json` → 台账 `ByID` | `internal/webgate/webgate.go:202/225/305`；`internal/daemon/webhttp.go:62/73/102/112`；`internal/daemon/webtokens.go:271`；`internal/gui/webmux.go:42` |
| **E4** | webHTTP → daemon（**同一进程**） | **`net.Pipe()` 内存连接**（不是回拨本地 socket） | 同一条 **NDJSON wire 帧** | 无传输认证：身份由 `ServeWebMux(conn, dev)` 的参数传入，**并且**在 daemon 里按 id 再查一次台账 | `internal/daemon/webhttp.go:84-86`（`net.Pipe()` + `go ServeWebMux(server, dev)`）；`internal/daemon/webmux.go:37` |
| **E5** | daemon → SSH 主机 | TCP + SSH | SSH（pty / exec / sftp） | 主机密钥（TOFU/known_hosts/pin）、密码引用、私钥；全在 daemon 里 | `internal/daemon/shell.go:43` `OpenShell`、`internal/daemon/ssh.go` |
| **E6** | 桌面窗口 → 自启 server | 进程 spawn（无网络） | 命令行：`hufu-ssh server embedded --no-unlock` | `onagent` 的 spawn 锁文件（每 vault 一把） | `internal/gui/localconn.go:59-63`；`internal/onagent/onagent.go:58`、`:270`；`daemoncmd.go:304` `runEmbeddedLocked` |

---

## 2. 四条连接路径

### 2.A 桌面窗口 → 本地 IPC mux（`local=true`）

```
 桌面窗口 App                              daemon 进程（本机）
 ────────────                              ────────────────────
 connectLocal()  localconn.go:81（启动时 loadServers→connectRemote 选中本地条目、解锁屏、重连都走它）
   └─ rc := a.localClient()                 （kind="local"，ep = ipc.Default()）
      └─ rc.Connect(ctx, a)  serverclient.go:267
           └─ dialLocalMux()  localconn.go:28
                ├─ dialLocalMuxSession()  localconn_desktop.go:20
                │     ipc.DialMuxAs(ctx, ep, ClientInfo{Name:"hufu-gui", Version:…})
                │        └─ ipc.DialTransport → ep.Dial（unix socket / named pipe）
                │        └─ hello {op:"hello", proto:2, client:{name:"hufu-gui"}}
                │                                     └─ serveConn(conn, ep.Network)  server.go:794
                │                                          └─ 首帧是 hello → serveMux(local=true)  net.go:162
                │                                               ├─ watchIdle / accept
                │                                               ├─ deviceOfConn(network≠tls) → localDevice()  net.go:57
                │                                               │     kind=local, ID="local", caps=七枚全有
                │                                               ├─ Negotiate(2,2,2) → 写入 hello_ack(ServerInfo) net.go:174-177
                │                                               │     Unlocked = !vaultLocked()
                │                                               ├─ src = opcap.SourceForLocal("hufu-gui") = "gui"  net.go:188-190
                │                                               └─ 2h 连接期限（net.go:180），进入帧循环
                │        ◄── hello_ack {ok:true, server, unlocked, device{caps…}, epoch{…}}
                │     └─ rc.Connect 返回后（localconn.go:91-96）：
                │          unlocked=true  → a.enterReady(rc)  app.go:643（服务端已解锁，不问口令，直接进 ready）
                │          unlocked=false → 解锁屏输入口令 → a.unlock()  app.go:586
                │     失败且 errors.Is(err, ipc.ErrNoDaemon) 时才会自启：
                └─ ensureLocalServer()  localconn.go:59
                     onagent.Ensure(Options{VaultPath, Endpoint, Locked:true})
                        └─ spawn 本机二进制：`server embedded --no-unlock`  onagent.go:270
                             （不弹主密码窗；daemoncmd.go:304 runEmbeddedLocked：
                               OwnVault=true、空目录、只服务 server_info/unlock/vault_lock）
                        └─ 等端点有人应答（轮询 100ms）
                     再 dialLocalMuxSession() 一次
           └─ rc.loadCatalogue()  serverclient.go:306   → config_get + hosts
           └─ rc.subscribeApprovals()  serverclient.go:231 → subscribe[approvals, config] + approval_list

 a.unlock()  app.go:586（只在 unlocked=false、或锁着的服务端上才有这一步）
   └─ rc := a.localClient()；rc.Connect（同上；已解锁就不送口令）
   └─ if !rc.isUnlocked()  app.go:618
         rc.UnlockCreate(pw, a.needsVault)   serverclient.go:614
             ├─ needsVault=false → 纯 unlock{passphrase}
             └─ needsVault=true（只有桌面）→ unlock{passphrase, create:true}
                                          └─ handleUnlock(dev, raw, local=true)  net.go:397
                                               ├─ local=true → 跳过 allow_remote_unlock 检查        :405
                                               ├─ create:true → vault 不存在就 vault.Save(...)     :423-437
                                               └─ unlockVault(pw)（解开目录，bump rev，publish config 事件）
   └─ a.enterReady(rc)  app.go:634（起队列、迁移 runbook、SetAIParticipation、copilotOn）
```

- **设备**：`localDevice()`（`net.go:57-70`）= `{ID:"local", Name:$USER, Kind:"local", Caps: serverauth.AllCaps}`。
  本地没有台账条目，**权能恒为七枚全有**（read/exec/session/forward/approve/audit/admin）。
- **source**：`serveMux` 在开连接时算一次：`local=true` → `opcap.SourceForLocal(hello.client.name)`
  （`net.go:187-190`）；窗口声明 `hufu-gui` → `gui`；其他（脚本、老客户端）= `cli`。之后每条请求用它（`net.go:254`）。
- **两条进 ready 的路**（`app.go:643 enterReady`，`unlock()` 之外只被 `connectLocal` 调）：
  ① hello 的 `unlocked:true`（服务端已被别处解锁，或本窗口上一次解锁过）→ `connectLocal` 直接 `enterReady`，**不问口令**；
  ② `unlocked:false` → 解锁屏/带栏口令行 → `unlock{passphrase}` → `enterReady`。
- **解锁**：本地 `unlock` **随时可用**（`local=true` 跳过 `allow_remote_unlock`，`net.go:405`），并且**只有本地**
  认 `create:true`（`:406-409`）——首次启动由窗口这一条 `unlock{create:true}` 把 vault 建出来。
  `a.needsVault` 来自 `needsVaultForWindow(opts.VaultPath)`（`app.go:356`）：桌面 = `needsBootstrap`（看本地 vault
  文件，`bootstrap_desktop.go:7`、`app.go:935`），**浏览器恒为 false**（`bootstrap_js.go:9`）。
- **锁定/失去连接**：本地 server 空闲锁到点会**退出**（`watchIdle` → `Shutdown`，`server.go:768`）；连接断了，
  `serverClient.lost()` 把窗口退回解锁屏（`serverclient.go:437-447`）。
- 自启的 server 是**锁着**起来的（`--no-unlock`），所以「窗口解锁 → 服务端解锁」是同一屏、一个口令。

### 2.B 桌面窗口 → 远程 server（`local=false`，TLS 1.3）

```
 桌面窗口                                  远程 server（`hufu-ssh serve --listen :7443`）
 ────────                                  ─────────────────────────────────────────
 servers.json（pairing.LoadServers）        server.json：server.key / devices[] 台账
   → serverEntry{Kind:"tls", conn:…}        server.json：allow_remote_unlock 开关
   pid 来自配对（pin、device key）            TLS 监听：net.Listen + tls.NewListener(serverauth.ServerTLSConfigPairing)
 a.connectRemote → dialRemote → rc.Connect
   └─ dialMuxTLS(addr)  localconn_desktop.go:25
        ipc.DialMux(ipc.FromAddr("tls://"+addr))
          └─ clientTLSConfig  internal/ipc/tls.go:56
               · pairing.FindServer(dir, addr) → entry.Pin → serverauth.ParsePin
               · serverauth.LoadServerKey(device.key)
               · serverauth.ClientTLSConfig(key, name, pin)：TLS 1.3，校验服务器 pin（SPKI）
          └─ tcp 拨号 → tls.Client(...).Handshake
          └─ hello{proto:2, client:{hufu-gui, …}}
                                              └─ serveConn → TLS 握手完成（server.go:794 起）→ deviceOfConn
                                                   └─ serverauth.DeviceOf(&st, ledger.Lookup)
                                                        设备证书 → 台账 entry → {ID,Name,Kind,Caps}
                                              └─ serveMux(local=false)
                                                   · source = opcap.SourceFor(kind)   net.go:187
                                                       desktop→gui, cli→cli, agent→cli, mcp→mcp, ai→ai
                                                   · kind 未知 → SourceFor="" → 请求一律拒（fail closed）
          ◄─ hello_ack{unlocked, device{caps 来自台账}, server{server_id, schema}, epoch}
   └─ loadCatalogue（config_get/hosts）、subscribeApprovals
   └─ !unlocked 时：解锁走「带栏上的口令行」→ unix 之外的 unlock 受 allow_remote_unlock：
        remoteUnlock  serverclient.go:638 → handleUnlock(local=false)
          · create:true → 直接拒（"create is only honoured on the local IPC connection"） net.go:406
          · allow_remote_unlock=false → 拒（net.go:410-413）
          · 失败计数（unlockLimiter，net.go:419）
   └─ 掉线：scheduleRetry（2s → 5s → 15s，serverclient.go:520+；backoffFor）只在「当前服务端」上重拨
```

- **两个哨兵**：`ipc.ErrNoDaemon`（没人应答）与 `ipc.ErrAuthFailed`（pin 不匹配 / 设备被拒 / 没配对）——
  `connStateFromDialError`（`serverclient.go:192`）把前者映成「离线」、后者映成「未认证」，
  且**只有 ErrNoDaemon 才触发本地自启**（`localconn.go:36-40`）。
- 远程 server 的解锁**不会**让浏览器/桌面拿到 vault 密钥；密钥只在 server 进程里。

### 2.C 浏览器 → `serve --web`（同机 / 同源）

```
 浏览器                                    serve --web 进程（同一个 daemon）
 ──────                                    ────────────────────────────────
 ① 页面资源（无鉴权，webhttp.go:62 → static.ServeHTTP → webgate.serveStatic）
    GET /                → index.html（外壳：<script src="/wasm_exec.js"> + fetch("/hufu-ssh.wasm")）
    GET /wasm_exec.js    → 200 text/javascript   Content-Encoding: gzip（webui.Encoding → webgate.go:346）
    GET /hufu-ssh.wasm   → 200 application/wasm  Content-Encoding: gzip + Content-Length（gz 字节数）
    （`/` 与无扩展名路径 → index.html；有扩展名但找不到 → 404；只认 GET/HEAD）

 ② wasm 启动：Go 的 wasm_exec 实例化 hufu-ssh.wasm → main → cmdGui → gui.Run  app.go:342
    · 浏览器里没有本地端点：localDefaultEndpoint() 返回占位（localendpoint_js.go）
    · 没有 $HOME：defaultVaultPath 返回 "/vault"（vaultpath_js.go）
    · 连接仍是「local」那一条（a.localClient()），只是 dialLocalMuxSession = dialWebSocket

 ③ WS 升级（webconn_js.go:133 → internal/gui/webmux.go:42 webMuxURL）
    页面地址带 ?access_token=<令牌>（或 ?token=）→ 拼 ws://<同源 host>/mux?access_token=…
    （https 页面用 wss；没令牌直接报错「需要访问令牌…」，不发升级）
      │  GET /mux?access_token=…   Upgrade: websocket
      ▼
   webHTTP.ServeHTTP  webhttp.go:62
      ├─ token := webBearerToken(r)（Authorization: Bearer 优先，再 access_token / token） :112
      ├─ dev := srv.WebDeviceFromToken(token)  webtokens.go:271
      │     ├─ loadWebTokens(dir)  <dataDir>/web-tokens.json（0600；权限不对就 fail closed 忽略）
      │     ├─ sha256(token) 逐条常数时间比对 → 命中 device id
      │     ├─ webDeviceByID(id) → 台账 server.json（撤销的设备在这里被挡掉）
      │     └─ serverauth.ValidateCaps(kind, caps)
      ├─ 建一次性 webgate.Handler{ Token: webTokenVerifier{token, dev}, Dial: net.Pipe → ServeWebMux }
      └─ g.ServeHTTP   （第 2 次验 token：webgate.go:240 再比一次，常数时间）
           ├─ 没 Upgrade / 没 token / verifier 拒 → 401（不拨上游）
           ├─ 先拨上游再升级（拨不动 → 502，不是 101 后断）：net.Pipe() + go ServeWebMux(server, dev)
           ├─ 101 Switching Protocols（RFC6455 手写实现：ws.go）
           └─ 双向按字节转发（bridge.go）：客户端→上游 一条消息原样写入；
                                        上游→客户端 发 binary 帧（不解析、不重分帧）
      ▼
   ServeWebMux(conn, dev)  internal/daemon/webmux.go:37
      ├─ 按 dev.ID 再查一次台账（撤销/不存在 → 直接关）→ verified{ID,Name,Kind,Caps 来自台账}
      ├─ 首帧必须是 hello（legacy 一次性帧一律拒：wire.PathFor→PathLegacy，internal/daemon/webmux.go:68）
      └─ serveMux(conn, rest, hello, verified, &sync.Mutex{}, false)   ← local=false
            · local=false 带出全部浏览器规则：
                unlock 受 allow_remote_unlock，create 拒
                hello 的 client.name 不采信：source = opcap.SourceFor(台账 kind)
                权能表照台账设备判
```

**浏览器里 wasm 的客户端栈**（与桌面同代码，只换 transport）：

```
 WebSocket ──(binary 消息)──► webConn.Read（webconn_js.go: read 循环：消息→字节流，不看分帧）
        ◄──(一条消息)──────  webConn.Write（一个 Write = 一条 NDJSON 请求行 = 一条消息）
  webConn（net.Conn）
     └─ ipc.DialMuxConn(ctx, conn, ClientInfo{Name:"hufu-gui",…})  internal/ipc/tls.go:171
          └─ newMuxSession(conn, wire.NewReader(conn)) → hello() → readLoop()
               └─ 同一套 serverClient：Do / DoLine / Subscribe / OpenStream / Decide
```

- 浏览器**只能连提供本页的网关**：`dialMuxTLS` 在 wasm 里直接返回错误（`webconn_js.go:214`）。
- 令牌是**每设备**的一把：`hufu-ssh server web-token --device NAME --kind K --caps a,b`
  （`daemoncmd.go:212`），只把 SHA-256 写进 `web-tokens.json`，明文只打印一次；`device revoke` 在下一次升级立刻生效。
- 页面与 `/mux` **同源**，所以浏览器里不需要 CORS，也拿不到别的主机的 `/mux`。

### 2.D 浏览器 → 远程机器上的 `serve --web`

与 2.C **完全相同**，只是 TCP 那一端在网络上：

```
 浏览器（任何机器）                     远程机器
   页面 http(s)://<host>:<web-addr>/ ──► serve --web 的 http.Server（--web-addr）
   WS  ws(s)://<同一个 host>/mux?access_token=… ──► 同一个 webHTTP → net.Pipe → 同一个 daemon
```

要点：

- `--web` 监听默认 `127.0.0.1:7444`（`daemoncmd.go:118` `defaultWebAddr`）；**非回环的 `--web-addr` 必须加
  `--allow-remote`**（`daemoncmd.go:123` `errWebAddrNeedsAllowRemote`），否则启动即拒。
- `serve --web` 自己**不终止 TLS**（`http.Server` 直接 Serve 在 TCP 上，`daemoncmd.go:707-712`）：令牌走查询参数，
  所以**远程必须在前置 TLS 反代/隧道后面**用 `https://` → 浏览器用 `wss://`；daemon 在非回环 `--web-addr` 上会打一条
  警告（`daemoncmd.go:736`）。
- 设备身份**仍然是台账里的设备**（`kind`/`caps`），与浏览器所在的机器无关；浏览器没有设备证书，也不读
  `servers.json`（没有文件系统）。
- 远程解锁：`unlock` 走 `local=false` 规则 —— 要 `allow_remote_unlock=true`，且不能带 `create`。

---

## 3. 典型会话时序：在浏览器里开一个终端

```
 浏览器页面（wasm）           webgate / webHTTP          daemon（ServeWebMux→serveMux）        SSH 主机
 ──────────────────           ────────────────          ──────────────────────────────        ────────
 GET /  ─────────────────────► 静态 index.html（无鉴权）
 GET /wasm_exec.js ──────────► 200 gz
 GET /hufu-ssh.wasm ─────────► 200 gz (application/wasm)
 实例化 wasm → main → gui.Run(app.go:342)
   loadServers()（无 servers.json → 本机条目）
   connectRemote(local) → connectLocal  localconn.go:81
   dialLocalMuxSession = dialWebSocket  webconn_js.go:133
   webMuxURL：ws://host/mux?access_token=托   （没令牌 → `errWebNoToken`，`dialWebSocket` 直接报错、不发升级；
                                             这句在用户提交口令后显示在解锁屏上，因为 `unlock()` 才把 dial 的错误写进 `errMsg`）
 GET /mux?access_token=…  Upgrade: websocket ─►
                               webBearerToken → WebDeviceFromToken
                                 sha256↔web-tokens.json → 台账 ByID → ValidateCaps
                               webgate.Handler: 再验一次 token
                               net.Pipe() + go ServeWebMux(server, dev)
                               ◄── 101 Switching Protocols
                                                          ServeWebMux(conn, dev)  internal/daemon/webmux.go:37
                                                            台账再查 → verified{kind,caps}
                                                            serveMux(local=false)  net.go:162
 hello{proto:2, client:{hufu-gui}} ───────────────────────►
                                                             Negotiate(2,2,2)
 ◄──────────────────────────── hello_ack{server, unlocked, device{caps}, epoch}
   rc.set(ConnConnected|ConnLocked, caps, version, unlocked)  serverclient.go:285
   loadCatalogue  →  config_get ──────────────────────────►  (脱敏的目录 + rev)
                  ─ ◄── resp{config, rev}
                  →  hosts ─────────────────────────────────►  hosts[] + clusters[]
                  ─ ◄── resp{hosts}
   subscribeApprovals ─► subscribe{topics:[approvals, config]} ─►  bus.subscribe(...)（发给该连接）
                        ◄── resp{ok}
                  →  approval_list ─────────────────────────►  hub.pendingList()
                  ◄── resp{approvals:[…]} → a.addPending(...)
   （两条进 ready 的路：
     ① unlocked=true：`connectLocal` 在 `rc.Connect` 返回后直接 `a.enterReady(rc)`（localconn.go:91-96）→ 窗口进 ready，
        不问口令；（`enterReady` 在 app.go:643：起队列、迁移 runbook、SetAIParticipation、copilotOn）
     ② unlocked=false：状态 ConnLocked → 解锁屏/带栏口令行 → unlock{passphrase} → resp.ok →
        loadCatalogue + subscribeApprovals → a.enterReady(rc)（app.go:618-634）；失败（401/403）留在解锁屏）
   ── 用户点了主机，开终端 ───────────────────────────────────────────────────────────
   a.openSession(rc, host, cols, rows)  sessionclient.go:70
     session_open{host, cols, rows} ───────────────────────► handleSessionOp  internal/daemon/sessions.go:414
                                                              openSessionPTY → OpenShell(alias,cols,rows)
                                                              session{id:"s-…", writer:mc.id}
                                                              bus.publish(sessions, "session.state")   :440
     ◄── resp{session:"s-…", writer:true}
     OpenStream("s-…")  ipc/mux.go:367   （流 key = session id）
     attach_session{session, since_seq:0} ─────────────────► internal/daemon/sessions.go:447
                                                              se.attach(mc, 0)：注册读者 + 回放环形缓冲
     ◄── resp{seq_from, truncated, writer}
                                                              se.pump() 读 pty →
     ◄── stream{sub:"s-…", stream:"session.out", seq, data: base64}  （一帧一帧）
   sessionShell.Read：base64 解码 → 字节给 mygo 终端 Conn
     桌面：mygo terminal（libghostty-vt，原样不变）
     浏览器：termweb_js.go 的 readLoop → webTerm.feedBytes → vtscreen.Screen.Feed
             （vtscreen/screen.go:129）→ 有变化 → invalidate → mygo ui 画格
             （termview.go 的 span 映射；CSI 6n/DA 的回复经 Conn.Write 回会话）
   ── 用户按键 ────────────────────────────────────────────────────────────────────────
   sessionShell.Write → 入队（保持顺序）→ session_input{session, data} ──► se.pty.Write → shell
   ── 窗口改变大小 ─────────────────────────────────────────────────────────────────────
   sessionShell.Resize(cols, rows) → session_resize{session, cols, rows} ──► se.pty.Resize
   ── 另一个设备抢了写租约（可选） ──────────────────────────────────────────────────────
   session_lease{session, take:true} ─► takeLease；本连接的 session_input 会被拒（not writer）
   ── 关闭标签/关页 ────────────────────────────────────────────────────────────────────
   sessionShell.Close → session_close{session} ──► se.finish("killed") + 审计行
   （shell 自己退出时反过来：daemon 发 stream{stream:"session.closed", reason:"exited"}，
     Read 返回 io.EOF → 终端 OnExit → 关标签）
   ── 审批（同一连接、另一条订阅） ──────────────────────────────────────────────────────
     ◄── event{sub, topic:"approvals", event:{type:"approval_request", approval:{…}}}   server.go:410
   用户点「允许一次」→ MuxSession.Decide → decide{approval, allow:true} ──► hub.answer(...)
     ◄── event{topic:"approvals", event:{type:"approval_closed", id, by, decision}}     server.go:400+
   ── 断线 ────────────────────────────────────────────────────────────────────────────
   WebSocket onclose → webConn.Close → readLoop 结束 → 连接置 Offline；
   本地连接断了 → onAgentStopped（回解锁屏）；远程（tls）→ 退避重拨。
```

> 桌面会话与上面只有两处不同：transport（E1/E2 代替 E3）和终端控件（mygo terminal 代替 vtscreen+termweb）。
> 其余帧序、op、流、订阅完全一样。

---

## 4. 附：帧 / 流 / 主题 / op / 身份 / 解锁

### 4.1 帧类型（`internal/wire/wire.go:88-98`，每一帧就是一行 NDJSON）

`kind` 不发送，由字段推断（`PathFor`，`internal/wire/hello.go:115`）。

| kind | JSON 形状（特征字段） | 谁发 | 说明 |
|---|---|---|---|
| `hello` | `{"op":"hello","proto":2,"proto_caps":[…],"client":{name,version,platform}}` | 客户端（**每连接第一帧**） | 只有它能带版本；`proto` 缺省当 1 |
| `hello_ack` | `{"op":"hello","ok":true,"proto":2,"min_proto":2,"server":{…},"unlocked":bool,"device":{id,name,kind,caps},"epoch":{…}}` | 服务端 | **权威的 ServerInfo**；`server_info` 请求也回同一结构 |
| `request` | `{"id":"c17","op":"…", …proto.Request 提升到顶层…}` | 客户端 | `id` 连接内唯一；请求体是 `proto.Request`（session_* 等额外字段直接平铺在顶层） |
| `response` | `{"id":"c17","done":true,"resp":{…proto.Response…}}` | 服务端 | `done` 恒 true；请求的流在响应**之前**用同一个 `id` 携带 |
| `stream` | `{"sub"|"id":"…","stream":"session.out","seq":N,"gap":N?,"data":…,"reason":…}` | 服务端 | `sub` = 对象（会话 id / job id），`id` = 发起它的请求；`session.out` 的 `data` 是 **base64 字符串**（`xfer` 是对象）；`session.closed` 只有 `reason` |
| `event` | `{"sub":"…","topic":"approvals","event":{…}}` | 服务端 | 订阅事件；`seq`/`epoch` 在 payload 里（或信封上可选 `gap`/`seq`/`epoch`） |
| `closed` | `{"sub":"…","closed":true}` | 服务端 | 结束一条订阅/流（没有「done」帧种） |
| `legacy` | 以上都不是（无 hello、无 id） | 本地客户端 | proto 1 一次性：**只允许本地 IPC**（`wire.LegacyAllowed`），webgate 与 TLS 一律拒 |

限制与协商：`MaxLineBytes = 8 MiB`（`wire/const.go:16`）；`Proto = 2`、`MinProto = 2`（`:8-9`）；
协商规则 `min_proto ≤ client ≤ server`，否则 `unsupported`；首帧后连接期限 2 小时（`net.go:180`），
网络连接的首帧期限 3 秒（`net.go:52 helloDeadline`）。

### 4.2 流（`stream` 帧的 `stream` 字段，`wire/const.go:35-55`）

| 值 | 谁发（当前代码） | 说明 |
|---|---|---|
| `session.out` | ✅ daemon（`internal/daemon/sessions.go:182`） | pty 输出，`sub`=会话 id，`data`=base64；`seq`=累计字节；`gap`=慢读者被丢的块数 |
| `session.closed` | ✅ daemon（`internal/daemon/sessions.go:235`） | 会话结束，`reason`=`exited`\|`killed`，无 data |
| `xfer` | ✅ daemon（`stream.go:80`，`upload`/`download` 等） | 进度：`data` 是对象 `{"op","done","total","local","remote"}`，带节流（200ms / 128KiB） |
| `job.row` / `job.step` / `job.done` | ⚠️ 常量在 stream 表里，**当前实际作为 `jobs` 主题的 event 发出**（`jobs.go:623-658` 的 `{"type":"job.done"\|"job.row"\|"job.step",…}`） | 读代码的结论，见 §5 |
| `copilot.delta` / `copilot.tool_call` / `copilot.tool_result` / `copilot.done` | ⚠️ **仅声明，当前没有发送方**（grep 只在 `wire/const.go`） | `copilot_send` 现在是一轮一次响应 |

### 4.3 订阅主题（`event` 帧的 `topic`，`wire/const.go:61-84`）

| topic | 需要的权能（`opcap.topicCaps`，`opcap.go:307-316`） | 谁发布（当前） |
|---|---|---|
| `approvals` | `approve`（human-only） | `daemon/server.go:410`（`approval_request` / `approval_closed`，来自 hub） |
| `config` | `read` | `daemon/vault.go:180`（`{"type":"config_changed","rev":N,…}`） |
| `audit` | `audit`（human-only） | `daemon/server.go:361`（每条审计行） |
| `jobs` | `read` | `daemon/jobs.go:589`（`job.row/step/done`） |
| `sessions` | `session`（human-only） | `internal/daemon/sessions.go:241/440/507`（`session.state` / `session.lease`） |
| `forwards` | `forward` | `daemon/forwards.go:127`（`forward.started/stopped/error`） |
| `alerts` | `read` | `daemon/alerts.go:163` |
| `monitor` | `read` | 保留：可订阅但当前无发布者 |

每个主题在 `hello` 里有 `epoch`；epoch 变了订阅会以 `ErrEpochChanged` 结束，客户端要重订并重取。

### 4.4 op 表与权能（`internal/opcap`，fail-closed）

- **一张表**：`opcap.buildTable()`（`opcap.go:132`）登记 **174 个 op 名**；表外的 op 一律拒
  （`muxGate` 回 `unsupported`，`internal/daemon/caps.go:20-33`）。`Removed = ["lock"]`（proto 1 的 lock → 改用 `vault_lock`）。
- **七枚权能**（`internal/serverauth`）：`read / exec / session / forward / approve / audit / admin`；
  其中 `session / forward(部分) / approve / audit / admin / unlock` 等是 **human-only**（机器 kind `ai`/`mcp` 永远拿不到）。
- **分组（`opcap.go:144-247`）**：

  | 组 | 代表 op |
  |---|---|
  | read | `hosts`/`ping`/`health`/`sample`/`server_info`/`subscribe`/`unsubscribe`/`alerts_query`/`job_get`/`job_list`/`monitor_history`/`config_get`/`ops_status_get`/`runbook_list`/`script_list`/`policy_list`/`cluster_*`/`ssh_*` 的只读 … |
  | exec | `exec`/`upload`/`download`/`job_cancel`/`runbook_run`/`cluster_run`/`ssh_*` 的安全写/容器/服务/定时器 … |
  | approve（human-only） | `decide`/`approval_list`/`attach`（legacy 前端流） |
  | audit（human-only） | `audit_query`/`ai_session_list`/`ai_session_read`/`ai_session_save`/`ai_session_delete` |
  | session（human-only） | `session_open`/`attach_session`/`session_input`/`session_resize`/`session_lease`/`session_close`、`fs_list`/`fs_stat`/`fs_rename`/`fs_mkdir`/`fs_rm`/`fs_home`、`upload_dir`/`download_dir`/`write_string`、`host_test`、`temp_host_*`（save / get / forget / set / trust 五个） |
  | forward | `forward_list`；`forward_start`/`forward_stop`（human-only） |
  | admin | `config_edit`/`host_save`/…/`settings_set`/`completer_*`/`ops_status_save`/`ai_memory_save`/`policy_save`/`script_save`/`schedule_save` |
  | admin（human-only） | `unlock`/`vault_lock`/`vault_passwd`/`monitor_purge`/`device_list`/`device_revoke` |
  | read（human-only） | `copilot_send`/`settings_get`/`completer_state`/`script_show`/`ai_models` |

- **分派**：`muxDispatch`（`daemon/net.go:305+`）先过 `muxGate`（权能表）与 `lockedRefuses`（锁着时只放
  `server_info`/`unlock`/`vault_lock`，`net.go:122-135`），再进 `switch`：`subscribe/unsubscribe`、`job_*`/`cluster_run`/`runbook_run`、
  `session_*`、`fs_*`/`upload_dir`/`download_dir`/`write_string`、`forward_*`、`approval_list`、`decide`、`server_info`、
  `unlock`、`vault_lock`；其余落到 `dispatch`（exec/upload/download/hosts/health/config_edit/audit_query/…）。
- **每条请求的 source**：`mc.source`（开连接时定的，见 §2.A/B/C）；没定的回落 `SourceFor(kind)`；空则拒（`net.go:254-267`）。
  请求头里客户端自报的 `source` 字段在 mux 上**不采信**。
- **审计**：`recordMux`（`daemon/sessions.go` 附近的 `recordMux`）按 source 写审计行；session_* 只记
  `session_open`/`session_lease`/`session_close`（`session_input` 不记，字节数在 close 行里）。

### 4.5 身份、密钥、账本（文件在哪）

| 文件 | 属于 | 内容 / 用途 | 代码 |
|---|---|---|---|
| `<appdir>/servers.json` | **客户端** | 已配对的服务端：addr、`pin`、`server_id`、设备名/证书、caps 快照 | `internal/pairing/pairing.go:82`；`gui/servers_store.go:57` |
| `<appdir>/device.key` | **客户端** | 本机设备私钥（TLS 客户端证书的钥匙） | `pairing.go:85`；`internal/ipc/tls.go:75` |
| `<appdir>/gui.json` | 客户端 | 窗口/主题/最近连接等 UI 状态 | `gui/geometry.go:76` |
| `<dataDir>/server.json` | **服务端** | 设备台账 `devices[]`（id/name/kind/caps/证书）、`allow_remote_unlock`、`server_id`、`schema` | `daemon/pairing.go`（`DeviceLedger.ByID:109`） |
| `<dataDir>/web-tokens.json` | 服务端 | 每设备一把令牌的 **SHA-256**（0600；权限不对就整份不信任） | `daemon/webtokens.go:37/71` |
| `<dataDir>/server.key` | 服务端 | 服务器 TLS 身份（首次生成） | `daemoncmd.go:760+ buildServerOptions` |
| `<vaultPath>` | 服务端 | 加密的目录（含 ssh 主机、AI、策略等） | `internal/vault` |

设备 kind（`internal/wire/hello.go:83-90`）：`desktop / cli / mcp / ai / agent` 是台账合法 kind；
`local` 是**本地 IPC 的传输伪 kind**（不入台账，也不经 `ValidateCaps`）。

### 4.6 解锁规则（一张表看完）

| 场景 | `unlock{passphrase}` | `unlock{passphrase, create:true}` | 依据 |
|---|---|---|---|
| 本地 IPC（桌面窗口，`local=true`） | 允许，**不看** `allow_remote_unlock` | 允许；vault 不存在就用这个口令建（`vault.Save`），存在则忽略 create | `daemon/net.go:405`、`:423-437` |
| TLS（桌面窗口连远程，`local=false`） | 仅当 `allow_remote_unlock=true`（且 `server.json` 可信） | **拒**：`blocked`「create is only honoured on the local IPC connection…」 | `net.go:406-413` |
| webgate（浏览器，`local=false`） | 同上（远程解锁开关） | **拒**（同） | `internal/daemon/webmux.go:74` → `serveMux(..., false)` |
| 任何路径，服务端没持 vault（`OwnVault=false`，如 `agent --auto` 起的） | 拒：`unsupported`「this daemon holds no vault…」 | 同 | `net.go:415-418` |
| 失败太多 | `blocked`「too many unlock attempts; retry in …」 | — | `net.go:419-422` |

其它相关规则：
- **服务端已解锁时不必再送口令**：握手答（`hello_ack`）里的 `unlocked:true` → 窗口（`connectLocal`，localconn.go:91-96）直接
  `a.enterReady(rc)`（app.go:643），不问主密码；`unlocked:false` 才走解锁屏/带栏口令行（桌面 `unlock()` 走本地连接，
  app.go:586；远程是 `remoteUnlock`，serverclient.go:638）。
- 锁着时只放 `server_info` / `unlock` / `vault_lock`（`lockedRefuses`，`net.go:122-135`），其余一律 `locked`。
- `vault_lock`（admin，human-only）只锁 vault，不关进程、不关监听（远端/浏览器同样有效）。
- `serve` 启动时**解锁**（`runServe`：`agent.Unlock(vp, terminalPrompter, lg)`，`daemoncmd.go:669`）；
  `server embedded --no-unlock` 用 `runEmbeddedLocked`（`daemoncmd.go:304`）**锁着**起来，等窗口来解锁。
- 空闲锁：`watchIdle`（`server.go:768`）到点 `Shutdown` —— 整个 server 退出，PTY/隧道一起没了。

---

## 5. 现状注记（读代码看到的、与直觉不同或值得记一笔的地方）

1. **浏览器的 `needsVault` 恒为 false（main@621f3c8 起）**：`gui.Run` 用 `needsVaultForWindow(opts.VaultPath)`
   （`app.go:356`）：桌面走 `bootstrap_desktop.go:7`（= `needsBootstrap`，看本地 vault 文件，`app.go:935`）；
   **js 走 `bootstrap_js.go:9` 恒返回 false**——vault 是服务端的，页面既没有也没有创建权（`create:true` 在网络侧被拒）。
   所以浏览器解锁屏只问「已有 vault 的主密码」，不会出现「创建 vault / 创建并解锁」；服务端锁着时
   `unlock()` 走 `UnlockCreate(pw, false)` → 纯 `unlock{passphrase}`（受 `allow_remote_unlock` 管，不带 create）。
   历史：621f3c8 之前 js 也走 `needsBootstrap("/vault")`，占位路径（`vaultpath_js.go`）在 js 下 `os.Stat` 失败 →
   误判成首次运行（解锁屏显示「创建 vault」、并且真会带 `create:true` 被 `net.go:406` 拒）；那一版行为已不存在。
2. **令牌走查询参数**：浏览器 WebSocket 设不了请求头，所以 `?access_token=`（或 `?token=`）是唯一路。
   代码里刻意不把 token 写进日志/审计（`webhttp.go:18-22`、`webtokens.go:11-12`），但反代/HTTP 访问日志仍可能记 URL ——
   远程用 `--web-addr` 时建议在反代上关掉 query 记录或套 TLS（`daemoncmd.go:736` 的警告）。
3. **`job.row/job.step/job.done` 现在不住在 stream 里**：常量在 `wire.Streams` 里，但发布走的是 `jobs` 主题的 event
   （`daemon/jobs.go:589/623/632/656/658`）。客户端读 jobs 主题即可。`copilot.*` 四个 stream 值没有发送方
   （`copilot_send` 单次响应，不流式）。
4. **`session.out` 是 base64 的 JSON 字符串**，`data` 要先 base64 解码（客户端 `decodeSessionOut`，
   `sessionclient.go:197`）。`xfer` 的 `data` 是**对象**，不是 base64。
5. **`session_open` 之后必须 `attach_session`**：`session_open` 只给写租约、不注册读者（`internal/daemon/sessions.go:436` 建的 `outs` 为空），
   读者由 `attach_session{since_seq}` 注册并回放环形缓冲（`:447-458`，`se.attach` 在 `internal/daemon/sessions.go:255`）。不做这一步会丢第一屏。
6. **一个连接一把写锁**：`serveMux` 用的 `writeMu` 串行化该连接的所有写（响应/流/事件）；webgate 侧
   `ServeWebMux` 自己新建一把（`internal/daemon/webmux.go:74` 的 `serveMux(..., &sync.Mutex{}, false)`），
   所以浏览器连接与本地连接互不阻塞。
7. **连接期限 2 小时**（`net.go:180`）：长连接不是永久的；断了按 §2 的路径恢复（本地回解锁屏，TLS 退避重拨）。
8. **webgate 只发 binary 帧**（`bridge.go` / `ws.go`）：因为客户端分块边界可能劈开 UTF-8，文本帧不保险；
   浏览器 `webConn` 只看字节流，行切分归 `wire.Reader`。
9. **本地自启已经不再用 `agent --auto`**：窗口用 `onagent.Ensure(…, Locked:true)` → `server embedded --no-unlock`
   （`localconn.go:63`、`onagent.go:270`）；`agent --auto` 仍然存在（CLI/MCP 的 onagent 老路径与 `runAutoAgent`），
   但它会自己弹解锁窗，所以窗口不用它。
10. **`hufu-ssh serve` 没有「自启」**：只有本地端点才有（`main.go` 的 `ensureAgent` 对 `tls://` 直接返回，不自启）。

---

## 6. 复现与源码索引

```sh
# 一图里的每个接入点
grep -n "func (s \*Server) Serve\b\|func (s \*Server) serveConn\|func (s \*Server) serveMux\|func (s \*Server) serveMuxRequest\|func localDevice\|func (s \*Server) handleUnlock" internal/daemon/*.go
grep -n "func (s \*Server) NewWebHandler\|func (h \*webHTTP) ServeHTTP\|func (s \*Server) WebDeviceFromToken\|func (s \*Server) ServeWebMux\|net.Pipe" internal/daemon/*.go
grep -n "func DialMuxAs\|func DialMuxConn\|func DialMux\b\|func tlsDial\|func clientTLSConfig\|func (s \*MuxSession) Unlock" internal/ipc/*.go
grep -n "func SourceFor\b\|func SourceForLocal\|var topicCaps\|func buildTable" internal/opcap/opcap.go
grep -n "func dialLocalMux\|func ensureLocalServer\|func (a \*App) connectLocal\|func dialWebSocket\|func webMuxURL\|func (a \*App) openSession" internal/gui/*.go
grep -n "func (wc \*webConn)\|var newWebMuxSession\|func (sh \*sessionShell)" internal/gui/*.go

# 帧 / 流 / 主题（一份来源）
sed -n 88,130p internal/wire/wire.go
sed -n 1,120p internal/wire/const.go

# web 入口与令牌
grep -n "\"web\"\|\"web-addr\"\|\"allow-remote\"\|NewWebHandler\|warning: --web-addr" daemoncmd.go
grep -n "web-tokens\|func webTokenHash\|func loadWebTokens" internal/daemon/webtokens.go

# 自启（窗口按需拉起 server）
grep -n "Locked\|server\", \"embedded\", \"--no-unlock\"\|func Ensure" internal/onagent/onagent.go
grep -n "no-unlock\|func runEmbeddedLocked" daemoncmd.go

# 解锁规则
sed -n 380,445p internal/daemon/net.go
sed -n 1,80p internal/daemon/webmux.go
```

**没做/没验证的**（诚实说明）：本文件是静态阅读代码的结果，没有跑浏览器端到端，也没跑过真机 TLS 配对。
行号对 `main@621f3c8`（含 621f3c8 的 `enterReady` 拆分与 js `needsVaultForWindow=false`）。
