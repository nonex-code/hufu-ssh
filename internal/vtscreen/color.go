package vtscreen

// ColorKind tells what a Color is: the terminal's default colour (the theme's
// foreground or background), one of the theme's first 16 colours, or a colour
// the program named itself.
type ColorKind uint8

const (
	// ColorDefault is the theme's own foreground or background. Which one
	// depends on where the colour is: a foreground colour's default is the
	// foreground.
	ColorDefault ColorKind = iota
	// ColorIndexed is a palette entry: 0-7 the standard colours, 8-15 the
	// bright ones. Higher palette entries (16-255) are resolved to RGB when they
	// are parsed, so a cell never carries one.
	ColorIndexed
	// ColorRGB is a colour the program set itself (38;2;r;g;b, or a palette
	// entry past the first 16).
	ColorRGB
)

// Color is a cell's colour, as the grid keeps it: the theme's colours are not
// baked in, so a theme switch repaints without re-reading the bytes.
type Color struct {
	Kind    ColorKind
	Idx     uint8 // ColorIndexed
	R, G, B uint8 // ColorRGB
}

// Default is the theme's colour for this place.
func Default() Color { return Color{} }

// Palette returns one of the theme's 16 colours.
func Palette(i uint8) Color {
	if i > 15 {
		i = 15
	}
	return Color{Kind: ColorIndexed, Idx: i}
}

// RGB is a colour named by its components.
func RGB(r, g, b uint8) Color { return Color{Kind: ColorRGB, R: r, G: g, B: b} }

// Palette16 is the theme's first 16 colours, as the window that draws the
// screen knows them: 0-7 standard, 8-15 bright.
type Palette16 [16][3]uint8

// Resolve gives the colour as RGB: the window's palette for one of the 16
// standard colours, and def for the default — the theme's foreground for a
// foreground colour, its background for a background colour.
func (c Color) Resolve(p *Palette16, def [3]uint8) (r, g, b uint8) {
	switch c.Kind {
	case ColorIndexed:
		if p != nil {
			// A window that has no palette (zero) falls back to the standard
			// colours rather than to black.
			if e := p[c.Idx&15]; e != ([3]uint8{}) {
				return e[0], e[1], e[2]
			}
		}
		e := palette256(c.Idx)
		return e.R, e.G, e.B
	case ColorRGB:
		return c.R, c.G, c.B
	}
	return def[0], def[1], def[2]
}

// palette256 is the xterm palette's entry i: 0-15 the standard colours (which
// the window's own palette replaces), 16-231 a 6×6×6 cube, 232-255 greys.
func palette256(i uint8) Color {
	if i < 16 {
		// The standard xterm colours, used when the window has no palette.
		return xterm16[i]
	}
	if i < 232 {
		n := int(i) - 16
		levels := [6]uint8{0, 95, 135, 175, 215, 255}
		return RGB(levels[n/36], levels[(n/6)%6], levels[n%6])
	}
	g := uint8(8 + 10*(int(i)-232))
	return RGB(g, g, g)
}

var xterm16 = [16]Color{
	RGB(0x00, 0x00, 0x00), RGB(0xcd, 0x00, 0x00), RGB(0x00, 0xcd, 0x00), RGB(0xcd, 0xcd, 0x00),
	RGB(0x00, 0x00, 0xee), RGB(0xcd, 0x00, 0xcd), RGB(0x00, 0xcd, 0xcd), RGB(0xe5, 0xe5, 0xe5),
	RGB(0x7f, 0x7f, 0x7f), RGB(0xff, 0x00, 0x00), RGB(0x00, 0xff, 0x00), RGB(0xff, 0xff, 0x00),
	RGB(0x5c, 0x5c, 0xff), RGB(0xff, 0x00, 0xff), RGB(0x00, 0xff, 0xff), RGB(0xff, 0xff, 0xff),
}
