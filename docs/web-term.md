# 浏览器里的终端（web-term）：设计、契约与分期

作者：wasm（分支 `agent/wasm-hufu-ssh`）。基准：main @ `ab810a2`（批 9 已合）。
配套文档：`docs/web-frontend.md`（浏览器前端现状、mygo js 后端缺口、构建链）。

本文出设计与契约；1b/1c/1d 后来由 gui-switch 在 `internal/gui` 落地（见上「实施状态」）。读完代码的事实都带 file:line。

> **实施状态（main@ab5d38b）：路 2 已实现并合入 main。** 1a `internal/vtscreen`（bcfae37 / 76c92e7）、
> 1d 接缝 `internal/gui/termwidget.go`（642a2c1）、1b/1c 浏览器控件 `internal/gui/termweb_js.go`（ef74399，
> G1–G4 修在 4cb2f24 / 9012c9e）。1c 的键编码最终在 `internal/gui/termkeys.go`（纯映射 + `bracketedPaste`，
> 按 #213 的约定留在 gui，没搬进 vtscreen），样式 / 可见行映射在 `termview.go`；桌面侧 `termwidget_desktop.go`
> 包回 mygo 的终端，**渲染路径未变**。v1 只有渲染 + 键盘 + resize（含 2000 行回滚、DSR/DA 回复、SyncOutput 攒帧、
> 标题）：无选区 / 复制、无鼠标上报、无超链接、无粘贴（`bracketedPaste` 帮手已备，`InputCommand "paste"` 未接）、
> 无光标闪烁；**浏览器端到端仍未在真浏览器里验证**。体积：`make wasm` 现在 45.96 MiB raw / 11.58 MiB gzip
> （连同 `wasm_exec.js` 共内嵌 11.59 MiB；实现前 44.80 / 11.35）。下面正文是设计期的文档，未改到的部分读作历史。

---

## 0. 一句话结论

**推荐路线：浏览器自带 VT 解析器**（我们自己在仓库里写，编译进 wasm；服务端一个字节都不改，继续只发
`session.out` 原始字节）。理由不是"服务端渲染不好"，而是三条硬事实：

1. 架构上 emulator 本来就在客户端（`internal/daemon/sessions.go:4-6`：*the server holds the PTY and the
   SSH channel, the client holds the terminal emulator*）；
2. 客户端的其它功能（`termcmd` 本地命令层、completer、AI 上下文）读的就是**客户端这块屏**，
   并且会**往这块屏里画**（`internal/termcmd/term.go:476/481/489/545/676` 的 `Feed`）；把屏搬到服务端，
   这些功能要么跟着搬，要么掉。
3. 「服务端用 mygo 的 terminal 插件跑终端、把**屏幕网格**序列化给浏览器」**今天做不出来**：
   mygo 的 terminal 插件**不导出**任何格子/行接口（只有 VT 字节或纯文本，见 §2.1）。

代价要认：我们要自己写一个 xterm-256color 子集的 emulator（估 1.5–2.5k 行 + 测试），
并且产品里会同时存在两个 emulator（桌面：ghostty；浏览器：我们的）。后者的风险用
**对着 ghostty 的差分测试**压住（§6.3）。

---

## 1. 现状（读代码得到的事实）

### 1.1 会话协议已经是 mux 客户端（不需要新协议）

| 环节 | 位置 | 说明 |
| --- | --- | --- |
| 开壳 | `internal/gui/sessionclient.go:75` | `session_open {host, cols, rows}` → `{session: id}`，本连接持有写租约 |
| 收流 | `sessionclient.go:88` | `OpenStream(id)`，流名 `session.out` / `session.closed`（`internal/wire/const.go:36-37`） |
| 补屏 | `sessionclient.go:89` | `attach_session {session, since_seq}`，重放 ring |
| 输入 | `sessionclient.go:147` | `session_input {session, data}`（按队列顺序发，不等回包） |
| 改尺寸 | `sessionclient.go:238` | `session_resize {session, cols, rows}` |
| 关/租约 | `sessionclient.go:117` | `session_close`；`session_lease` |
| 服务端 | `internal/daemon/sessions.go:44-49` | 只认 `ptySession`（Read/Write/Resize/Close），**没有任何 emulator** |
| 重放缓冲 | `sessions.go:26` | `sessionRingCap = 256 << 10`（256 KiB），按字节偏移 `since_seq` 补 |
| 数据形状 | `sessionclient.go:197` | `session.out` 的 payload 是 base64 的 JSON 字符串，解出来就是**原始 PTY 字节** |

`sessionclient.go:155` 的 `Read` 把这些字节直接交给 mygo 的终端控件；这就是桌面的全部路径。

### 1.2 浏览器今天为什么没有终端 tab

