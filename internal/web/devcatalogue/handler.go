// Package devcatalogue shows every primitive of the package ui in every variant
// at /dev/ui. The route exists only with TAPESHELF_DEV=1.
//
// The text on the page is sample data, so it is not in the package copy.
package devcatalogue

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
)

type Handler struct {
	render render.Renderer
}

func New(rd render.Renderer) *Handler { return &Handler{render: rd} }

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	h.render.OK(w, r, Page())
}
