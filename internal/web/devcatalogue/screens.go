package devcatalogue

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

// ScreensVM is the page /dev/screens.
type ScreensVM struct {
	Shell    layout.ShellVM
	Sections []ScreenSection
}

// ScreenSection is a heading of design/README.md with its mockups.
type ScreenSection struct {
	Title   string
	Screens []ScreenVM
}

// ScreenVM is a mockup. URL is its page in demo mode, or empty if no page shows it; Note
// says why, or why no link leads to the page.
type ScreenVM struct {
	Number                           string
	File, Title, Scenario, URL, Note string
}

// ScreenList serves /dev/screens with the mockups of demo mode.
func (h *Handler) ScreenList(sections []ScreenSection) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.render.OK(w, r, Screens(ScreensVM{Shell: h.live.Page(r).Shell("Screens", 0), Sections: sections}))
	}
}
