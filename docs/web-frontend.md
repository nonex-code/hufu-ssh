# 浏览器前端：终端路与 mygo js 后端的能力缺口

本文是 wasm 成员（分支 `agent/wasm-hufu-ssh`）的调研结论，写给之后做浏览器前端、webgate 与
daemon 侧终端的人。源码位置均指 `github.com/egoist/mygo@v0.11.1`（`$(go env GOMODCACHE)/github.com/egoist/mygo@v0.11.1`）
与 Go 1.27 的工具链源码。

- 第一部分：浏览器里的终端怎么走（结论 + 缺口清单）
- 第二部分：mygo 的 js 后端缺哪些桌面能力（文件对话框/多窗口/托盘菜单/通知/快捷键等，附代码位置）
- 第三部分：构建链现状（`make wasm`、`internal/webui` 的签名与 gzip 约定）

前置事实（都是实测，不是推断）：

- `GOOS=js GOARCH=wasm go build ./...` 能全绿（`internal/gui/available_js.go`、`internal/onagent/*_js.go` 补齐之后）。
- `make wasm` 产出的主程序 wasm 能在浏览器里实例化；浏览器传输已经接上（`internal/gui/webconn_js.go` →
  `ipc.DialMuxConn` → WebSocket `/mux`），浏览器里的终端也已实现（见第一节与 `docs/web-term.md`），
  但浏览器端到端仍未在真浏览器里验证过。
- mygo 的 js 后端本身是可用的：用一个只开 mygo 窗口的探针 wasm + `internal/webui/dist/index.html`，
  在 headless Edge（`--disable-gpu`）里截图成功，窗口被画进了 `id="mygo"` 的元素里，文案正确。

---

## 一、浏览器里的终端

> 落地设计与分期见 **`docs/web-term.md`**（选型、接缝、序列范围、备选契约、估时）。本节是当时的调研底账。

**实施状态（main@ab5d38b）：已经落地。** 实际走的是 `docs/web-term.md` 的**路 2：浏览器自带 VT 解析器**，不是下面 §2 的路 A（服务端跑 mygo 终端发 `Mirror.Frame()`）：服务端一个字节都没改，继续只发 `session.out` 原始字节；浏览器侧由 `internal/vtscreen`（纯 Go，含对 ghostty 的 `//go:build !js` 差分测试）解成网格，`internal/gui` 的 `termWidget` 接缝在浏览器侧由 `termweb_js.go` 用 mygo 的 `ui` 画格（跳平台的键编码与样式映射在 `termkeys.go` / `termview.go`）；桌面侧 `termwidget_desktop.go` 只是包回 mygo 的终端，**渲染路径未变**。v1 只有渲染 + 键盘 + resize（含 2000 行回滚、DSR/DA 回复、SyncOutput 攒帧、标题）：无选区 / 复制、无鼠标上报、无超链接、无粘贴（`bracketedPaste` 帮手已备，`InputCommand "paste"` 未接）、无光标闪烁；**浏览器端到端仍未在真浏览器里验证**。

### 1. 事实

**libghostty-vt 在 js/wasm 上不存在。**

- `plugins/terminal/internal/vt/ffi_other.go:8` `const Supported = false`：该文件的 build 约束是
  `!(darwin && !ios) && !(linux && !android && (amd64 || arm64)) && !(windows && (amd64 || arm64))`，
  `js/wasm` 命中这一支（同一支还给 ios/android 用）。
- `plugins/terminal/library.go:30-34` `Load()` 因此返回 `terminal: not supported on js/wasm`，
  `terminal.New` / `Terminal.NewMirror`（`mirror.go:71-73` 报 `terminal: libghostty-vt is not loaded`）在浏览器里都不成立。
- 所以「给 mygo 的 terminal 加一条 js 渲染路径」不是小活：等于要么把 libghostty-vt 编成 wasm
  并把 `ffi.go` 那层 purego FFI 换成 syscall/js（上游活，产物还会再胖若干 MB），
  要么在 mygo 里重写一个 emulator。

**桌面 GUI 不受影响。** 桌面继续用本地原生库（`internal/vtlib` 内嵌 + `plugins/terminal.View`），
「现有 GUI 视觉表现一律不许改」这条硬约束天然满足。

