// Package placeholder stands in for a page that does not exist yet, or that needs
// something which the application cannot do yet.
package placeholder

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
}

func New(rd render.Renderer, live *sse.Live) *Handler { return &Handler{render: rd, live: live} }

// Section answers with an empty page below an entry of the sidebar.
func (h *Handler) Section(section layout.Section, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.render.OK(w, r, Page(PageVM{Shell: h.live.Page(r).Shell(title, section)}))
	}
}

// Setup answers with an empty page of the wizard.
func (h *Handler) Setup(step layout.SetupStep, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { h.render.OK(w, r, SetupPage(step, title)) }
}

// Recovery answers with an empty page in the frame of recovery.
func (h *Handler) Recovery(title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { h.render.OK(w, r, RecoveryPage(title)) }
}