- `internal/gui/terminal.go:215` `terminal.New(opts)` → mygo `plugins/terminal/terminal.go:610-612` 先 `Load()`；
- `plugins/terminal/library.go:30-34`：`vt.Supported == false` 时返回 `terminal: not supported on js/wasm`；
- `vt.Supported` 在 `plugins/terminal/internal/vt/ffi_other.go:8` 是 `false`（js/wasm 命中
  `!(darwin…) && !(linux…) && !(windows…)` 那一支）；libghostty-vt 是原生库，靠 purego dlopen（`ffi.go:1-30`）。
- 结果：`attachTerminal` 返回 false，tab 变 `tabFailed`（`terminal.go:217-221`），屏上就是那行错误。

### 1.3 窗口从终端控件上用到的东西——只有这些

`grep` 全仓（非测试）：`internal/gui` 里对 `tb.term` 的成员调用只有

```
Feed  Text  Size  SetTheme  Dir  Close
```

加两个包级调用 `terminal.View(c.Key("term"), tb.term)`（`terminal.go:646`、`detached.go:241`）、
以及构造时传进去的回调 `Options.OnTitle / OnExit / OnKey / Conn`（`terminal.go:196-215`、`termcmd.go:254-255`）。

这就是要做的接缝（§3.1）。

### 1.4 客户端还有谁在读这块屏（以及**往屏里画**）

| 消费者 | 位置 | 要什么 |
| --- | --- | --- |
| `termcmd` 本地命令层 | `internal/gui/termcmd.go:20-24` `screen` 接口 | `Feed([]byte)` / `Text() string` / `Size()` |
| 同上，本地渲染 | `internal/termcmd/term.go:476/481/489/545/676` | **`Feed` 往屏上画**（本地命令的提示/输出/擦行）——屏必须是我们能写的 |
| 同上，吞键 | `term.go:303-335` `Typed` | 命令执行期间键入被吞（不进 PTY），靠本地回显给用户看 |
| completer 浮层 | `internal/gui/completer_overlay.go:236` | `Size()`（锚点按格算） |
| AI 上下文 | `internal/gui/ai_context.go:95/123/131` | `Dir()`、`Size()`、`Text()`（取末尾几行） |

**这一张表是选型的决定性论据**：屏在客户端 → 这些都照旧；屏搬到服务端 → `Feed` 没有落处，
`Text()` 要等一个来回，`taken` 的键入本地没有回显（桌面是靠 `Feed` 画的）。

---

## 2. 三条路（+ 一条中间路）的比较

### 2.1 路 1：服务端渲染（daemon 用 mygo 的 terminal 插件跑 emulator，把**屏幕网格**发给浏览器）

**今天做不到，缺一个 mygo 没导出的接口。** 我逐个文件查了 `plugins/terminal` 的公开 API（v0.11.1）：

| mygo 导出 | 位置 | 形态 |
| --- | --- | --- |
| `(*Terminal).Text() string` | `terminal.go:1088` | 纯文本（无样式、无位置，软换行已接回） |
| `(*Terminal).Snapshot() []byte` | `terminal.go:1124` | VT 全量（重连用） |
| `(*Terminal).History() []byte` | `mirror.go:860` | VT 全量（到光标为止） |
| `(*Mirror).Frame() ([]byte, bool)` | `mirror.go:103` | VT 增量 |
| `(*Terminal).Size() (cols, rows)` | `terminal.go:1080` | 尺寸 |
| `(*Terminal).Search / SearchStatus / HoveredLink` | `search.go:44/111`、`view.go:1240` | 搜索/链接（要 view 或已解析文本） |

**没有任何导出能拿到行/格**：`Cell`、`Style` 都在 `plugins/terminal/internal/vt/render.go:258 / :336`，
是 internal 包，app 拿不到；`Terminal` 也没有 `Rows()`/`Grid()`/`Cursor()` 之类的方法。

所以要走路 1，只有两种可能：
- **(a) 请上游导出网格**（一行事的改动量，但不在我们手里，排期不可控）；
- **(b) 我们在 daemon 里自己写 emulator**——那已经不存在"复用 mygo/ghostty"的好处了，见下面的代价。

就算上游给了，路 1 还有四个代价：
1. **`Feed` 没落处**（§1.4 的表）：本地命令层要么跟着搬到服务端（大改），要么在浏览器再养一块屏（两块屏）。
2. **双状态**：桌面每个 tab 自己有一份 ghostty 状态；服务端再养一份，两者对同一个 session 的屏未必一致，
   重连/接管（`session_lease`）会多出"谁的屏为准"的问题。
3. **daemon 要带原生库**：`terminal.New` 需要 libghostty-vt（`library.go:30-56`，未内嵌时会下载并校验
   sha256）。`hufu-ssh serve` 跑在什么机器上都得有这份 .so/.dll（`internal/vtlib` 只给了
   windows/linux/darwin amd64+arm64），并且每个 session 一份 emulator 内存（mygo 默认 scrollback 10 MB）。
