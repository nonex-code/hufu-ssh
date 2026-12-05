package gui

// Health icons live in their own file so the shared set stays untouched.
func init() {
	// An alert: a warning triangle.
	iconSet["alert"] = svg(`<path d="M12 4 2.9 19.5a1.4 1.4 0 0 0 1.2 2.1h15.8a1.4 1.4 0 0 0 1.2-2.1L12 4Z"/><path d="M12 9.5v5"/>` +
		`<circle cx="12" cy="17.6" r="1.1" fill="currentColor" stroke="none"/>`)
	// Download: an arrow into a tray, for the JSON/CSV export.
	iconSet["download"] = svg(`<path d="M12 4v10"/><path d="M8 10.5l4 4 4-4"/><path d="M4.5 18.5h15"/>`)
}
