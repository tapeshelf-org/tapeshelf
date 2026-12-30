// Package jobs is the page Jobs: what runs, the queue and what is done. The page about the tape
// of a job and the page "Problems" are two more states of it, in insert.go and problems.go.
//
// It is the example for every other screen; "Add a screen" in AGENTS.md goes through
// its files.
package jobs

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/askbuffer"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the page needs. app.App has it, and fixture.App has it with the sample
// data.
type App interface {
	Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error)
	Job(ctx context.Context, id int64) (*job.Job, error)
	JobTimes(ctx context.Context, jobs []job.Job) (map[int64]app.JobTime, error)
	JobSetbacks(ctx context.Context, jobs []job.Job) (map[int64][]app.Setback, error)
	JobLog(ctx context.Context, id int64) ([]job.LogLine, error)
	Drives() []drives.Drive
	TapeRoom(ctx context.Context, id string, writer *job.Job) (app.TapeRoom, error)
	Overview(ctx context.Context) (app.Overview, error)
	Messages(ctx context.Context) ([]app.Messages, error)
	NotQueuedYet(ctx context.Context) (app.NotQueuedYet, error)
	CheckTape(ctx context.Context, id string) (*job.Job, error)
	CopyTape(ctx context.Context, r copying.Request) (*job.Job, error)
	WriteSnapshotCopy(ctx context.Context, collection string, copy int) (*job.Job, error)

	PauseJob(ctx context.Context, id int64) (*job.Job, error)
	ResumeJob(ctx context.Context, id int64) (*job.Job, error)
	CancelJob(ctx context.Context, id int64) (*job.Job, error)
	RunJobNow(ctx context.Context, id int64) (*job.Job, error)
	MoveJob(ctx context.Context, id int64, to job.Direction) (*job.Job, error)
	RemoveJob(ctx context.Context, id int64) error

	TapeRequest(ctx context.Context, id int64) (app.TapeRequest, error)
	SkipJob(ctx context.Context, id int64, seen *time.Time) (*job.Job, error)
	SnoozeJob(ctx context.Context, id int64, delay time.Duration, seen *time.Time) (*job.Job, error)
	EjectDrive(ctx context.Context, serial, stay string) error
	KeepTape(ctx context.Context, serial, stay string) error
	CleanDrive(ctx context.Context, serial string) (*job.Job, error)

	askbuffer.App
	elsewhere.App
	DriveAgents() remote.HubState

	Problems(ctx context.Context) (app.Problems, error)
	ResolveProblem(ctx context.Context, id int64, action, confirm string) (app.Problem, error)
	ConfirmDeleted(ctx context.Context, path, version string) (scan.Status, error)
}

