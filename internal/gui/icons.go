package gui

import (
	"github.com/egoist/mygo/ui"
)

// The icon set: hairline strokes on a 24×24 grid, in the text color, so one
// set works in both themes. Each is a couple of paths at most — no filled
// plates, no detail that disappears at 16 px.
var iconSet = map[string]*ui.SVG{
	// The home page: a house.
	"home": svg(`<path d="M4 10.6 12 4l8 6.6"/><path d="M6.5 9.6V19a1.5 1.5 0 0 0 1.5 1.5h8a1.5 1.5 0 0 0 1.5-1.5V9.6"/><path d="M10 20.5v-5.2h4v5.2"/>`),

	// Servers: a rack beside their list.
	"server": svg(`<rect x="3" y="4.5" width="9" height="15" rx="2"/><path d="M6 8h3M6 12h3M6 16h3"/><path d="M16 8h5M16 12h5M16 16h5"/>`),

	// Containers: an isometric box (#264: its own icon instead of "server").
	"cube": svg(`<path d="M12 3.2 20 7.6v8.8L12 20.8 4 16.4V7.6Z"/><path d="M4 7.6 12 12l8-4.4"/><path d="M12 12v8.8"/>`),

	// The assets page: three layered diamonds, one above the next (a stack of
	// list entries). Closed diamonds throughout, so it does not read as the
	// assistant's open "context" layers.
	"stack": svg(`<path d="M12 4 18.5 6.6 12 9.2 5.5 6.6Z"/><path d="M12 9.4 18.5 12 12 14.6 5.5 12Z"/><path d="M12 14.8 18.5 17.4 12 20 5.5 17.4Z"/>`),

	// The script library: a page carrying a terminal prompt (>_).
	"script": svg(`<rect x="4.5" y="3" width="15" height="18" rx="2.5"/><path d="M8.2 9.2 11.2 12l-3 2.8"/><path d="M13.2 14.8h3.2"/>`),

	// Command completion: a keyboard.
	"keyboard": svg(`<rect x="2.5" y="5.5" width="19" height="13" rx="2.5"/>` +
		`<circle cx="6.6" cy="10" r="1" fill="currentColor" stroke="none"/>` +
		`<circle cx="10.2" cy="10" r="1" fill="currentColor" stroke="none"/>` +
		`<circle cx="13.8" cy="10" r="1" fill="currentColor" stroke="none"/>` +
		`<circle cx="17.4" cy="10" r="1" fill="currentColor" stroke="none"/>` +
		`<path d="M8 14.6h8"/>`),

	// The approval inbox: a tray with its notch.
	"inbox": svg(`<path d="M4 13.5 6.4 6A2 2 0 0 1 8.3 4.5h7.4A2 2 0 0 1 17.6 6L20 13.5v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2Z"/>` +
		`<path d="M4 13.5h4.2l1.5 2.2h4.6l1.5-2.2H20"/>`),

	// Split panes (issue #31): a pane divided down the middle.
	"split": svg(`<rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><path d="M12 4.5v15"/>`),

	// Operations: a wrench of its own (issue #30), so the mode button does not
	// share "audit" with the activity log.
	"wrench": svg(`<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76Z"/>`),

	// A new tab: a page with a plus.
	"newtab": svg(`<rect x="4" y="4" width="16" height="16" rx="3.5"/><path d="M12 8.6v6.8M8.6 12h6.8"/>`),

	// Another session of the same tab: two windows, one behind the other.
	"duplicate": svg(`<rect x="3.5" y="7" width="12" height="11" rx="2"/><path d="M8 3.5h10A2.5 2.5 0 0 1 20.5 6v10"/>`),

	// AI Copilot: a robot head (its own key: the assistant, not an activity log).
	"bot": svg(`<rect x="4" y="7" width="16" height="11" rx="3"/><path d="M12 3.5V7"/>` +
		`<circle cx="9.3" cy="12.4" r="1.1" fill="currentColor" stroke="none"/>` +
		`<circle cx="14.7" cy="12.4" r="1.1" fill="currentColor" stroke="none"/>` +
		`<path d="M9.8 15.6h4.4"/>`),

	// The assistant panel's tabs: a chat bubble, a clock, and stacked
	// layers for the context the assistant can see.
	"chat":    svg(`<path d="M20.5 11.5a7.5 7.5 0 0 1-7.5 7.5H9l-4.5 3v-4.1A7.5 7.5 0 0 1 9 4h4a7.5 7.5 0 0 1 7.5 7.5Z"/>`),
	"history": svg(`<path d="M3.5 12a8.5 8.5 0 1 0 2.4-5.9"/><path d="M3 4.5v4h4"/><path d="M12 7.5V12l3 1.8"/>`),
	"context": svg(`<path d="M12 3 3 8l9 5 9-5-9-5Z"/><path d="m3 12 9 5 9-5"/><path d="m3 16 9 5 9-5"/>`),

	// Pop the assistant out into its own window: an arrow leaving a frame.
	"popout": svg(`<path d="M14 4h6v6"/><path d="M20 4l-8 8"/><path d="M18 14v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4"/>`),
	"audit":  svg(`<path d="M6 6h12M6 12h10M6 18h8"/><circle cx="4" cy="6" r="1.2" fill="currentColor" stroke="none"/><circle cx="4" cy="12" r="1.2" fill="currentColor" stroke="none"/><circle cx="4" cy="18" r="1.2" fill="currentColor" stroke="none"/>`),

	// All tabs (issue #33): the row of tabs the overflow menu lists. Its own
	// glyph — the activity log already owns "audit" (a list), and two
	// different buttons with the same mark read as one button.
	"tabs": svg(`<rect x="3" y="8.5" width="5" height="10" rx="1.5"/><rect x="9.5" y="8.5" width="5" height="10" rx="1.5"/><rect x="16" y="8.5" width="5" height="10" rx="1.5"/>`),

	// The MCP config: a clipboard holding code, as in "copy this snippet".
	"mcp": svg(`<rect x="4.5" y="4.5" width="15" height="17" rx="2.5"/><path d="M9 4.5h6v2.6H9z"/>` +
		`<path d="M9.8 12 8.2 14l1.6 2M14.2 12l1.6 2-1.6 2"/>`),
	"check": svg(`<path d="M4 12.5l5 5L20 6.5"/>`),

	// Appearance: a half-filled circle, as a contrast setting.
	"appearance": svg(`<circle cx="12" cy="12" r="9"/><path d="M12 3a9 9 0 0 1 0 18Z" fill="currentColor" stroke="none"/>`),
	// Quick theme: the sun and the moon it switches to.
	"sun":  svg(`<circle cx="12" cy="12" r="4"/><path d="M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M18.7 5.3l-1.4 1.4M6.7 17.3l-1.4 1.4"/>`),
	"moon": svg(`<path d="M20 14.5A8.5 8.5 0 0 1 9.5 4 8.5 8.5 0 1 0 20 14.5Z"/>`),
	// Settings: a cog.
	"gear": svg(`<circle cx="12" cy="12" r="3.2"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.9l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.9-.3 1.7 1.7 0 0 0-1 1.6V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1-1.6 1.7 1.7 0 0 0-1.9.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.9 1.7 1.7 0 0 0-1.6-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.6-1 1.7 1.7 0 0 0-.3-1.9l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.9.3H9a1.7 1.7 0 0 0 1-1.6V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.6 1.7 1.7 0 0 0 1.9-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.9V9a1.7 1.7 0 0 0 1.6 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.6 1Z"/>`),

	"lock": svg(`<rect x="4" y="10" width="16" height="10" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/>`),

	// Help: a question mark in a circle (#24).
	"help": svg(`<circle cx="12" cy="12" r="9"/>` +
		`<path d="M9.4 9.3a2.6 2.6 0 1 1 3.8 2.3c-.8.4-1.2 1-1.2 1.9"/>` +
		`<circle cx="12" cy="16.9" r="1.05" fill="currentColor" stroke="none"/>`),

	// Command policy (#962): a shield with a bar across it — what it does is
	// hold a command back.
	"shield": svg(`<path d="M12 3.2 5 6v6.1c0 4.2 2.9 7.3 7 8.7 4.1-1.4 7-4.5 7-8.7V6Z"/><path d="M8.6 12h6.8"/>`),

	"terminal": svg(`<path d="M4 17l6-5-6-5"/><path d="M12 19h8"/>`),
	"folder":   svg(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>`),
	// A file in the file panel (#35): a page with a folded corner.
	"file":    svg(`<path d="M6 3.5h7l5 5v12H6Z"/><path d="M13 3.5v5h5"/>`),
	"forward": svg(`<path d="M8 3L4 7l4 4"/><path d="M4 7h16"/><path d="M16 21l4-4-4-4"/><path d="M20 17H4"/>`),

	// The machine's vitals: a speedometer.
	"gauge": svg(`<path d="M4 17.5a8 8 0 0 1 16 0"/><path d="M12 17.5l4.2-5.6"/>` +
		`<circle cx="12" cy="17.5" r="1.2" fill="currentColor" stroke="none"/>`),

	"pencil": svg(`<path d="M4 20h4l10-10a2.8 2.8 0 0 0-4-4L4 16v4Z"/><path d="M13.5 6.5l4 4"/>`),

	"chevron-left":  svg(`<path d="M15 5l-7 7 7 7"/>`),
	"chevron-right": svg(`<path d="M9 5l7 7-7 7"/>`),
	"chevron-down":  svg(`<path d="M5 9l7 7 7-7"/>`),
	"arrow-up":      svg(`<path d="M12 19V5"/><path d="M6 11l6-6 6 6"/>`),
	"refresh":       svg(`<path d="M20 12a8 8 0 1 1-2.3-5.7"/><path d="M20 4v5h-5"/>`),

	"arrow-right": svg(`<path d="M4 12h16"/><path d="M14 6l6 6-6 6"/>`),
	// A warning triangle for the forwarding banner when the server allows
	// only part of the tunnel kinds (#36).
	"alert": svg(`<path d="M12 3.8 21.4 20H2.6Z"/><path d="M12 9.6v5"/>` +
		`<circle cx="12" cy="17.2" r="1.05" fill="currentColor" stroke="none"/>`),
	"trash": svg(`<path d="M4 7h16"/><path d="M9 7V4.5h6V7"/><path d="M6 7l1 13h10l1-13"/><path d="M10 11v6M14 11v6"/>`),
	"plus":  svg(`<path d="M12 5v14M5 12h14"/>`),
	"x":     svg(`<path d="M6 6l12 12M18 6L6 18"/>`),
}

// svg gives a path set the shared stroke attributes. Every icon uses the same
// weight, so the strip and the toolbar look like one set.
func svg(paths string) *ui.SVG {
	data := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" ` +
		`stroke="currentColor" stroke-width="2" stroke-linecap="round" ` +
		`stroke-linejoin="round">` + paths + `</svg>`
	return ui.MustParseSVG([]byte(data))
}

func icon(name string) *ui.SVG {
	if s, ok := iconSet[name]; ok {
		return s
	}
	return iconSet["server"]
}
