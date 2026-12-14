package views

import "github.com/egoist/mygo/ui"

func icon(body string) *ui.SVG {
	const open = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">`
	return ui.MustParseSVG([]byte(open + body + `</svg>`))
}

var (
	iconOverview = icon(`<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>`)
	iconAgent    = icon(`<rect x="3" y="7" width="18" height="13" rx="3"/><path d="M12 7V3"/><path d="M8 12h.01"/><path d="M16 12h.01"/><path d="M9 16h6"/>`)
	iconProvider = icon(`<path d="M17.5 19a4.5 4.5 0 0 0 .5-8.97A6 6 0 0 0 6.6 9.2 4.5 4.5 0 0 0 7 19Z"/>`)
	iconMCP      = icon(`<path d="M12 22v-5"/><path d="M9 8V3"/><path d="M15 8V3"/><path d="M18 8v5a6 6 0 0 1-12 0V8Z"/>`)
	iconChannel  = icon(`<path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2Z"/>`)
	iconTask     = icon(`<rect x="3" y="4" width="18" height="17" rx="3"/><path d="M8 2v4"/><path d="M16 2v4"/><path d="M3 9h18"/><path d="M12 13v4l2.5 1.5"/>`)
	iconRuntime  = icon(`<path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h16"/><circle cx="8" cy="6" r="2"/><circle cx="16" cy="12" r="2"/><circle cx="10" cy="18" r="2"/>`)
	iconHistory  = icon(`<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`)
	iconSettings = icon(`<path d="M20 7h-9"/><path d="M14 17H5"/><circle cx="17" cy="17" r="3"/><circle cx="7" cy="7" r="3"/>`)
	iconWarning  = icon(`<path d="m21.7 18-8-14a2 2 0 0 0-3.4 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.7-3Z"/><path d="M12 9v4"/><path d="M12 17h.01"/>`)
)
