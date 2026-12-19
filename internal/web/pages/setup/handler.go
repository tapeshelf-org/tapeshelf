// Package setup has the pages of the wizard for a fresh install. Each step has a handler
// and an interface of its own, because the application learns them one after the other:
// drive.go, storage.go, the plan for the first archive in this file and in plan.go, and
// first_tape.go. The step Your data is still a placeholder.
package setup

import (
	"context"
	"net/http"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the plan needs. app.App has everything except FirstPlan.
type App interface {
	FirstPlan(ctx context.Context) (app.FirstPlan, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Settings(ctx context.Context) (config.Settings, error)
}

// planID is the fragment with everything that depends on the plan, and the id of its
// element.
const planID = "setup-plan"

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
}

// New registers the fragments of the pages.
func New(rd render.Renderer, live *sse.Live, a App) *Handler {
	h := &Handler{render: rd, live: live, app: a}
	// It has a field, so no event replaces it.
	live.Add(planID, access.Read, h.plan)
	return h
}

// PlanPage is the step in which the user puts the collections into order. The wizard has
// no event stream.
func (h *Handler) PlanPage(w http.ResponseWriter, r *http.Request) {
	h.render.OK(w, r, PlanPage(h.live.Page(r).Fragment(planID)))
}

func (h *Handler) plan(ctx context.Context) (templ.Component, error) {
	p, err := h.app.FirstPlan(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return Plan(newPlan(p, all, settings)), nil
}