4. **协议多一条表示**：`session.out` 是原始字节，再加一条网格表示，两份得一直对得上；网格比 VT 字节大
   （一节 80×24 的行级 diff 用 6 字节/格编码，满屏滚动 ≈ 11 KB，同样内容 VT 字节通常 < 2 KB）。

### 2.2 路 2：浏览器自带 VT 解析器（**推荐**）

服务端什么都不改，浏览器拿 `session.out` 的原始字节，自己解析成网格，自己用 mygo 的 `ui` 画。

- 不加协议、不加 op、不加流；`attach_session`/`since_seq`/ring 的语义原样用。
- `Feed/Text/Size` 都在本地天然成立 → §1.4 那一张表**一行不用改**。
- 桌面视觉零变化（桌面继续走 mygo 的控件，我们只动接缝的类型）。
- daemon 不需要原生库；`serve` 能在任何 Go 能跑的机器上服务浏览器。
- wasm 只涨代码（当时估 +150–250 KB gz，相对当时 11.35 MiB 可忽略；实测内嵌 11.35 → 11.59 MiB，涨 0.24 MiB）。
- 代价：自己写 emulator（§3.2 的范围），且与 ghostty 有行为分歧风险 → 差分测试（§6.3）。

### 2.3 路 3：给 mygo 的 terminal 加 js 渲染路径（**不可行**）

libghostty-vt 是 Zig 编出来的原生库，没有 wasm 构建；`ffi.go` 那一层是 purego（dlopen + 函数指针），
在 js/wasm 上根本不成立（`ffi_other.go:8-22` 是它的反面）。要走这条路 = 上游把 libghostty-vt 编成
wasm32 + 把 FFI 换成 syscall/js/imported funcs + 处理幽灵任务（线程）模型，且产物还要再胖几 MB。
**现在不可行**，也不是我们该做的事；若上游哪天做了，浏览器这边可以整体换回 ghostty。

### 2.4 中间路 A′：服务端用 ghostty 出 VT，浏览器只解"它发的那一小撮"

服务端跑 `terminal.Terminal`（真实 ghostty），attach 时发 `Snapshot()`，之后发 `Mirror.Frame()`；
浏览器只解析 ghostty 自己编码出来的 VT 子集（画行 + SGR + 光标 + 模式 + OSC 4/10/11/12/52/133）。

- 优点：**浏览器侧解析器小得多**（不必处理:行编辑、滚动区、字符集、制表位、各种程序的花式输出），
  保真度等于 ghostty（同一个 emulator 在算屏）。
- 缺点：§2.1 的四个代价**全都在**（`Feed`、双状态、daemon 带原生库、新流），此外还要在帧里带模式
  才能让浏览器编键。**只有"上游导出网格"这条路真的落地、且我们决定把屏搬到服务端时才值得走。**

### 2.5 结论

| 路线 | 服务端改动 | 客户端改动 | 保真度 | 何时选 |
| --- | --- | --- | --- | --- |
| 路 2（推荐） | 无 | emulator + 视图 + 键编码 | 我们自己写，靠差分测试压 | **现在，立刻能开工** |
| 路 1 | 大（上游接口或自写 emulator + 新流 + 原生库） | 视图 | 用 ghostty | 只有"服务端权威屏"成为需求（手机/CLI 接管）时 |
| 路 3 | 上游 | — | ghostty | 上游做了 wasm 版再说 |
| A′ | 中（emulator + 新流 + 原生库） | 小解析器 | ghostty | 路 1 的省钱版，前提同上 |
| 应急（不推荐） | 无 | 剥转义直接出文本 | 差 | 只想先"看见点东西" |

---

## 3. 路 2 的施工设计

### 3.1 接缝（`internal/gui`，机械改动，不碰视觉）

> **实际落地的接口**（`internal/gui/termwidget.go`）：`termWidget` 内嵌 `screen`（`Feed` / `Text` / `Size`）再加
> `Dir` / `SetTheme` / `Close` / `View(c *ui.Context, key string)`；工厂是
> `var newTermWidget func(opts TermOptions, invalidate func()) (termWidget, error)`（多了 `invalidate`，桌面实现忽略它）。
> 浏览器侧工厂就在 `termweb_js.go`（`init()` 里 `newTermWidget = newWebTerm`），没有单独的 `termwidget_js.go`；
> 跳平台的样式 / 可见行映射在 `termview.go`、键编码在 `termkeys.go`。下面为设计稿。

