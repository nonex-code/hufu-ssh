package vtscreen

import "unicode/utf8"

// The parser's states. Bytes of a sequence may arrive in pieces, so the state
// lives on the Screen across calls to Feed.
type state uint8

const (
	stGround state = iota
	stEscape
	stEscInter // ESC with intermediate bytes, waiting for the final
	stCSI
	stOSC
	stOSCEsc // ESC inside an OSC: ST is ESC \
	stDCS
	stDCSEsc
)

// maxOSC is how much of an OSC payload is kept: a longer one (a copy, an
// image) is swallowed to its end and dropped.
const maxOSC = 4096

// parser is the sequence state machine: the scanning state and the bytes
// collected so far.
type parser struct {
	state   state
	inter   []byte // intermediates of the sequence being read (0x20-0x2F)
	private byte   // a private marker in a CSI: '?', '>', '!', '<', '='

	params  [][]int // the CSI parameters, each its own subparameters (':' splits)
	sub     []int   // the parameter being read
	val     int
	haveVal bool

	osc   []byte
	oscOK bool
}

func (p *parser) reset() {
	p.inter = p.inter[:0]
	p.private = 0
	p.params = p.params[:0]
	p.sub = p.sub[:0]
	p.val, p.haveVal = 0, false
	p.oscOK = true
}

// feed reads the bytes into the screen.
func (p *parser) feed(s *Screen, data []byte) {
	for len(data) > 0 {
		switch p.state {
		case stGround:
			b := data[0]
			switch {
			case b == 0x1b:
				p.reset()
				p.state = stEscape
				data = data[1:]
			case b < 0x20:
				s.control(b)
				data = data[1:]
			case b == 0x7f:
				data = data[1:]
			case b < 0x80:
				s.put(rune(b))
				data = data[1:]
			default:
				if !utf8.FullRune(data) && len(data) < utf8.UTFMax {
					// an incomplete rune: keep it for the next Feed
					s.pending = append(s.pending[:0], data...)
					return
				}
				r, size := utf8.DecodeRune(data)
				s.put(r)
				data = data[size:]
			}

		case stEscape:
			b := data[0]
			data = data[1:]
			switch {
			case b == '[':
				p.state = stCSI
			case b == ']':
				p.state = stOSC
				p.osc = p.osc[:0]
				p.oscOK = true
			case b == 'P' || b == 'X' || b == '^' || b == '_':
				// DCS, SOS, PM, APC: swallowed to ST
				p.state = stDCS
			case b >= 0x20 && b <= 0x2f:
				p.state = stEscInter
				p.inter = append(p.inter[:0], b)
			case b == 0x1b:
				// ESC ESC: the second starts a new sequence
			default:
				s.esc(b)
				p.state = stGround
			}

		case stEscInter:
			b := data[0]
			data = data[1:]
			switch {
			case b >= 0x20 && b <= 0x2f:
				p.inter = append(p.inter, b)
			case b == 0x1b:
				p.state = stEscape
			default:
				s.escInter(p.inter, b)
				p.state = stGround
			}

		case stCSI:
			b := data[0]
			data = data[1:]
			switch {
			case b >= '0' && b <= '9':
				if p.val < 1<<20 {
					p.val = p.val*10 + int(b-'0')
				}
				p.haveVal = true
			case b == ':':
				p.sub = append(p.sub, p.val)
				p.val, p.haveVal = 0, false
			case b == ';':
				p.sub = append(p.sub, p.val)
				p.params = append(p.params, p.sub)
				p.sub = nil
				p.val, p.haveVal = 0, false
			case b >= 0x3c && b <= 0x3f:
				if p.private == 0 {
					p.private = b
				}
			case b >= 0x20 && b <= 0x2f:
				p.inter = append(p.inter, b)
			case b >= 0x40 && b <= 0x7e:
				p.sub = append(p.sub, p.val)
				p.params = append(p.params, p.sub)
				s.csi(p, b)
				p.state = stGround
			case b == 0x1b:
				p.state = stEscape
			case b < 0x20:
				s.control(b)
			}

		case stOSC:
			b := data[0]
			data = data[1:]
			switch {
			case b == 0x07:
				s.osc(p.osc)
				p.state = stGround
			case b == 0x1b:
				p.state = stOSCEsc
			case p.oscOK:
				if len(p.osc) >= maxOSC {
					p.oscOK = false
					p.osc = p.osc[:0]
				} else {
					p.osc = append(p.osc, b)
				}
			}

		case stOSCEsc:
			b := data[0]
			data = data[1:]
			switch b {
			case '\\':
				s.osc(p.osc)
				p.state = stGround
			case 0x1b:
				// stay
			default:
				// not a string terminator: the ESC began a sequence
				p.state = stEscape
			}

		case stDCS:
			b := data[0]
			data = data[1:]
			if b == 0x1b {
				p.state = stDCSEsc
			}

		case stDCSEsc:
			b := data[0]
			data = data[1:]
			switch b {
			case '\\':
				p.state = stGround
			case 0x1b:
				// stay
			default:
				p.state = stDCS
			}
		}
	}
}

