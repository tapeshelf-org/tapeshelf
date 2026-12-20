// Package tapecase is the page behind the code on the case of a tape, /tapes/T007.
// Somebody reads it on a phone, in the place where the tape is. So it is small, needs
// no script, and its buttons say that the tape has arrived.
package tapecase

import (
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// App is what this page needs of the application.
type App interface {
	TapeCase(ctx context.Context, number string) (library.Case, error)
	ArriveTape(ctx context.Context, tape, place string) (library.Tape, error)
	TapeHasSummary(ctx context.Context, t library.Tape) (bool, error)
}

type Handler struct {
	render render.Renderer
	app    App
	now    func() time.Time
}

func New(rd render.Renderer, a App, now func() time.Time) *Handler {
	return &Handler{render: rd, app: a, now: now}
}

// Page only reads. A phone or a chat can load the address of a code by itself.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	page, err := h.page(r, "")
	if err != nil {
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			if page != nil {
				return page
			}
			return problem(r, message)
		})
		return
	}
	h.render.OK(w, r, page)
}

// Arrive records where the tape is. Then the page is loaded again, so that reloading it
// does not repeat the action.
func (h *Handler) Arrive(w http.ResponseWriter, r *http.Request) {
	if _, err := h.app.ArriveTape(r.Context(), r.PathValue("id"), r.PostFormValue("place")); err != nil {
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			if page, _ := h.page(r, message); page != nil {
				return page
			}
			return problem(r, message)
		})
		return
	}
	http.Redirect(w, r, routes.Tape(r.PathValue("id")), http.StatusSeeOther)
}

// page returns the page with the error of an action. For an unknown number, it returns
// an error as well.
func (h *Handler) page(r *http.Request, failed string) (templ.Component, error) {
	c, err := h.app.TapeCase(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if c.Kind == library.CaseUnknown {
		err = fault.New(fault.NotFound, "There is no tape %s.", c.Number)
	}
	if m := newMessage(c); m != nil {
		return Message(*m), err
	}
	vm := newPage(c, failed, h.now())
	has, err := h.app.TapeHasSummary(r.Context(), c.Tape)
	if err != nil {
		return nil, err
	}
	if has {
		vm.SummaryURL = routes.CollectionSummaryOfTape(c.Tape.Collection, c.Number)
	}
	return Page(vm), nil
}

func problem(r *http.Request, message string) templ.Component {
	return Message(MessageVM{Number: r.PathValue("id"), Title: copy.CaseBroken, Text: message})
}
