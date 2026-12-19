// Package placeholder shows the shells until the real pages exist. A task that
// builds a page takes its route away from here; the last one deletes the package.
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

// Section answers with an empty page for an entry of the sidebar.
func (h *Handler) Section(section layout.Section, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.render.OK(w, r, Page(PageVM{Shell: h.live.Page(r).Shell(title, section)}))
	}
}

// Setup answers with an empty first step of the wizard.
func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	h.render.OK(w, r, SetupPage())
}