```go
// termWidget 是窗口对终端控件的要求：桌面是 mygo 的控件（termwidget_desktop.go），
// 浏览器是 vtscreen 的（termweb_js.go）。
type termWidget interface {
	Feed([]byte)                                   // 本地输出（termcmd 画屏）
	Text() string                                  // 屏 + 回滚的纯文本
	Size() (cols, rows int)
	Dir() string                                   // OSC 7
	SetTheme(light, dark *terminal.Theme)
	Close() error
	View(c *ui.Context) ui.Element                 // 自己画自己
}
```

- `termwidget_desktop.go`（`//go:build !js`）：`type mygoTerm struct{ t *terminal.Terminal }`，
  `View(c)` 就是 `terminal.View(c, m.t)` → **桌面渲染路径一字未改**；
  `newTermWidget(opts terminal.Options) (termWidget, error)` 返回它。
- `termweb_js.go`（`//go:build js`）：`newWebTerm` 建浏览器控件（§3.3）并把自己注成 `newTermWidget`，
  **不** import `plugins/terminal`（那包的胶水在 js 上没用，省字节）。
- `terminalTab.term` 的类型 `*terminal.Terminal` → `termWidget`（`terminal.go:57`）；
  `terminal.View(c.Key("term"), tb.term)` → `tb.term.View(c.Key("term"))`（`terminal.go:646`、`detached.go:241`）。
- `warmTerminalLibrary()`（`terminal.go:683`）在 js 上变成空操作（浏览器没有原生库要下载）。

改动量：~60 行，都是类型与工厂；`Feed/Text/Size/SetTheme/Dir/Close` 的调用点一行不动。

### 3.2 新包 `internal/vtscreen`（emulator 本体，纯 Go，无第三方依赖）

```
internal/vtscreen/
  screen.go    网格、光标、滚动区、备屏、回滚 ring、模式位、Text()/Lines()
  parser.go    VT 状态机（UTF-8、C0、CSI、OSC、DCS、ESC）、DSR/DA 答复
  sgr.go       颜色与属性（16 色 / 256 色 / truecolor、inverse、underline…）
  style.go     Style / Cell / Line / Cursor / Modes 这些给窗口看的类型
  color.go     Color（default / 索引 / RGB）与 256 色调色板
  width.go     East Asian Wide + 组合字符 + emoji 的宽度表
  charset.go   DEC 图形字符集（ESC ( 0 的制表符）
  keys.go      键 → 字节（DECCKM、应用键区、bracketed paste、鼠标）  ← 1c（最终落在 internal/gui/termkeys.go，没搬进本包）
  theme.go     xterm 调色板 ↔ hufu 的 terminal.Theme                  ← 窗口侧的事（Color.Resolve 已够）
  *_test.go    单测 + 录制回放 + 差分（§6）
```

**阶段 1 要实现的范围（"只读渲染 + 键盘输入 + resize"，跑得动 bash/vim/htop/tmux）：**

| 类别 | 序列 |
| --- | --- |
| C0 | `CR LF BS TAB BEL`（其余丢弃），`ESC 7/8`(DECSC/DECRC)、`ESC D/M/E`(IND/RI/NEL)、`ESC c`(RIS)、`ESC # 8`(DECALN)、`ESC = / >`(应用键区) |
| 光标 | `CUU CUD CUF CUB CUP/HVP CHA VPA CNL CPL` |
| 擦除 | `ED 0/1/2/3`、`EL 0/1/2`、`ECH` |
| 插入删除 | `ICH DCH IL DL`、`SU SD`、`DECSTBM`（滚动区，vim/tmux 要用） |
| 换行 | `DECAWM`（含延迟换行）、`IRM`(4，便宜就带上) |
| SGR | `0 1 2 3 4 7 8 9`、`22-29`、`30-37/39`、`40-47/49`、`90-97/100-107`、`38;5;n`/`48;5;n`、`38;2;r;g;b`/`48;2;r;g;b` |
| 私有模式 | `25`(光标)、`1`(DECCKM)、`7`、`47/1047/1049`(备屏，含存/取光标)、`1048`、`2004`(bracketed paste)、`2026`(synchronized output：先攒帧再刷)、`12`；`1000/1002/1003/1006/1016` **只记状态**（鼠标留阶段 2） |
| 字符集 | `ESC ( 0` DEC Special Graphics / `ESC ( B`（`dialog`、`tput smacs` 还在用；一张 32 项的表） |
| OSC | `0/1/2` 标题 → `OnTitle`；`7` cwd → `Dir()`；其余（含 `1337`/kitty 图像）**整段吞掉** |
| DCS/APC/PM | 整段吞到 ST（程序发 sixel 等时不能把流解坏） |
| 文本 | UTF-8、宽字符（两格）、组合符（贴到前一格）、emoji 宽 2 |

