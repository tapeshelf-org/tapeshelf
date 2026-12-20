// Package devdrive is the page /dev/drive, where a developer or the owner does
// what a person would do with a real drive and its tapes. The routes exist only
// with TAPESHELF_DEV=1.
package devdrive

import (
	"net/http"
	"strconv"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

type Handler struct {
	render    render.Renderer
	live      *sse.Live
	app       *app.App
	simulator *simulator.Simulator
}

func New(rd render.Renderer, live *sse.Live, a *app.App, sim *simulator.Simulator) *Handler {
	return &Handler{render: rd, live: live, app: a, simulator: sim}
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	h.render.OK(w, r, h.page(r, ""))
}

func (h *Handler) page(r *http.Request, problem string) templ.Component {
	shell := h.live.Page(r).Shell(copy.DevDrive, 0)
	var known *drives.Drive
	if d, err := h.app.Drive(simulator.Serial); err == nil {
		known = &d
	}
	return Page(newPage(shell, known, h.simulator.State(), problem))
}

// Eject and Test are the only actions here that a real drive has too.
func (h *Handler) Eject(w http.ResponseWriter, r *http.Request) {
	h.answer(w, r, h.app.EjectDrive(r.Context(), simulator.Serial, ""))
}

// Test adds a drive test. The page Jobs shows how it goes.
func (h *Handler) Test(w http.ResponseWriter, r *http.Request) {
	if _, err := h.app.TestDrive(r.Context(), simulator.Serial); err != nil {
		h.answer(w, r, err)
		return
	}
	http.Redirect(w, r, routes.Jobs(), http.StatusSeeOther)
}

func (h *Handler) TakeOut(w http.ResponseWriter, r *http.Request) {
	h.answer(w, r, h.simulator.TakeOut())
}

func (h *Handler) Insert(w http.ResponseWriter, r *http.Request) {
	h.answer(w, r, h.simulator.Insert(r.PostFormValue("tape")))
}

func (h *Handler) AddTape(w http.ResponseWriter, r *http.Request) {
	generation, err := number(r, "generation")
	if err == nil {
		err = h.simulator.AddTape(simulator.TapeKind(r.PostFormValue("kind")), int(generation), r.PostFormValue("protected") != "")
	}
	h.answer(w, r, err)
}

func (h *Handler) FailDrive(w http.ResponseWriter, r *http.Request) {
	n, err := number(r, "number")
	if err == nil {
		err = h.simulator.FailDrive(simulator.DriveFault(r.PostFormValue("fault")), n)
	}
	h.answer(w, r, err)
}

func (h *Handler) FailTape(w http.ResponseWriter, r *http.Request) {
	n, err := number(r, "number")
	if err == nil {
		err = h.simulator.FailTape(r.PostFormValue("tape"), simulator.TapeFault(r.PostFormValue("fault")), r.PostFormValue("path"), n)
	}
	h.answer(w, r, err)
}

// answer loads the page again, so that reloading it does not repeat the action.
func (h *Handler) answer(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.render.FailPage(w, r, err, func(message string) templ.Component { return h.page(r, message) })
		return
	}
	http.Redirect(w, r, routes.DevDrive(), http.StatusSeeOther)
}

// number reads a field with a number. An empty one counts as 0.
func number(r *http.Request, field string) (int64, error) {
	text := r.PostFormValue(field)
	if text == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, fault.Invalid(field, "must be a whole number.")
	}
	return n, nil
}
