package jobs

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
)

// Insert is the page about the tape that a job needs.
func (h *Handler) Insert(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	id := jobID(r)
	request, err := h.app.TapeRequest(r.Context(), id)
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	h.render.OK(w, r, InsertPage(InsertPageVM{
		Head:    live.Fragment(headID(id)),
		Request: live.Fragment(requestID(id)),
		Side:    live.Fragment(sideID(id)),
		Shell:   live.Shell(newHead(request, h.now()).Title, layout.Jobs),
	}))
}

// What the fragments load. The argument is the number of a job. It comes from the browser.

func (h *Handler) head(ctx context.Context, arg string) (templ.Component, error) {
	r, err := h.app.TapeRequest(ctx, number(arg))
	if err != nil {
		return nil, err
	}
	return InsertHead(newHead(r, h.now())), nil
}

func (h *Handler) request(ctx context.Context, arg string) (templ.Component, error) {
	r, err := h.app.TapeRequest(ctx, number(arg))
	if err != nil {
		return nil, err
	}
	return Request(newRequest(r, h.now())), nil
}

func (h *Handler) side(ctx context.Context, arg string) (templ.Component, error) {
	r, err := h.app.TapeRequest(ctx, number(arg))
	if err != nil {
		return nil, err
	}
	return Side(newSide(r, h.now())), nil
}

// The actions. The page Jobs has the same buttons, with its own fragments.

func (h *Handler) Skip(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.SkipJob(r.Context(), jobID(r), seen(r))
	h.answer(w, r, runningCardID, err)
}

// Snooze gets the number of seconds, like its twin. app refuses one that makes no sense.
func (h *Handler) Snooze(w http.ResponseWriter, r *http.Request) {
	delay := time.Duration(0)
	if seconds, err := strconv.ParseInt(r.FormValue("seconds"), 10, 32); err == nil {
		delay = time.Duration(seconds) * time.Second
	}
	_, err := h.app.SnoozeJob(r.Context(), jobID(r), delay, seen(r))
	h.answer(w, r, runningCardID, err)
}

// seen returns since when the job on the page has been waiting. Without it, or if it is no time,
// the button acts on whatever the job waits for.
func seen(r *http.Request) *time.Time {
	at, err := time.Parse(time.RFC3339Nano, r.FormValue("since"))
	if err != nil {
		return nil
	}
	return &at
}

// Clean puts a cleaning before the queue of a drive.
func (h *Handler) Clean(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CleanDrive(r.Context(), r.PathValue("id"))
	h.answer(w, r, problemsID, err)
}

// Eject answers when the tape is out, which can take some minutes.
func (h *Handler) Eject(w http.ResponseWriter, r *http.Request) {
	err := h.app.EjectDrive(r.Context(), r.PathValue("id"), r.FormValue("stay"))
	h.answer(w, r, drivesID, err)
}

// Keep leaves a tape in the drive that would come out by itself. Every page that says so has the
// button.
func (h *Handler) Keep(w http.ResponseWriter, r *http.Request) {
	err := h.app.KeepTape(r.Context(), r.PathValue("id"), r.FormValue("stay"))
	h.answer(w, r, drivesID, err)
}