**阶段 2（日常可用）**：鼠标上报（1000/1002/1003/1006/1016）、bracketed paste 的多行确认、
OSC 52 剪贴板（写要用户手势/确认）、OSC 133 提示符标记（completer 锚点）、`ESC ]8` 超链接、
搜索（回滚里找 + 高亮）、滚轮/滚动条 + "用户上滚时不强制拉底"、光标闪烁、`OSC 4/10/11/12` 调色。
**不做**：行内图像（占位）、reflow（改动小但易错，放阶段 3）、六线/kitty 键盘协议（阶段 3）。

### 3.2.1 已交付的 API（1a 实现，`git log -- internal/vtscreen`）

包 `github.com/nonex-code/hufu-ssh/internal/vtscreen`，纯 Go，不 import mygo（将来搬到 daemon 也不带窗口依赖）。
1b/1c 的窗口视图直接用下面这些：

```go
func New(cols, rows int) *Screen            // 空屏：光标左上、DECAWM 开、滚动区整屏
func (s *Screen) Feed(p []byte)             // 喂程序输出；序列/rune 可在任意字节处被切断
func (s *Screen) Resize(cols, rows int)     // 改尺寸（不 reflow；超出裁掉、不足补空行）
func (s *Screen) Size() (cols, rows int)
func (s *Screen) Text() string              // 屏+回滚，软换行接上、行尾空格去尾（= mygo 的 Terminal.Text()）
func (s *Screen) Lines() []Line             // 回滚行 + 屏幕行，最旧在前；最后 Size().rows 行是屏幕
func (s *Screen) Scrollback() int           // Lines() 里屏幕上方有几行
func (s *Screen) Cursor() Cursor            // X, Y（0 基，Y 是屏幕行）、Visible、Shape
func (s *Screen) Modes() Modes              // AppCursorKeys/AppKeypad/Wrap/Insert/AltScreen/BracketedPaste/
                                            // FocusEvent/MouseMode/MouseSGR/MousePixels/SyncOutput/CursorBlink
func (s *Screen) Title() string             // OSC 0/1/2
func (s *Screen) Dir() string               // OSC 7（file://host/path → path，已做 %XX 解码）
func (s *Screen) SetReply(func([]byte))     // DSR(6n)/DA(c) 的答复写哪儿（接到 Conn 写队列）；不设就丢
func (s *Screen) SetScrollback(n int)       // 回滚上限，默认 2000 行
```

画格子用的（`Lines()` 的元素）：

```go
type Line struct {
	Cells   []Cell   // 长度 = cols
	Wrapped bool     // 软换行：下一行是同一逻辑行的续
}
func (l Line) Text(x int) string            // 该格的 grapheme：rune + 组合符；空格/空白 → " "

type Cell struct {
	Rune  rune   // 0 = 空白（也是宽字符的第二格）
	Width uint8  // 1 普通；2 宽字符（下一格 Width==3，画完宽字符后跳过）；3 宽字符的续格；0 空白
	Style Style  // FG, BG Color；Attr 位（Bold/Dim/Italic/Underline/Blink/Inverse/Hidden/Strike 各有方法）
}

type Color struct{ Kind ColorKind; Idx uint8; R, G, B uint8 }  // ColorDefault | ColorIndexed(0-15) | ColorRGB
func (c Color) Resolve(p *Palette16, def [3]uint8) (r, g, b uint8)  // 16 色走窗口的调色板，其余已解析成 RGB
```

窗口的典型用法（1b 要写的形状）：

```go
lines := scr.Lines()
top := len(lines) - rows                      // 屏幕上第一行
for y := 0; y < rows; y++ {
	ln := lines[top+y]
	for x := 0; x < cols; x++ {
		c := ln.Cells[x]
		fg := c.Style.FG.Resolve(&pal, themeFg)
		bg := c.Style.BG.Resolve(&pal, themeBg)
		_ = ln.Text(x)                        // 该格要画的字符串；c.Width==2 时画完 x++ 跳续格
	}
}
```

未做（留给阶段 2/3）：鼠标上报、OSC 52/133/8、调色 OSC 4/10/11/12、搜索、reflow、行内图像。
键编码（1c）已在 `internal/gui/termkeys.go` 实现（纯映射 + `bracketedPaste`，不在本包里；`vtscreen` 仍不管键）。

测试现状（1a 交付时跑过）：`go test ./internal/vtscreen/` 全绿；录制回放夹具 10 段
（2 段真机抓的 `ls --color` / `git log --color` + 8 段手写：bash 提示符、vim 编辑/退出、htop 两帧、
tmux 滚动区、dialog 框线、CJK/emoji、seq 回滚），golden `testdata/<name>.txt` 由 ghostty 生成；
`-update` 重写 golden；差分测试（`//go:build !js`）把同一批字节同时喂 mygo 的 ghostty 终端和本包，
比 `Text()`/`Size()`/`Title()`，在本机（有 libghostty-vt）全过；库不可用时 skip。