**服务端跑终端的前提成立。** mygo 支持 `darwin(非 ios)`、`linux(amd64|arm64)`、`windows(amd64|arm64)`，
daemon 正好在这些平台上；`docs/plugins/terminal.md:597`「A server's terminal, shown elsewhere」
这一节就是为「服务端保着终端、窗口那个进程从别处显示」写的（mux 场景）。

**关键约束：mygo 的终端对外只吐 VT 字节，不吐结构化单元格。**

| 出口 | 位置 | 形态 |
| --- | --- | --- |
| `(*Mirror).Frame() (frame []byte, due bool)` | `plugins/terminal/mirror.go:103` | VT **增量**序列，把「显示过前一帧的终端」带到当前状态 |
| `(*Terminal).Snapshot() []byte` | `plugins/terminal/terminal.go:1124` | VT 全量（重连时用） |
| `(*Terminal).History() []byte` | `plugins/terminal/mirror.go:860` | VT 全量（不含光标与模式） |
| `(*Terminal).Text() string` | `plugins/terminal/terminal.go:1088` | 纯文本（无样式、无位置） |

单元格/样式类型 `Cell`、`Style` 在 `plugins/terminal/internal/vt/render.go:258 / :336`，
**是 internal 包，app 拿不到**。也就是说目前没有任何导出 API 能把「第几行第几格是什么字符、什么颜色」
直接取出——只有 VT 字节。

### 2. 三条路，结论

**（最终没走路 A：实现的是 `docs/web-term.md` 的路 2——浏览器自带 VT 解析器，见上「实施状态」。下面保留当时的三个候选与取舍。）**

**路 A（推荐）：daemon 每会话一个 `terminal.Terminal`，浏览器收 `Mirror.Frame()` 的字节流，
客户端（Go→wasm）里写一个「只做渲染」的 VT 子集解析器。**

- 可行性依据：`mirror.go` 的 `frame()` 只会发它自己画行用的那部分序列——画行（CUP/ED/EL）、SGR、
  滚动、alt screen、光标、模式（键鼠协议、bracketed paste、mode 2026/2031）、OSC 4/10/11/12（颜色）、
  OSC 133（prompt 行标记）、OSC 52（剪贴板）。范围可枚举、可锁死、可写回归测试（把一段输出喂给
  Mirror.Frame()，断言解析器解出的网格）。不必吞下整个 VT。
- 解析出来的网格用 mygo 的 `ui` 画（js 后端已验证能画），也仍然满足「一套协议」：
  帧走 mux 的同一条路（daemon→浏览器是字节流，浏览器→daemon 是输入事件）。
- **输入反向做，是这条路最大的便宜**：浏览器只上报 {按键、指针像素/格子坐标}，由**服务端**按当前模式
  （键鼠协议、像素模式 1016、粘贴模式）编码成字节。键盘编码（kitty keyboard protocol、修饰键、
  应用键区）留在有 ghostty 的一侧，浏览器不用重实现。
- 代价：这等于我们要维护一个 VT 子集解析器（估计 1000~2000 行 Go），且每次升级 mygo 都要核对
  Mirror 会不会多发新序列。

**路 B（备选）：请上游给 mygo 导出 rows/cells**（例如 `Terminal.Rows() []Row`，`Row` 含
`[]Cell{Text, Fg, Bg, Attrs, Width}`）。那样浏览器侧真的只做「行渲染」，零 VT 解析，
是最干净的形态；成本在上游，我们这边等。若上游愿意，这条路优于路 A。

**路 C（不推荐）：浏览器里用 xterm.js 之类第三方 JS 终端。** 加第三方 JS 依赖，与 ghostty 的行为分叉
（尤其是键盘协议与选择语义），且和「单二进制、自包含」的方向相悖。

### 3. 缺口与取舍清单（走 路 A 时要提前认账的）

- **尺寸与重排**：客户端必须 `terminal.Options{Conn: stream, ResizeByConn: true}`，并在帧到来**之前**
  按服务端说的 `cols×rows` 调 `Resize`（`docs/plugins/terminal.md` 里明说：先调整尺寸再吃帧，
  否则字节会按旧宽度排，`Frame` 的差量就错位）。
- **回传**：窗口端的 `Conn` 若实现 `ResizePixels(cols, rows, cellW, cellH)` 与 `UseTheme(theme)`，
  服务端要转给它的终端（`Terminal.ResizePixels` / `UseTheme`），否则程序问像素尺寸（mode 1016）
  或问颜色（OSC 4/10/11/12、2031）会答错。