// The fragments. They are the ids of their elements.
const (
	runningCardID = "jobs-running-card"
	queueID       = "jobs-queue"
	notQueuedID   = "jobs-not-queued"
	doneID        = "jobs-done"
	drivesID      = "jobs-drives"
	problemNoteID = "jobs-problem-note"
	blankID       = "jobs-blank-tapes"
	notifyID      = "jobs-notifications"
	bufferID      = "jobs-buffer"
	awayID        = "jobs-away"

	// The page about the tape of a job. These exist once for each job.
	insertID     = "jobs-insert"
	insertHeadID = "jobs-insert-head"
	insertSideID = "jobs-insert-side"

	problemsID = "jobs-problems" // the page Problems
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
	// The progress of a job comes every second, so this card loads nothing about other jobs. The
	// queue says when the next tape is needed, which changes with it.
	live.Add(runningCardID, access.Read, h.runningCard, events.JobUpdated{}, events.JobProgress{}, events.DriveUpdated{}, events.SettingsUpdated{},
		events.ProblemOpened{}, events.ProblemResolved{})
	live.Add(queueID, access.Read, h.queue, events.QueueChanged{}, events.JobUpdated{}, events.JobProgress{}, events.DriveUpdated{}, events.TapeUpdated{}, events.TripUpdated{})
	live.Add(notQueuedID, access.Read, h.notQueued, events.JobUpdated{}, events.QueueChanged{}, events.CollectionUpdated{}, events.ScanDone{},
		events.TapeUpdated{}, events.DriveUpdated{}, events.BlankTapesChanged{}, events.SnapshotTaken{}, events.TripUpdated{})
	live.Add(doneID, access.Read, h.done, events.JobUpdated{})
	// While files are collected, the card of the drive says when the tape starts.
	live.Add(drivesID, access.Read, h.drives, events.DriveUpdated{}, events.JobUpdated{}, events.JobProgress{}, events.TapeUpdated{})
	live.Add(problemNoteID, access.Read, h.problemNote, events.JobUpdated{}, events.DriveUpdated{}, events.ScanDone{}, events.ProblemOpened{}, events.ProblemResolved{})

	live.Add(blankID, access.Read, h.blank, events.BlankTapesChanged{}, events.QueueChanged{}, events.JobUpdated{}, events.TapeUpdated{}, events.CollectionUpdated{},
		events.ScanDone{}, events.DriveUpdated{})
	askbuffer.Add(live, bufferID, a)
	elsewhere.Add(live, awayID, a, now)
	live.Add(notifyID, access.Read, h.notify) // the settings are on another page

	// A tape can arrive from a trip while somebody looks at the page.
	live.AddFor(insertHeadID, access.Read, h.head, events.JobUpdated{}, events.DriveUpdated{}, events.ProblemOpened{}, events.ProblemResolved{})
	live.AddFor(insertID, access.Read, h.request,
		events.JobUpdated{}, events.QueueChanged{}, events.DriveUpdated{}, events.TapeUpdated{}, events.TripUpdated{}, events.PlacesChanged{},
		events.BlankTapesChanged{}, events.ProblemOpened{}, events.ProblemResolved{})
	live.AddFor(insertSideID, access.Read, h.side, events.JobUpdated{}, events.DriveUpdated{})
	// ScanProgress says that a scan has begun, which takes its questions away.
	live.Add(problemsID, access.Read, h.problems,
		events.JobUpdated{}, events.DriveUpdated{}, events.ScanProgress{}, events.ScanDone{}, events.CollectionUpdated{}, events.ProblemOpened{}, events.ProblemResolved{},
		events.TapeUpdated{}, events.PlacesChanged{}) // where the files are that a check could not read
	return h
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	h.render.OK(w, r, Page(PageVM{
		RunningCard: live.Fragment(runningCardID),
		Buffer:      live.Fragment(bufferID),
		Away:        live.Fragment(awayID),
		Queue:       live.Fragment(queueID),
		NotQueued:   live.Fragment(notQueuedID),
		Done:        live.Fragment(doneID),
		Drives:      live.Fragment(drivesID),
		Problems:    live.Fragment(problemNoteID),
		Blank:       live.Fragment(blankID),
		Notify:      live.Fragment(notifyID),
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
	late, err := h.app.JobSetbacks(r.Context(), page.Items)
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	h.render.OK(w, r, History(newHistory(live.Shell(copy.JobsHistory, layout.Jobs), page, late, h.now())))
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
	times, err := h.app.JobTimes(ctx, page.Items)
	if err != nil {
		return nil, err
	}
	told, err := h.app.Messages(ctx)
	if err != nil {
		return nil, err
	}
	list, now := h.app.Drives(), h.now()
	vm := withSpools(newRunningCard(page.Items, list, times, toldAfter(told), now), page.Items, list, h.app.DriveAgents(), now)
	for i, j := range page.Items {
		if !AsksAboutTape(j) {
			continue
		}
		r, err := h.app.TapeRequest(ctx, j.ID)
		if err != nil {
			return nil, err
		}
		vm.Cards[i].ask(NewQuestion(r, runningCardID))
	}
	return RunningCard(vm), nil
}

func (h *Handler) queue(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, ahead, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	if len(page.Items) == 0 {
		return Queue(QueueVM{}), nil
	}
	var next coming
	if next.times, err = h.app.JobTimes(ctx, page.Items); err != nil {
		return nil, err
	}
	o, err := h.app.Overview(ctx)
	if err != nil {
		return nil, err
	}
	next.changes = o.TapeChanges
	return Queue(newQueue(page.Items, next, h.now())), nil
}

func (h *Handler) done(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, finished, paging.Request{Limit: doneLimit})
	if err != nil {
		return nil, err
	}
	late, err := h.app.JobSetbacks(ctx, page.Items)
	if err != nil {
		return nil, err
	}
	return Done(newDone(page, late, h.now())), nil
}

func (h *Handler) drives(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, underWay, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	list := slices.DeleteFunc(h.app.Drives(), drives.Drive.Forgotten)
	vm := NewDrives(list, h.app.DriveAgents(), page.Items, h.now(), drivesID)
	for i, d := range list {
		if d.Loaded == nil || d.Loaded.Tape == "" || d.State == drives.StateGone {
			continue
		}
		var writer *job.Job
		if k := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Drive == d.Serial && j.Holds(d.Serial) }); k >= 0 {
			writer = &page.Items[k]
		}
		room, err := h.app.TapeRoom(ctx, d.Loaded.Tape, writer)
		if err != nil {
			return nil, err
		}
		vm.Drives[i].Room = roomOf(room)
	}
	return Drives(vm), nil
}