### 3.3 浏览器控件（`internal/gui/termweb_js.go`，已实现，446 行）

> 本节是设计稿；实际实现比下面多了：一把 `sync.Mutex` 串住 `vtscreen` 的全部访问、`View` 调 `TextCaret`（让 mygo 投递
> `InputText` / `InputCompose`）、`pendingKey`（一键只答一次：普通打字键只在 `InputText` 里发、不再包 2004）、
> `InputKeyUp` 清 pendingKey（不吞输入法提交）、`InputScroll` 看回滚（最多 2000 行）、100 ms 去抖 resize。

构造：`newTermWidget(terminal.Options)`，读 `opts.Conn`（就是 `sessionShell`，`sessionclient.go:57`
那个实现了 Read/Write/Resize/UseTheme 的东西）。起一个 goroutine 读字节 → `screen.Write(buf[:n])`
→ 标脏；另有一个 16 ms 的合并器把「有变化」变成一次 `a.invalidate()`（mygo 每帧重建视图，脏了才会画）。
`Write`/`Resize`/`UseTheme` 直接转发给 `opts.Conn`（键的字节走进 `shellConn` 的写拦截，
`termcmd.go:240` 那层照旧生效）。

**画**（`View(c)`）：

```go
ui.Box(c).Focusable().FocusRing(false).Clip().Label("Terminal").
	Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, bg, 0)                        // 主题背景（或透明：套用 opts.Transparent 的语义）
		for _, row := range visibleRows {       // 每行按样式切成若干段
			for _, run := range runs(row) {
				if run.bg != bg { p.Fill(rectOf(run), run.bg, 0) }
				p.RichText(x(run.col), y(row), size, ui.Span{
					Text: run.text, Font: mono, Size: size, Weight: w(run.attrs),
					Italic: run.italic, Underline: run.underline, Strikethrough: run.strike,
					Color: run.fg,
				})
			}
		}
		drawCursor(p, cursor)                   // 方块或 2 DIP 竖条，颜色取主题
	}).HandleInput(v.input)
```

- 用 `ui.Painter` 的 `Fill` + `RichText`（`ui/richtext.go:17` 的 `ui.Span` 有 Font/Weight/Italic/
  Underline/Strikethrough/Color/Background，够表达终端样式）；`Clip` 让滚动内容不溢出。
  这套在 mygo 的 js 后端上已验证能画（`docs/web-frontend.md` 的截图）。
- **等宽与对齐**：cellW 用与桌面同字号（13 DIP）下量 `M`（`p.MeasureText`）得到，段内靠等宽字体
  自然等距，段起点按 `col*cellW` 定位；宽字符占两格由 `vtscreen` 的宽度表决定。
- **字体**：桌面是 `monoFont`（JetBrains Mono，`internal/gui/assets/fonts`）。浏览器 v1 先用
  页面可用的等宽栈（`ui-monospace, Menlo, Consolas, monospace`）；要对齐桌面就在阶段 2 把
  JetBrains Mono 作为 webui 资源发出去并用 `ui.RegisterFont` 注册（浏览器里 `RegisterFont` 建
  FontFace，`docs/ui/browsers.md`：载入后重画）。
- **配色**：直接用 hufu 现成的 `terminalThemes(p.Terminal, p.Theme)`（`terminal.go:187`；切换时 `:244`）——
  浏览器与桌面同一套调色板，切主题时 `SetTheme` 收到同一对 `terminal.Theme`。
- **尺寸**：在布局里用元素 bounds / `cellW,cellH` 算 cols/rows；与上次不同就（去抖 ~100 ms）
  `Conn.Resize(cols, rows)` → `session_resize`。桌面同一条路（`termcmd.go:246-253`）。

**输入**（`v.input(ev ui.InputEvent) bool`，与 mygo 的 view 同一套事件）：

| 事件 | 处理 |
| --- | --- |
| `ui.InputKeyDown` | 先给 `opts.OnKey(mods, key)`（termcmd/completer 的门，`termcmd.go:255`）；被接走就什么都不发 |
| 同上（没被接走） | `vtscreen.Keys.Encode`：可打印键按文本走 `InputText`；方向/Home/End/Ins/Del/F1..F12 按 DECCKM 与应用键区；Ctrl+字母 → 控制字节；Alt 前缀 ESC |
| `ui.InputText` | 原样写（VS16/IME 合成结果也在内） |
| `ui.InputCompose` | IME：合成串写进 `InputText` 那条路；有合成时不上报按键 |
| `ui.InputPointerDown/Up/Move` | 阶段 1：拖选（本地选区 + Ctrl+C 走 `mygo.Clipboard`）；阶段 2 再按模式上报给程序 |
| `ui.InputScroll` | 滚回滚（本地）；程序开了鼠标上报时阶段 2 再转发 |
| 焦点 | `focused` 变化时写 `ESC[I`/`ESC[O`（模式 1004），与桌面一致 |

