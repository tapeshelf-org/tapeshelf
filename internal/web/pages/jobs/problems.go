package jobs

import (
	"context"
	"net/http"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// ProblemsPage is the page with everything that waits for a decision.
func (h *Handler) ProblemsPage(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	// Only the sample data have examples, and they stay so.
	p, err := h.app.Problems(r.Context())
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	h.render.OK(w, r, ProblemsPage(ProblemsPageVM{
		Sub:   problemsSub(p),
		List:  live.Fragment(problemsID),
		Shell: live.Shell(copy.Problems, layout.Jobs),
	}))
}

// What the fragments load.

func (h *Handler) problems(ctx context.Context) (templ.Component, error) {
	p, err := h.app.Problems(ctx)
	if err != nil {
		return nil, err
	}
	return Problems(newProblems(p, h.now())), nil
}

func (h *Handler) problemNote(ctx context.Context) (templ.Component, error) {
	p, err := h.app.Problems(ctx)
	if err != nil {
		return nil, err
	}
	return ProblemNote(newProblemNote(p)), nil
}

// The actions.

// Resolve answers a problem. The form that erases a tape sends the word that somebody has
// typed, and app checks it.
func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ResolveProblem(r.Context(), jobID(r), r.FormValue("action"), r.FormValue(ui.ConfirmField))
	h.answer(w, r, problemsID, err)
}

// ConfirmDeleted is "I deleted them". The form has the version that the user has seen, so
// app refuses it if there is something else now.
func (h *Handler) ConfirmDeleted(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ConfirmDeleted(r.Context(), r.FormValue("path"), r.FormValue("version"))
	h.answer(w, r, problemsID, err)
}
