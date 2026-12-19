package jobs

import (
	"context"
	"net/http"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

// ProblemsPage is the page with everything that waits for a decision.
func (h *Handler) ProblemsPage(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, ProblemsPage(ProblemsPageVM{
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

// Scan looks at the folders again.
func (h *Handler) Scan(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.StartScan(r.Context(), scan.Options{})
	h.live.Answer(w, r, problemsID, err)
}

// ConfirmDeleted is "I deleted them". The form has the version that the user has seen, so
// app refuses it if there is something else now.
func (h *Handler) ConfirmDeleted(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ConfirmDeleted(r.Context(), r.FormValue("path"), r.FormValue("version"))
	h.live.Answer(w, r, problemsID, err)
}