- **清屏**：用户清屏必须叫服务端清（窗口端 `OnClear` → 服务端 `Terminal.ClearScreen()`）。
  只在浏览器里清，下一帧会把行按服务端仍满屏的状态搬回来。
- **选择/复制**：服务端有 selection 实现（`plugins/terminal/internal/vt/selection.go`），
  但浏览器画布上要自己 hit-test、自己画高亮；软换行、跨屏的复制语义要跟服务端对齐（否则同一个
  拖选在两边选出的文本不一样）。
- **回滚（scrollback）**：帧的语义是「滚出去的行会穿过屏幕依次出现」，浏览器必须实现同样的滚出并
  自己保存 scrollback（要定内存上限）。滚轮回滚建议本地翻（服务端按需补发行），否则每滚一格一条 RTT。
- **搜索**：mygo 有 `plugins/terminal/search.go`（服务端能搜），浏览器要高亮命中 → v1 只做
  「服务端搜、返回行列」，别做实时高亮。
- **鼠标**：程序开了 mouse report（1000/1002/1003/1004/1006/1016）时，点击属于程序不属于选择；
  判断放服务端（模式在服务端手里），浏览器只报坐标与按键，并带上自己是格子还是像素坐标。
- **剪贴板**：OSC 52 随帧下发。浏览器只允许在用户手势里写 `navigator.clipboard`，所以「程序写剪贴板」
  需要一次用户手势，或者退化成「显示一个可点的复制按钮」。
- **内联图像**（kitty 图形协议 / OSC 1337）：v1 建议不渲染，出占位，别让它把帧流搞崩。
- **IME 与 ⌘**：`docs/ui/browsers.md` 已经写明浏览器的组合输入与 Mac 上 ⌘ 的已知限制；
  输入走 `textarea` 那条路，要把 composition 事件也传下去。
- **体积**：再叠一个解析器 + 渲染，wasm 会继续变胖（含 web-term 的主程序 45.96 MiB raw / 11.58 MiB gzip）。

---

## 二、mygo js 后端（`internal/web`）缺哪些桌面能力

文档侧的总述在 `docs/ui/browsers.md` 的 “What does not” 一节；代码位置如下（mygo v0.11.1）。
`internal/web/web.go:30` 定义了 `errUnsupported = platform.Unsupported("mygo: browsers do not support this")`。

### 1. 直接报 errUnsupported 的

| 能力 | 位置 | hufu 现状 |
| --- | --- | --- |
| 打开文件对话框 | `internal/web/web.go:358` `ShowOpenDialog` | hufu 有 12 处 `mygo.Dialog.Open/Save`（activity、ai_export、app_health、app_hosts、cluster、editor、settings_mcp、xferdeps…） |
| 保存文件对话框 | `internal/web/web.go:363` `ShowSaveDialog` | 同上，全部不可用 |
| 托盘 | `internal/web/web.go:216` `NewTray` | hufu 未使用托盘，影响 0 |
| 全局快捷键 | `internal/web/web.go:218` `RegisterHotkey` | hufu 未使用 |
| 通知 | `internal/web/web.go:222` `NotificationsSupported()=false`、`:226` `ShowNotification` | hufu 在 `internal/gui/app_health.go:36` 已判 `mygo.NotificationsSupported()`，静默降级 |
| 清浏览数据 / 新数据仓 | `web.go:253` `ClearBrowsingData`、`:256` `NewDataStore` | hufu 未用 |
| 应用图标/URL scheme/登录启动 | `web.go:243` `SetDockIcon`、`:246-247` `Register/UnregisterURLScheme`、`:249` `SetOpenAtLogin` | hufu 只在桌面用 |
| 系统 shell 集成 | `web.go:520-529` `OpenPath`/`TrashItem`/`PreviewItem`/`FileIcon`/`TypeIcon`/`OpenApplication` | hufu 的「在文件夹里显示」类动作会失败 |
| 剪贴板图片 | `web.go:510` `Clipboard.WriteImage` | hufu 剪贴板文本可用 |
| 窗口图标/截图/打印 | `internal/web/window.go:138` `SetIcon`、`:254` `CapturePage`、`:255` `PrintToPDF` | 桌面功能，浏览器无对应 |
| 最近文档/JumpList | `internal/web/recent_docs.go:7-9` | 浏览器无对应 |
| 应用查找 | `web.go:533` `Applications()` | — |

