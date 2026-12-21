// Package setup has the pages of the wizard for a fresh install. Each step has a handler
// and an interface of its own, because the application learns them one after the other:
// drive.go, storage.go, data.go with its dialog in folders.go, the plan for the first
// archive in this file and in plan.go, and first_tape.go.
package setup

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/collections"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the plan needs.
type App interface {
	FirstPlan(ctx context.Context) (app.FirstPlan, error)
	ChangePlan(ctx context.Context, version string, order []string, later *[]string) (app.FirstPlan, error)
	ResetPlan(ctx context.Context) (app.FirstPlan, error)
	SetBlankTapes(ctx context.Context, n int) (int, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Settings(ctx context.Context) (config.Settings, error)
	Scan(ctx context.Context) (scan.Status, error)
	LastMessages(ctx context.Context) ([]notices.Last, error)
}

// planID is the fragment with everything that depends on the plan, and the id of its
// element.
const planID = "setup-plan"

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
	now    func() time.Time
}

// New registers the fragments of the pages.
func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	// Its only field is the number of blank tapes. An event does not touch what somebody is
	// typing there; see app.js.
	live.Add(planID, access.Read, h.plan, events.CollectionUpdated{}, events.ScanDone{}, events.SetupUpdated{}, events.BlankTapesChanged{},
		events.DriveUpdated{}, events.TapeUpdated{}, events.SettingsUpdated{})
	return h
}

// PlanPage is the step in which the user puts the collections into order.
func (h *Handler) PlanPage(w http.ResponseWriter, r *http.Request) {
	p := h.live.Page(r)
	vm := PlanPageVM{Plan: p.Fragment(planID)}
	vm.Shell = shell(p, copy.SetupPlan, layout.StepPlan)
	h.render.OK(w, r, PlanPage(vm))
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
	current, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	current = settings.Shown(ctx, current)
	last, err := h.app.LastMessages(ctx)
	if err != nil {
		return nil, err
	}
	status, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	vm := newPlan(p, all, current)
	if vm.Phone.Topic != "" {
		vm.Phone.Test = settings.PhoneTest(current.Notify, last, planID, h.now())
	}
	vm.Unscanned = collections.NewUnscanned(all, status, planID)
	return Plan(vm), nil
}

// ChangePlan takes the fields of the form; see "Setup" in docs/api.md.
func (h *Handler) ChangePlan(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	order := newOrder(r.PostForm["item"], r.PostForm["later"], r.PostForm.Get("move"))
	// What is not in the order is for later, because dragging sends only the list.
	_, err := h.app.ChangePlan(r.Context(), r.PostForm.Get("version"), order, nil)
	if err != nil && app.IsStale(err) {
		stale := fault.New(fault.Conflict, "%s", copy.PlanStale)
		h.live.AnswerStale(w, r, planID, stale)
		return
	}
	h.live.Answer(w, r, planID, err)
}

// newOrder leaves out what is ticked, and then moves one of the others by one place. move
// is such as "up:ps5". There is nothing to move at the ends.
func newOrder(items, later []string, move string) []string {
	order := slices.DeleteFunc(slices.Clone(items), func(id string) bool { return slices.Contains(later, id) })
	to, id, _ := strings.Cut(move, ":")
	from := slices.Index(order, id)
	other := from + map[string]int{"up": -1, "down": 1}[to]
	if from >= 0 && other >= 0 && other < len(order) {
		order[from], order[other] = order[other], order[from]
	}
	return order
}

// ResetPlan brings back the suggested order.
func (h *Handler) ResetPlan(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ResetPlan(r.Context())
	h.live.Answer(w, r, planID, err)
}

// SetBlankTapes records how many blank tapes the user has counted. The page Tapes has the
// same number with two buttons, and gets its own fragment.
func (h *Handler) SetBlankTapes(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PostFormValue("count"))
	if err != nil {
		n = -1 // which is refused like every other number that cannot be
	}
	_, err = h.app.SetBlankTapes(r.Context(), n)
	h.live.Answer(w, r, planID, err)
}
