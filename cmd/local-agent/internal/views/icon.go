package views

import "github.com/egoist/mygo/ui"

func icon(body string) *ui.SVG {
	const open = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">`
	return ui.MustParseSVG([]byte(open + body + `</svg>`))
}

var (
	iconAgent = icon(`<rect x="3" y="7" width="18" height="13" rx="3"/><path d="M12 7V3"/><path d="M8 12h.01"/><path d="M16 12h.01"/><path d="M9 16h6"/>`)
	iconTwin  = icon(`<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8"/><path d="M12 16v4"/>`)
	iconLog   = icon(`<path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h10"/>`)
)
