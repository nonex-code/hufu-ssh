package vtscreen

// sgr handles the graphic rendition parameters: the attributes and the colours.
func (s *Screen) sgr(params [][]int) {
	st := s.style
	for i := 0; i < len(params); i++ {
		p := params[i]
		v := 0
		if len(p) > 0 {
			v = p[0]
		}
		switch {
		case v == 0:
			st = Style{}
		case v == 1:
			st.Attr |= AttrBold
		case v == 2:
			st.Attr |= AttrDim
		case v == 3:
			st.Attr |= AttrItalic
		case v == 4:
			// 4:0 (colon form) turns the underline off, any other underline
			// style is drawn as one line
			if len(p) > 1 && p[1] == 0 {
				st.Attr &^= AttrUnderline
			} else {
				st.Attr |= AttrUnderline
			}
		case v == 5, v == 6:
			st.Attr |= AttrBlink
		case v == 7:
			st.Attr |= AttrInverse
		case v == 8:
			st.Attr |= AttrHidden
		case v == 9:
			st.Attr |= AttrStrike
		case v == 21:
			st.Attr |= AttrUnderline
		case v == 22:
			st.Attr &^= AttrBold | AttrDim
		case v == 23:
			st.Attr &^= AttrItalic
		case v == 24:
			st.Attr &^= AttrUnderline
		case v == 25:
			st.Attr &^= AttrBlink
		case v == 27:
			st.Attr &^= AttrInverse
		case v == 28:
			st.Attr &^= AttrHidden
		case v == 29:
			st.Attr &^= AttrStrike
		case v >= 30 && v <= 37:
			st.FG = Palette(uint8(v - 30))
		case v == 38:
			if c, used, ok := extColor(params, i); ok {
				st.FG = c
				i += used
			} else {
				i += used
			}
		case v == 39:
			st.FG = Default()
		case v >= 40 && v <= 47:
			st.BG = Palette(uint8(v - 40))
		case v == 48:
			if c, used, ok := extColor(params, i); ok {
				st.BG = c
				i += used
			} else {
				i += used
			}
		case v == 49:
			st.BG = Default()
		case v >= 90 && v <= 97:
			st.FG = Palette(uint8(v - 90 + 8))
		case v >= 100 && v <= 107:
			st.BG = Palette(uint8(v - 100 + 8))
		}
	}
	s.style = st
}

// extColor reads the colour after a 38 or 48 parameter, in either form: with
// subparameters (38:5:n, 38:2::r:g:b) or with the parameters that follow
// (38;5;n, 38;2;r;g;b). used is how many of the following parameters it took.
func extColor(params [][]int, i int) (c Color, used int, ok bool) {
	p := params[i]
	if len(p) > 1 {
		// the colon form: the whole colour is this parameter's subparameters
		switch p[1] {
		case 5:
			if len(p) >= 3 {
				return indexedColor(p[2]), 0, true
			}
		case 2:
			if len(p) >= 6 { // 38:2:<colour space>:r:g:b
				return colorOf(p[3], p[4], p[5]), 0, true
			}
			if len(p) >= 5 { // 38:2:r:g:b
				return colorOf(p[2], p[3], p[4]), 0, true
			}
		}
		return Color{}, 0, false
	}
	if i+1 >= len(params) {
		return Color{}, 0, false
	}
	switch params[i+1][0] {
	case 5:
		if i+2 < len(params) {
			return indexedColor(params[i+2][0]), 2, true
		}
		return Color{}, 1, false
	case 2:
		if i+4 < len(params) {
			return colorOf(params[i+2][0], params[i+3][0], params[i+4][0]), 4, true
		}
		return Color{}, len(params) - 1 - i, false
	}
	return Color{}, 0, false
}

func colorOf(r, g, b int) Color {
	return RGB(byteClamp(r), byteClamp(g), byteClamp(b))
}

func byteClamp(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// indexedColor is palette entry n: the first 16 are the window's own colours
// (so a theme switch repaints them), the rest are xterm's, resolved now.
func indexedColor(n int) Color {
	if n < 0 {
		n = 0
	}
	if n > 255 {
		n = 255
	}
	if n < 16 {
		return Palette(uint8(n))
	}
	return palette256(uint8(n))
}