### 2. 空实现（不报错，但什么也不做）

- **应用菜单**：`internal/web/web.go:206` `SetApplicationMenu`、`:207` `UpdateMenuItem` 都是空实现。
  浏览器里只有**右键菜单**是 HTML 真画出来的（`internal/web/menu.go`，样式仿 macOS）。
- **多窗口**：窗口能开多个，但「后开的盖在前面的」；`internal/web/window.go:97-144` 是一整片空实现
  ——`SetBounds`、`SetContentBounds`、`SetMinimumSize/MaximumSize`、`SetResizable`、`SetMovable`、
  `SetMinimizable/Maximizable/Closable`、`SetAlwaysOnTop`、`Minimize/Maximize/Unmaximize/Restore/Center`、
  `SetOpacity`、`SetHasShadow`、`SetIgnoreMouseEvents`、`SetContentProtection`、`SetVibrancy`、
  `SetActiveAppearance`、`SetWindowButtonsTheme`、`SetProgressBar`、`FlashFrame`、`SetAspectRatio`、
  `SetSkipTaskbar`、`SetVisibleOnAllWorkspaces`、`SetMenu`、`SetAutoHideMenu`、`TitleBar`、`StartDrag`、
  `PlaceFlyout`。
  尺寸由页面决定（`#mygo` 元素撑多大窗口就多大），`WindowOptions` 里的尺寸/位置/标题栏选项无效，
  最后一个窗口的标题就是页面标题（`docs/ui/browsers.md`）。
  hufu 目前有 **12 处 `mygo.NewWindow`**（审批、auth、hostkey、编辑器、设置、分组、健康…）。
  在浏览器里这些窗口会全叠在最上面 → 建议浏览器版**放弃多窗口**，改成单窗口内的 overlay/面板；
  或者接受叠层，但视觉与桌面不再一致（这条会撞「现有 GUI 视觉不许改」——那只约束桌面，浏览器版是新的）。
- **全屏/可见性**：`window.go:149-219` 的 `Show/Hide/Focus/Blur/SetFullScreen/Close` 在浏览器里
  基本对应元素的显隐与 `requestFullscreen`；标题栏、拖拽窗口位置都无从谈起。
- **应用级**：`web.go:229-260` 的 `Hide/Unhide/SetBadge/Bounce/ShowAboutPanel/SetDockMenu/
  SetActivationPolicy` 均为空实现（`IsHidden/IsActive` 读的是 `document.hidden` / `hasFocus`）。

### 3. 浏览器里能用、或行为不同的

- **能用**：`Dialog.Message`（`web.go:367+`，用 `alert`/`confirm`）、`Shell.OpenExternal`（开新标签页）、
  文件拖入（`internal/web/files.go`：浏览器不给路径，后端自己读字节并挂到 `/mygo-drop/<n>/<name>`，
  `os.Open`/`os.ReadFile`/`os.Stat`/`os.ReadDir` 对这些路径能读）、剪贴板文本（借 copy/paste 事件）、
  右键菜单（HTML）、主题与无障碍偏好（`matchMedia`）、hash 路由历史、无 WebGL2 时退回 2D canvas。
- **不同**：`IsDark`/`Preferences` 读浏览器的 `matchMedia`，页面可以用 `data-mygo-theme` 覆盖；
  文本靠浏览器的 `fillText` 画（不做亚像素抗锯齿）；系统字体用 `system-ui`。

### 4. 对 hufu-ssh 的具体含义

- 文件选择（12 处 `Dialog.Open/Save`）在浏览器里一定废。正解不是模拟文件对话框，而是让**服务端**
  选路径（GUI 既然变成 mux 客户端，路径本来就属于服务端那侧），或者
  `<input type=file>` + 下载（上传用拖入即可）。
- 通知在浏览器里静默降级（已有 `NotificationsSupported()` 判断），可接受。
- 多窗口是浏览器版最大的视觉/交互改动点，建议一开始就定「浏览器版单窗口」。
- 托盘与全局快捷键 hufu 未使用，无需处理。

---

## 三、构建链现状（`make wasm` 与 `internal/webui`）

