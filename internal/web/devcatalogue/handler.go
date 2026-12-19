// Package devcatalogue shows every primitive of the package ui in every variant
// at /dev/ui. The route exists only with TAPESHELF_DEV=1.
//
// The text on the page is sample data, so it is not in the package copy.
package devcatalogue

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
)

type Handler struct {
	render render.Renderer
	bus    *events.Bus
	demo   *demo
}

func New(rd render.Renderer) *Handler {
	return &Handler{render: rd, bus: events.New(), demo: newDemo()}
}

type PageVM struct {
	Stream layout.Stream
	Demo   DemoVM
}
