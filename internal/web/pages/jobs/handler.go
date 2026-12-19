// Package jobs is the page Jobs: what runs, the queue and what is done.
//
// It is the example for every other screen; "Add a screen" in AGENTS.md goes through
// its files.
package jobs

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// App is what the page needs. app.App has it, and fixture.Everyday has it with the
// sample data.
type App interface {
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Drives() []drives.Drive

	PauseJob(ctx context.Context, id int64) (*job.Job, error)
	ResumeJob(ctx context.Context, id int64) (*job.Job, error)
	CancelJob(ctx context.Context, id int64) (*job.Job, error)
	RunJobNow(ctx context.Context, id int64) (*job.Job, error)
	MoveJob(ctx context.Context, id int64, to job.Direction) (*job.Job, error)
	RemoveJob(ctx context.Context, id int64) error
}

// The fragments. They are the ids of their elements.
const (
	runningCardID = "jobs-running-card"
	queueID       = "jobs-queue"
	doneID        = "jobs-done"
	drivesID      = "jobs-drives"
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
	// The progress of a job comes every second, so this card loads nothing else.
	live.Add(runningCardID, access.Read, h.runningCard, events.JobUpdated{}, events.JobProgress{})
	live.Add(queueID, access.Read, h.queue, events.QueueChanged{}, events.JobUpdated{})
	live.Add(doneID, access.Read, h.done, events.JobUpdated{})
	live.Add(drivesID, access.Read, h.drives, events.DriveUpdated{}, events.JobUpdated{})
	return h
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, Page(PageVM{
		RunningCard: live.Fragment(runningCardID),
		Queue:       live.Fragment(queueID),
		Done:        live.Fragment(doneID),
		Drives:      live.Fragment(drivesID),
		Shell:       live.Shell(copy.Jobs, layout.Jobs),
	}))
}

// History has all finished jobs, one page after the other. It does not change while
// somebody looks at it.
func (h *Handler) History(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	page, err := h.app.Jobs(r.Context(), finished, paging.Request{Limit: historyLimit, Cursor: r.URL.Query().Get("after")})
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	h.render.OK(w, r, History(newHistory(live.Shell(copy.JobsHistory, layout.Jobs), page, h.now())))
}

// What the fragments load.

var (
	underWay = []job.State{job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped}
	ahead    = []job.State{job.Queued, job.Scheduled}
	finished = []job.State{job.Done, job.Cancelled, job.Failed}
)

const (
	doneLimit    = 10 // in the fragment, which is loaded for every step of a job
	historyLimit = 50
)

func (h *Handler) runningCard(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, underWay, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	return RunningCard(newRunningCard(page.Items, h.now())), nil
}

func (h *Handler) queue(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, ahead, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	return Queue(newQueue(page.Items, h.now())), nil
}

func (h *Handler) done(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, finished, paging.Request{Limit: doneLimit})
	if err != nil {
		return nil, err
	}
	return Done(newDone(page, h.now())), nil
}

func (h *Handler) drives(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, underWay, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	return Drives(newDrives(h.app.Drives(), page.Items)), nil
}

// The actions. Each has a twin in the API that calls the same method of app.

func (h *Handler) Pause(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.PauseJob(r.Context(), jobID(r))
	h.live.Answer(w, r, runningCardID, err)
}

func (h *Handler) Resume(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ResumeJob(r.Context(), jobID(r))
	h.live.Answer(w, r, runningCardID, err)
}

func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CancelJob(r.Context(), jobID(r))
	h.live.Answer(w, r, runningCardID, err)
}

func (h *Handler) RunNow(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.RunJobNow(r.Context(), jobID(r))
	h.live.Answer(w, r, queueID, err)
}

func (h *Handler) Move(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.MoveJob(r.Context(), jobID(r), job.Direction(r.FormValue("to")))
	h.live.Answer(w, r, queueID, err)
}

func (h *Handler) Remove(w http.ResponseWriter, r *http.Request) {
	err := h.app.RemoveJob(r.Context(), jobID(r))
	h.live.Answer(w, r, queueID, err)
}

// jobID returns the number in the path. Without one it is 0, which no job has, so app
// says that the job does not exist.
func jobID(r *http.Request) int64 {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0
	}
	return id
}