// The actions. Each has a twin in the API that calls the same method of app.

// answer is Live.Answer for a page that somebody may have looked at for a while. If an action
// comes too late, its answer also has the fragment as it is now, so that the message and what
// is on the page fit together.
func (h *Handler) answer(w http.ResponseWriter, r *http.Request, id string, err error) {
	if err != nil {
		if code := app.Explain(err).Code; code == fault.Conflict || code == fault.DriveBusy {
			h.live.AnswerStale(w, r, id, err)
			return
		}
	}
	h.live.Answer(w, r, id, err)
}

func (h *Handler) Pause(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.PauseJob(r.Context(), jobID(r))
	h.answer(w, r, runningCardID, err)
}

func (h *Handler) Resume(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.ResumeJob(r.Context(), jobID(r))
	h.answer(w, r, runningCardID, err)
}

func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CancelJob(r.Context(), jobID(r))
	h.answer(w, r, runningCardID, err)
}

func (h *Handler) RunNow(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.RunJobNow(r.Context(), jobID(r))
	h.answer(w, r, queueID, err)
}

func (h *Handler) Move(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.MoveJob(r.Context(), jobID(r), job.Direction(r.FormValue("to")))
	h.answer(w, r, queueID, err)
}

func (h *Handler) Remove(w http.ResponseWriter, r *http.Request) {
	err := h.app.RemoveJob(r.Context(), jobID(r))
	h.answer(w, r, queueID, err)
}

// Check adds the job that reads a tape back. Other pages have the button too, with fragments
// of their own.
func (h *Handler) Check(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CheckTape(r.Context(), r.PathValue("id"))
	h.answer(w, r, notQueuedID, err)
}

// Copy adds the job that copies a tape, also for the page Copy a tape. Without a number, it is the
// first copy that is missing.
func (h *Handler) Copy(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(cmp.Or(r.FormValue("copy"), "0"))
	if err != nil {
		number = -1 // there is no such copy, and app says so
	}
	_, err = h.app.CopyTape(r.Context(), copying.Request{Tape: r.PathValue("id"), Copy: number, Place: r.FormValue("place")})
	h.answer(w, r, notQueuedID, err)
}

// SnapshotCopy adds the job that writes the newest snapshot of a collection to another chain.
func (h *Handler) SnapshotCopy(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.WriteSnapshotCopy(r.Context(), r.PathValue("id"), int(number(r.FormValue("copy"))))
	h.answer(w, r, notQueuedID, err)
}

// jobID returns the number in the path, also that of a problem.
func jobID(r *http.Request) int64 { return number(r.PathValue("id")) }

// number returns 0 for what is none. No job has this number, so app says that the job
// does not exist.
func number(text string) int64 {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}
	return id
}