**重放/重连**：`attach_session{since_seq:0}` 会重放最多 256 KiB 字节（`sessions.go:26`）；
解析一遍是毫秒级。**已知缺口**：ring 被截断时（chunk 带 Gap）屏上会有洞，桌面今天也是忍着；
浏览器可以先接受，等有了 `session_screen`（§4）再改成"截断就向服务端要一次快照"。

### 3.4 内存与性能

- 回滚：按行 ring（默认 2000 行或 2 MB 取小者；可跟桌面 `Options.Scrollback` 对齐到"按字节 10 MB"，
  但浏览器里建议更保守），resize 时不做 reflow（阶段 3）。
- 帧合并：解析是 O(字节)；画只在脏了才画；页面上 `requestAnimationFrame` 节拍天然合帧。
- 模式 2026（synchronized output）阶段 1 就做，否则 `tmux`/`neovim` 重绘时会看到中间态闪烁。

---

## 4. 备选契约（若决定走服务端渲染，给 srv-ops）

只在"服务端权威屏"成为需求时才做。下面的契约与路 2 不冲突（同一个 `internal/vtscreen` 可以在
daemon 里跑），先放着，**未定**，由 coordinator 决定要不要派。

**op `session_screen`（一次性快照，无状态）**

```json
{"op":"session_screen","session":"<id>","why":"attach|truncated|resize"}
→ {"ok":true,"screen":{"seq":123456,"cols":80,"rows":24,"alt":false,"scrollback":142,
    "cursor":{"x":12,"y":4,"visible":true,"shape":"block"},
    "title":"user@host: ~","dir":"/home/user",
    "modes":{"decckm":true,"app_keypad":false,"bracketed_paste":true,"mouse":1002,"mouse_sgr":true,"pixel_mouse":false},
    "styles":[{"fg":"#c0c0c0","bg":"#000000","attrs":"b"}, …],   // 去重后的样式表
    "rows":["<base64: 每格 4 字节 rune + 2 字节 styleIndex>", …]}}
```

**流 `session.grid`（增量，可选；只发变化行）**

```
帧 = zlib( {seq, cursor, modes?, styles?, rows:[{y, cells:"<base64>"}]} )
```
- 节流：满 30 fps 或攒够 4 KB 发一帧；无变化不发；`2026` 同步区间内不发（服务端也要尊重）。
- 语义：`attach_session` 后先发一帧全屏；`session_resize` 后先发一帧全屏；`seq` 与 `session.out` 的
  字节偏移同源（便于客户端对齐"已看到哪里"）；`session.out` **保留**（CLI/无头消费者还要）。
- 编码：每格 6 字节（rune u32 LE + style u16 LE），样式表每帧最多带一次；宽度由 rune 决定
  （宽字符后跟一个"续格"占位，和网格模型一致）。

**谁改哪些文件**（若做）：`internal/daemon/sessions.go`（每 session 一份 `vtscreen`，喂 `pty.Read`
的字节；attach/screen/grid 三个入口）、`internal/proto/proto.go`（op 常量 + 白名单）、`internal/opcap`
（新 op 必须进表，fail-closed）、`internal/wire/const.go`（`StreamSessionGrid`）、
`internal/gui/sessionclient.go`（订阅 grid、termcmd 的 `Feed` 改走本地叠加层）、浏览器视图改画网格。
**我这边**（wasm）出 `internal/vtscreen`、视图与键编码。估计：服务端 1–1.5 天 + 客户端叠加层 0.5 天。

---

## 5. 分期与工作量（路 2）

**实施状态：1a / 1b / 1c / 1d 已交付并合入 main（见文首）；阶段 2 / 3 未做。**


| 期 | 内容 | 交付 | 估时 |
| --- | --- | --- | --- |
| **1a** | `internal/vtscreen`：网格+解析器+宽字符+SGR+光标/滚动区/备屏+OSC0/7+DCS 吞 + 单测 | 包 + 单测（含 vttest 子集与录制的 20~30 段真实输出） | 1.0–1.5 天 |
| **1b** | 浏览器控件：读 Conn、画（`ui.Box.Draw`）、光标、尺寸→`session_resize` | 浏览器里能**看**到 ssh 会话（只读） | 0.5–1.0 天 |
| **1c** | 键盘：`HandleInput` + 键编码（DECCKM/应用键区/Ctrl/Alt/bracketed paste）+ `OnKey` 门 | 能在浏览器里**用** bash/vim | 0.5 天 |
| **1d** | 接缝：`termWidget` 接口 + 工厂 + `terminal.View` 调用点 | `go build ./...` 与 js 构建都绿；桌面零变化 | 0.5 天 |
| **2** | 鼠标上报、滚轮回滚/滚动条、选区+复制、搜索、OSC 52/133/8、调色 OSC 4/10/11/12、字体内嵌、光标闪烁 | 日常可用的终端 | 1.5–2 天 |
| **3** | 行内图像（可只占位）、reflow、kitty 键盘协议、性能打磨 | 对齐桌面的长尾 | 按需 1–2 天 |

