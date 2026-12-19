// Package tapecopy is the page about a copy of one tape: the job that makes it or the
// question whether to make it, from which tape to which one, and the steps.
//
// The page shows a plan and starts nothing by itself. Whether a tape can be copied, and
// where the copy goes, is decided by the application: app.TapeCopyPlan.
package tapecopy

import (
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs. fixture.App has it with the sample data, and app.App will
// have it. The buttons for the job are actions of the page Jobs, which answer with the
// fragment of this page.
type App interface {
	TapeCopyPlan(ctx context.Context, id string) (app.TapeCopyPlan, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Places(ctx context.Context) ([]library.Place, error)
}

// The fragments. The argument of each is the number of the tape.
const (
	headID = "tapes-copy-head"
	jobID  = "tapes-copy-job"
	planID = "tapes-copy-plan"
)

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the page. now is time.Now, except in tests.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	live.AddFor(headID, access.Read, h.part(func(d data) templ.Component { return Head(newHead(d)) }), events.TapeUpdated{})
	live.AddFor(jobID, access.Read, h.part(func(d data) templ.Component { return Job(newJob(d)) }),
		events.JobUpdated{}, events.QueueChanged{}, events.TapeUpdated{}, events.CollectionUpdated{})
	live.AddFor(planID, access.Read, h.part(func(d data) templ.Component { return Plan(newPlan(d, h.now())) }),
		events.JobUpdated{}, events.QueueChanged{}, events.TapeUpdated{}, events.CollectionUpdated{}, events.TripUpdated{}, events.DriveUpdated{},
		events.BlankTapesChanged{})
	return h
}

// part returns the function that loads a fragment for a tape.
func (h *Handler) part(show func(data) templ.Component) sse.LoadFor {
	return func(ctx context.Context, id string) (templ.Component, error) {
		d, err := h.load(ctx, id)
		if err != nil {
			return nil, err
		}
		return show(d), nil
	}
}

func (h *Handler) load(ctx context.Context, id string) (d data, err error) {
	if d.plan, err = h.app.TapeCopyPlan(ctx, id); err != nil {
		return d, err
	}
	if d.places, err = h.app.Places(ctx); err != nil {
		return d, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return d, err
	}
	slug := d.plan.From.Collection
	d.collection = collection.Collection{ID: slug, Name: slug}
	for _, c := range all {
		if c.ID == slug {
			d.collection = c
		}
	}
	return d, nil
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live, id := h.live.Page(r), r.PathValue("id")
	plan, err := h.app.TapeCopyPlan(r.Context(), id)
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	h.render.OK(w, r, Page(PageVM{
		Head:  live.Fragment(sse.ID(headID, id)),
		Job:   live.Fragment(sse.ID(jobID, id)),
		Plan:  live.Fragment(sse.ID(planID, id)),
		Shell: live.Shell(copy.CopyTitle(plan.From.Name), layout.Tapes),
	}))
}