- `make wasm` → `scripts/buildwasm`：
  - `GOOS=js GOARCH=wasm go build -trimpath -ldflags "-s -w -X internal/version.Value=<VERSION>" -tags mygo_noinspector .`
  - 未压缩产物留在 `build/web/`（`hufu-ssh.wasm`、`wasm_exec.js`，gitignore，看体积/调试用）。
  - 内嵌产物进 `internal/webui/dist/`：`hufu-ssh.wasm.gz`、`wasm_exec.js.gz`（gitignore）。
  - `internal/webui/dist/index.html`（手写外壳，**入 git**）是页面本体。
- 实测体积（windows/amd64，go1.27.3，**含 web-term，当前 main**）：`make wasm` 报
  wasm 45.96 MiB raw / 11.58 MiB gzip，`wasm_exec.js` 16.59 KiB / 4.24 KiB，`index.html` 2.85 KiB，
  **二进制里内嵌约 11.59 MiB**。web-term 之前是 wasm 44.80 MiB raw / 11.34 MiB gzip、内嵌 11.35 MiB
  （探针二进制实测内嵌前后 18,265,600 → 6,366,720 字节），也就是 web-term 让内嵌部分涨了约 0.24 MiB。
- `internal/webui` 的签名：

  ```go
  package webui

  func FS() fs.FS            // 根上: index.html, wasm_exec.js, hufu-ssh.wasm
  func Built() bool          // 两个产物都在 → true
  func Encoding(name string) string // 被 gzip 的两个名字 → "gzip"，其余 ""
  ```

  约定：`FS()` 里 `hufu-ssh.wasm` / `wasm_exec.js` 这两个**名字**返回的是 gzip 字节，
  `Encoding(name)` 说要用哪个 `Content-Encoding`（浏览器自己解压，页面不用改：
  `wasm_exec.js` 与 `fetch("/hufu-ssh.wasm")` 都照常）。
  `http.FileServerFS(webui.FS())` 直接可用：`/` 回 index.html，`/index.html` 301 到 `./`，
  `/nope` 404；Go 的 mime 内置表里 `.wasm → application/wasm`（`GOROOT/src/mime/type.go:116`）。
  包内**不 import net/http**（import 它会给 wasm 主程序多加约 2.3 MB，见 `docs/architecture.md`）。

  **`FS()` 返回的值还实现了可选接口** `Encoding(name string) string`（包级函数 `Encoding` 就是
  委托给它，两者不可能不一致）。这是给**不 import 本包**的服务器用的（`internal/webgate`
  就用接口断言取，见 `webgate.go` 的 `staticEncoding`）：它对**实际要服务的那条路径**问一句，
  非空就设 `Content-Encoding`。名字带不带前导 `/` 都接受（内部按 `path.Clean` 归一化）。
  少了这个接口，浏览器拿到 gz 字节却没有 `Content-Encoding`，`WebAssembly.instantiate` 会
  报 magic word 错（`1f 8b` 不是 `00 61 73 6d`）。

- **外壳里对两个产物的引用是根绝对路径**：`<script src="/wasm_exec.js">`、`fetch("/hufu-ssh.wasm")`。
  原因：`internal/webgate` 对**没有扩展名的路径**回落 index.html（SPA 深链，如 `/sessions/3`），
  那一路开下去页面落在 `/sessions/3`，相对写法会被请求成 `/sessions/wasm_exec.js`（有扩展名，
  不再回落）→ 404，页面直接死。根绝对路径在任何路由下都指向 `/wasm_exec.js`。
  前提：webgate 的静态 handler 挂在站点根（它就是这样：`serveStatic` 按 `r.URL.Path` 取名字）。
  若以后把它罩到前缀下（`http.StripPrefix`），外壳的这两处要跟着改成带前缀的绝对路径。

- 与 wire 的 webgate@5859c48 做过端到端探针（临时 worktree，真的 wasm gz + 真的 shell）：
  `GET /hufu-ssh.wasm` → 200 / `Content-Encoding: gzip` / `Content-Type: application/wasm` /
  有 `Content-Length`，body  gunzip 后前四字节是 `00 61 73 6d`；`GET /wasm_exec.js` → 200 + gzip；
  `GET /sessions/3` → 200 `text/html` 且外壳引用的是 `/wasm_exec.js` 与 `/hufu-ssh.wasm`；
  `GET /` → 200 且带 `id="mygo"`；`GET /sessions/wasm_exec.js` → 404（这正是相对路径会踩的坑）。