合计（到"日常可用"）：**约 4–6 个工作日**（一个人，含测试）。到"能用 bash/vim/htop"的 MVP：2–3 天。

建议 1d 与 1a 并行（接缝可以先落，`newTermWidget` 先在 js 上返回"未实现"的错，1b 再填）。

---

## 6. 验收与测试

1. **解析器单测**：每个阶段 1 的序列表一条用例（入什么字节、屏是什么、光标在哪）。
2. **录制回放**：把真实会话的 `session.out` 存成夹具（bash 提示符、`ls -la`、`vim` 打开/编辑/退出、
   `htop` 两帧、`tmux` 分屏、`mc`/`dialog` 的框线、中文/emoji），断言最终屏的 `Text()` 与行快照。
3. **差分测试（关键）**：同一段字节分别喂给 mygo 的 ghostty 终端（`terminal.New(Options{Conn: pipe})`
   + `Feed`，`go test` 在开发机/CI 上可加载 libghostty-vt）和 `internal/vtscreen`，比 `Text()` 与
   `Size()`。`//go:build !js`。不一致就是 bug（或明确记录为已知差异）。
4. **渲染冒烟**：`internal/gui` 的 js 构建 `GOOS=js GOARCH=wasm go build ./...` 绿；
   headless Edge 里跑一份静态夹具（不连服务端）断言行画出来了（沿用 `docs/web-frontend.md` 那套探针）。
5. **回归**：桌面 `go test ./internal/gui/...` 与视觉相关的用例不变（接缝不改桌面渲染路径）。
6. **尺寸与体积**：`make wasm` 的 wasm 体积增量 ≤ 300 KB gz（实测 +0.24 MiB，45.96 MiB raw / 11.58 MiB gzip）；浏览器帧耗时（解析 256 KiB 回放 < 50 ms）。

交付时实际跑过的：`go test ./internal/vtscreen`（含真的差分测试，全等）；`go test ./internal/gui`（含 termkeys / termview / termweb 的桌面测试）；`GOOS=js GOARCH=wasm go build ./...`。**真浏览器里的端到端仍未做。**

---

## 7. 风险与未决

- **保真度分歧**（最大风险）：两个 emulator 对同一段输出可能有细微差别。缓解：差分测试 +
  把"桌面为准"写进验收；发现差异先修解析器，不修就让桌面保持一致。
- **`Feed` 与远端输出交错**：本地命令层把字节喂进同一块屏，和远端字节按到达顺序交错——
  桌面就是这个语义，我们的解析器同样按序处理即可（同一块屏、同一个队列）。
- **256 KiB ring 截断**：重连后屏可能有洞（桌面今天也这样）。要么接受，要么做 §4 的 `session_screen`。
- **字体**：v1 用系统等宽字体，和桌面的 JetBrains Mono 会有字形/advance 差异；阶段 2 内嵌。
- **未决**：要不要现在就把 `internal/vtscreen` 也接进 daemon 的测试（为将来 §4 做准备）——不建议，
  等需求。

---

## 8. 参考（读过的代码）

- mygo `plugins/terminal/`：`terminal.go:610`（New→Load）、`:1080`（Size）、`:1088`（Text）、
  `:1124`（Snapshot）、`library.go:30-56`（Load/LibraryPath）、`mirror.go:71/103/860`（NewMirror/Frame/History）、
  `view.go:42-49`（`ui.Box.HandleInput`）、`:611-690`（输入事件）、`internal/vt/ffi_other.go:8`（Supported=false）、
  `internal/vt/render.go:258/336`（Cell/Style，internal）
- mygo `ui/`：`richtext.go:17`（Span 字段）、`paint.go:1769/1884/1994`（Fill/Text/Clip）、
  `docs/ui/drawing.md`、`docs/ui/browsers.md`
- hufu-ssh：`internal/gui/sessionclient.go`（会话协议客户端）、`internal/gui/terminal.go`（tab 与控件）、
  `internal/gui/termcmd.go`（`screen` 接口、`handleInput` 的门）、`internal/termcmd/term.go`（本地 Feed）、
  `internal/daemon/sessions.go`（ring/attach/lease）、`internal/wire/const.go`（流名）
- `docs/web-frontend.md`（浏览器前端现状与 mygo js 缺口）