// param is the i-th parameter's first subparameter, or def when it is absent.
func param(params [][]int, i, def int) int {
	if i < len(params) && len(params[i]) > 0 {
		return params[i][0]
	}
	return def
}

// count is a parameter a movement or an amount uses: 0 or absent is 1.
func count(params [][]int, i int) int {
	n := param(params, i, 1)
	if n < 1 {
		n = 1
	}
	return n
}

// control handles a C0 control in the ground state.
func (s *Screen) control(b byte) {
	switch b {
	case '\b':
		if s.curX > 0 {
			s.curX--
		}
		s.wrapNext = false
	case '\t':
		s.tab()
	case '\n', '\v', '\f':
		s.lineFeed()
	case '\r':
		s.carriageReturn()
	case 0x0e: // SO: the graphics of G1
		s.shiftOut = true
	case 0x0f: // SI: back to G0
		s.shiftOut = false
	}
}

// esc handles a two-byte escape sequence.
func (s *Screen) esc(b byte) {
	switch b {
	case '7':
		s.saveCursor()
	case '8':
		s.restoreCursor()
	case 'D': // IND
		s.lineFeed()
	case 'E': // NEL
		s.carriageReturn()
		s.lineFeed()
	case 'M': // RI
		s.reverseIndex()
	case 'H': // HTS
		if s.curX >= 0 && s.curX < len(s.tabstops) {
			s.tabstops[s.curX] = true
		}
	case 'c': // RIS
		s.reset()
	case '=':
		s.modes.AppKeypad = true
	case '>':
		s.modes.AppKeypad = false
	case 'Z': // DECID
		s.send([]byte("\x1b[?1;2c"))
	}
}

// escInter handles an escape sequence with intermediates: the charset
// designators and the # sequences.
func (s *Screen) escInter(inter []byte, final byte) {
	if len(inter) == 0 {
		return
	}
	switch inter[0] {
	case '(':
		s.g0Graphics = final == '0'
	case ')':
		s.g1Graphics = final == '0'
	case '*', '+':
		// G2, G3: not used by the programs this terminal runs
	case '#':
		switch final {
		case '8': // DECALN: the whole screen of E
			for y := 0; y < s.rows; y++ {
				for x := 0; x < s.cols; x++ {
					s.writeCell(y, x, Cell{Rune: 'E', Width: 1, Style: s.style})
				}
			}
			s.setCursor(0, 0)
		}
	}
}

// csi handles a CSI sequence.
func (s *Screen) csi(p *parser, final byte) {
	params := p.params
	switch final {
	case 'A':
		s.curY = clamp(s.curY-count(params, 0), 0, s.rows-1)
		s.wrapNext = false
	case 'B', 'e':
		s.curY = clamp(s.curY+count(params, 0), 0, s.rows-1)
		s.wrapNext = false
	case 'C', 'a':
		s.curX = clamp(s.curX+count(params, 0), 0, s.cols-1)
		s.wrapNext = false
	case 'D':
		s.curX = clamp(s.curX-count(params, 0), 0, s.cols-1)
		s.wrapNext = false
	case 'E':
		s.curY = clamp(s.curY+count(params, 0), 0, s.rows-1)
		s.curX = 0
		s.wrapNext = false
	case 'F':
		s.curY = clamp(s.curY-count(params, 0), 0, s.rows-1)
		s.curX = 0
		s.wrapNext = false
	case 'G', '`':
		s.curX = clamp(count(params, 0)-1, 0, s.cols-1)
		s.wrapNext = false
	case 'd':
		s.curY = clamp(count(params, 0)-1, 0, s.rows-1)
		s.wrapNext = false
	case 'H', 'f':
		s.setCursor(count(params, 1)-1, count(params, 0)-1)
	case 'I':
		for i := count(params, 0); i > 0; i-- {
			s.tab()
		}
	case 'Z':
		s.backTab(count(params, 0))
	case 'J':
		s.eraseDisplay(param(params, 0, 0))
	case 'K':
		s.eraseLine(param(params, 0, 0))
	case 'L':
		s.insertLines(count(params, 0))
	case 'M':
		s.deleteLines(count(params, 0))
	case '@':
		s.insertCells(count(params, 0))
	case 'P':
		s.deleteCells(count(params, 0))
	case 'X':
		s.eraseCells(s.curY, s.curX, count(params, 0))
	case 'S':
		s.scrollUp(count(params, 0))
	case 'T':
		if len(params) <= 1 {
			s.scrollDown(count(params, 0))
		}
	case 'b':
		// REP: the last character again
		if s.haveLast {
			if ln := &s.lines[s.top+s.lastY]; s.lastX >= 0 && s.lastX < len(ln.Cells) {
				if r := ln.Cells[s.lastX].Rune; r != 0 {
					for i := count(params, 0); i > 0; i-- {
						s.put(r)
					}
				}
			}
		}
	case 'g': // TBC
		switch param(params, 0, 0) {
		case 0:
			if s.curX >= 0 && s.curX < len(s.tabstops) {
				s.tabstops[s.curX] = false
			}
		case 3:
			for i := range s.tabstops {
				s.tabstops[i] = false
			}
		}
	case 'r':
		s.setScrollRegion(param(params, 0, 1), param(params, 1, s.rows))
	case 'm':
		if p.private == 0 && len(p.inter) == 0 {
			s.sgr(params)
		}
	case 'h':
		s.setModes(p.private, params, true)
	case 'l':
		s.setModes(p.private, params, false)
	case 's':
		if p.private == 0 {
			s.saveCursor()
		}
	case 'u':
		if p.private == 0 {
			s.restoreCursor()
		}
	case 'n': // DSR
		switch param(params, 0, 0) {
		case 5:
			s.send([]byte("\x1b[0n"))
		case 6:
			s.send([]byte("\x1b[" + itoa(s.curY+1) + ";" + itoa(s.curX+1) + "R"))
		}
	case 'c': // DA
		if p.private == '>' {
			s.send([]byte("\x1b[>0;276;0c"))
		} else {
			s.send([]byte("\x1b[?1;2c"))
		}
	case 'q':
		// DECSCUSR: the cursor's shape, with a space intermediate
		if len(p.inter) == 1 && p.inter[0] == ' ' {
			switch param(params, 0, 0) {
			case 0, 1:
				s.curShape = CursorBlock
			case 2:
				s.curShape = CursorBlock
			case 3:
				s.curShape = CursorUnderline
			case 4:
				s.curShape = CursorUnderline
			case 5:
				s.curShape = CursorBar
			case 6:
				s.curShape = CursorBar
			}
		}
	}
}