- 原先主程序在浏览器里差的两步（都已实测修好）：

  1. `internal/update/update_js.go`：浏览器构建没有更新器，`StartupCheck` 直接返回 `ErrUnsupported`（不碰网络、磁盘与
     `os.Executable()`）。
  2. `internal/ipc/endpoint_js.go`：`defaultEndpoint` / `listen` / `dial` 都返回 `ErrNoLocalEndpoint`（浏览器里没有本地端点，
     也不去调 `os.Getuid` / `os.TempDir`），浏览器的 mux 连接走 `internal/webgate` 而不是本地 socket。

  浏览器里的终端已经实现（第一节、`docs/web-term.md`）；仍缺的是**真浏览器里的端到端验证**，详见第四节。

---

## 四、`serve --web` 怎么连

前提：跑过 `make wasm`（否则二进制能起、页面会告诉你前端未构建）。

1. 服务端机器上起 `hufu-ssh serve --web`（默认监听 `127.0.0.1:7444`；换地址用 `--web-addr`，非回环地址要再加
   `--allow-remote`，启动日志会警告 token 在 `ws://` 上是明文，请在前面套 TLS）。`--web-addr` 不给 `--web` 会被拒绝。
   **Windows**：`make build` / `make desktop` / `make package` 的 `hufu-ssh.exe` 是 windowsgui 子系统，在 mintty / PowerShell / cmd 里
   看不到 `serve` 的 stdout，而且启动时要主密码时读不了终端（`term.ReadPassword` → `read passphrase: Access is denied`）——
   要控制台就用 `make cli` 编出的 `build/hufu-ssh-cli.exe`（控制台子系统，同样内嵌终端库；手工
   `go build -o build/hufu-cli.exe .` 也能用但不内嵌终端库）；用 windowsgui 二进制时看日志用
   `hufu-ssh serve --web > serve.log 2>&1 &` 再 `tail -f serve.log`，主密码走环境变量
   `HUFU_MASTER_PASSWORD=… hufu-ssh serve --web > serve.log 2>&1 &`。
2. 给浏览器签一个令牌：`hufu-ssh server web-token --device NAME --kind desktop|cli|agent|ai|mcp --caps a,b [--data-dir DIR]`。
   它把设备写进台账（`server.json`），只把 token 的 SHA-256 存进 `<data-dir>/web-tokens.json`（0600），token 只在
   签发时打印一次；同名设备再签发就是轮换（旧 token 失效）。`hufu-ssh server device revoke <id>` 吊销后，下
   一次 WebSocket 升级就拒。（Windows 上同样看不到它的 stdout：`> token.txt 2>&1` 再 `cat token.txt`，或用 `make cli`
   编出的控制台子系统 `build/hufu-ssh-cli.exe`（手工 `go build -o build/hufu-cli.exe .` 也可，但不内嵌终端库）。）
3. 浏览器打开 `http://127.0.0.1:7444/?access_token=<token>`（静态页面不需要 token，页面再拿地址上的
   `?access_token=` 去连 `/mux`；非浏览器客户端也可以用 `Authorization: Bearer <token>` 或 `?token=`）。
4. 服务端对每条浏览器连接做的事：解析 token → 回台账查设备 → 拿台账里的 kind / caps 当身份（**永远不是本地 socket 的
   `kind=local`**）→ 以 `local=false` 服务这条 mux 连接。后果：`unlock` 受 `allow_remote_unlock` 管（没有本地例外）、
   `create` 被拒；来源按设备 kind 算（`desktop` → `gui`，其余 → `cli`），hello 里的客户端名字不参与。
5. 浏览器里现在能走通的是页面加载 + WebSocket `/mux` 的传输与 mux 客户端 + **终端**（`internal/vtscreen` + `termweb_js.go`，
   渲染 / 键盘 / resize；v1 无选区 / 复制、无鼠标上报、无超链接、无粘贴、无光标闪烁，端到端仍待真浏览器验证）；
   桌面能力（对话框 / 本地 shell / 本地文件 / 自更新）在 `internal/gui/clientenv_js.go` 里明确报错。

静态页面的探针结果见第三节末尾（不是真浏览器端到端）；真浏览器里的端到端还没验证。
