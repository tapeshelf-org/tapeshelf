// Package devcatalogue shows every primitive of the package ui in every variant
// at /dev/ui. The route exists only with TAPESHELF_DEV=1.
//
// The text on the page is sample data, so it is not in the package copy.
package devcatalogue

import (
	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	bus    *events.Bus
	demo   *demo
}

func New(rd render.Renderer, live *sse.Live, bus *events.Bus) *Handler {
	h := &Handler{render: rd, live: live, bus: bus, demo: newDemo()}
	live.Add(jobID, access.Read, h.job, jobChanged{}, jobFinished{})
	live.Add(queueID, access.Read, h.queue, queueChanged{}, jobFinished{})
	live.Add(lazyID, access.Read, h.lazy)
	live.Add(noteID, access.Read, h.note)
	live.Add(instantID, access.Read, h.instant)
	live.Add(chosenID, access.Read, h.chosen)
	return h
}

type PageVM struct {
	Shell         layout.ShellVM
	Job, Queue    templ.Component // demoJob, demoQueue
	Lazy          ui.LazyProps
	Note, Instant templ.Component
}