// setModes is SM (on) and RM (off), for the private modes of ? and the
// standard ones without it.
func (s *Screen) setModes(private byte, params [][]int, on bool) {
	if private != '?' {
		for _, p := range params {
			if len(p) == 0 {
				continue
			}
			switch p[0] {
			case 4:
				s.modes.Insert = on
			case 20:
				// LNM: the line feed mode. Programs ask for it rarely; the
				// window's Enter sends CR already.
			}
		}
		return
	}
	for _, p := range params {
		if len(p) == 0 {
			continue
		}
		switch p[0] {
		case 1:
			s.modes.AppCursorKeys = on
		case 7:
			s.modes.Wrap = on
		case 12:
			s.modes.CursorBlink = on
		case 25:
			s.curVisible = on
		case 47:
			if on {
				s.enterAlt(false)
			} else {
				s.leaveAlt(false)
			}
		case 1047:
			if on {
				s.enterAlt(false)
			} else {
				s.leaveAlt(false)
			}
		case 1048:
			if on {
				s.saveCursor()
			} else {
				s.restoreCursor()
			}
		case 1049:
			if on {
				s.enterAlt(true)
			} else {
				s.leaveAlt(true)
			}
		case 1000, 1002, 1003:
			if on {
				s.modes.MouseMode = p[0]
			} else if s.modes.MouseMode == p[0] {
				s.modes.MouseMode = 0
			}
		case 1004:
			s.modes.FocusEvent = on
		case 1006:
			s.modes.MouseSGR = on
		case 1016:
			s.modes.MousePixels = on
		case 2004:
			s.modes.BracketedPaste = on
		case 2026:
			s.modes.SyncOutput = on
		}
	}
}

// osc handles an operating system command: the title (0, 1, 2), the working
// directory (7), and the rest swallowed.
func (s *Screen) osc(data []byte) {
	i := 0
	for i < len(data) && data[i] != ';' {
		i++
	}
	if i >= len(data) {
		return
	}
	head := string(data[:i])
	rest := cleanText(data[i+1:])
	switch head {
	case "0", "1", "2":
		s.title = rest
	case "7":
		s.dir = fileDir(rest)
	}
}

// cleanText drops the control characters a title may not carry.
func cleanText(b []byte) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c < 0x20 || c == 0x7f {
			continue
		}
		out = append(out, c)
	}
	return string(out)
}

// fileDir turns an OSC 7 payload (file://host/path) into the path.
func fileDir(s string) string {
	const scheme = "file://"
	if len(s) < len(scheme) || s[:len(scheme)] != scheme {
		return ""
	}
	rest := s[len(scheme):]
	i := 0
	for i < len(rest) && rest[i] != '/' {
		i++
	}
	if i >= len(rest) {
		return ""
	}
	return percentDecode(rest[i:])
}

func percentDecode(s string) string {
	if !hasPercent(s) {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi, ok1 := unhex(s[i+1])
			lo, ok2 := unhex(s[i+2])
			if ok1 && ok2 {
				out = append(out, hi<<4|lo)
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

func hasPercent(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			return true
		}
	}
	return false
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// itoa writes a small non-negative number.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
