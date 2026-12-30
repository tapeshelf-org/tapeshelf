package jobs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data with actions that are written down.
type recorder struct {
	*fixture.App
	did       []string
	err       error            // what the actions return
	loads     [][]job.State    // of Jobs
	asked     []paging.Request // of Jobs
	broken    error            // what Jobs returns when it is asked for brokenFor
	brokenFor job.State
	noProblem error // what Problems returns
}

func (a *recorder) Problems(ctx context.Context) (app.Problems, error) {
	if a.noProblem != nil {
		return app.Problems{}, a.noProblem
	}
	return a.App.Problems(ctx)
}

func newRecorder() *recorder { return &recorder{App: fixture.Open(fixture.Everyday)} }

func (a *recorder) Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error) {
	a.loads, a.asked = append(a.loads, states), append(a.asked, page)
	if a.broken != nil && slices.Contains(states, a.brokenFor) {
		return paging.Page[job.Job]{}, a.broken
	}
	return a.App.Jobs(ctx, states, page)
}

func (a *recorder) act(what string, id int64) (*job.Job, error) {
	a.did = append(a.did, fmt.Sprintf("%s %d", what, id))
	return &job.Job{ID: id}, a.err
}

func (a *recorder) PauseJob(_ context.Context, id int64) (*job.Job, error) { return a.act("pause", id) }
func (a *recorder) ResumeJob(_ context.Context, id int64) (*job.Job, error) {
	return a.act("resume", id)
}
func (a *recorder) CancelJob(_ context.Context, id int64) (*job.Job, error) {
	return a.act("cancel", id)
}
func (a *recorder) RunJobNow(_ context.Context, id int64) (*job.Job, error) { return a.act("run", id) }
func (a *recorder) MoveJob(_ context.Context, id int64, to job.Direction) (*job.Job, error) {
	return a.act("move "+string(to), id)
}
func (a *recorder) RemoveJob(_ context.Context, id int64) error {
	_, err := a.act("remove", id)
	return err
}

func (a *recorder) SkipJob(_ context.Context, id int64, seen *time.Time) (*job.Job, error) {
	return a.act("skip"+since(seen), id)
}
func (a *recorder) SnoozeJob(_ context.Context, id int64, delay time.Duration, seen *time.Time) (*job.Job, error) {
	return a.act("snooze "+delay.String()+since(seen), id)
}

func since(seen *time.Time) string {
	if seen == nil {
		return ""
	}
	return " waiting since " + seen.Format(time.TimeOnly)
}
func (a *recorder) CheckTape(_ context.Context, id string) (*job.Job, error) {
	a.did = append(a.did, "check "+id)
	return &job.Job{ID: 70}, a.err
}
func (a *recorder) CopyTape(_ context.Context, r copying.Request) (*job.Job, error) {
	a.did = append(a.did, fmt.Sprintf("copy %d of %s for %s", r.Copy, r.Tape, r.Place))
	return &job.Job{ID: 70}, a.err
}
func (a *recorder) WriteSnapshotCopy(_ context.Context, id string, copy int) (*job.Job, error) {
	a.did = append(a.did, fmt.Sprintf("copy %d of the snapshot of %s", copy, id))
	return &job.Job{ID: 70}, a.err
}
func (a *recorder) EjectDrive(_ context.Context, serial, stay string) error {
	a.did = append(a.did, strings.TrimSpace("eject "+serial+" "+stay))
	return a.err
}
func (a *recorder) KeepTape(_ context.Context, serial, stay string) error {
	a.did = append(a.did, "keep "+serial+" "+stay)
	return a.err
}
func (a *recorder) ConfirmDeleted(_ context.Context, path, version string) (scan.Status, error) {
	a.did = append(a.did, "deleted "+path+" "+version)
	return scan.Status{}, a.err
}

func (a *recorder) handler(t *testing.T) *Handler {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
}

// ask sends a request to one handler. The path has the id of a job after /jobs/.
func ask(h http.HandlerFunc, method, pattern, path string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, h)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestPage(t *testing.T) {
	a := newRecorder()
	rec := ask(a.handler(t).Page, "GET", "/jobs", "/jobs")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	for _, id := range []string{runningCardID, queueID, notQueuedID, doneID, drivesID, problemNoteID, blankID, notifyID} {
		if n := strings.Count(rec.Body.String(), ` id="`+id+`"`); n != 1 {
			t.Errorf("the page has the fragment %s %d times", id, n)
		}
	}
	golden.Check(t, "page", templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
}

// The card of the drive says when the tape starts, so it follows the progress of a job as the card of the
// job does.
func TestTheDriveFollowsTheJob(t *testing.T) {
	bus, a := events.New(), newRecorder()
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(bus, a.StillAllowed))
	New(rd, live, a, func() time.Time { return golden.Now })
	server := httptest.NewServer(accesstest.As(accesstest.Owner, http.HandlerFunc(live.Events)))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", server.URL+routes.Events(drivesID, runningCardID, doneID), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Last-Event-ID", strconv.FormatUint(bus.LastID(), 10))
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	lines, sent, text := bufio.NewScanner(response.Body), false, ""
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		if lines.Text() == "event: heartbeat" && !sent {
			bus.Publish(events.JobProgress{Job: 57})
			sent = true
		}
		if text += lines.Text(); lines.Text() == "" && strings.Contains(text, drivesID) {
			break
		}
	}
	if !strings.Contains(text, runningCardID) || !strings.Contains(text, drivesID) || strings.Contains(text, doneID) {
		t.Errorf("the progress of a job brings %q, %v", text, lines.Err())
	}
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

// A section that cannot be loaded does not take the others with it.
func TestPageWithoutItsData(t *testing.T) {
	a := newRecorder()
	a.broken, a.brokenFor = errors.New("disk I/O error"), job.Queued
	rec := ask(a.handler(t).Page, "GET", "/jobs", "/jobs")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `<div id="jobs-queue" class="error" role="alert">`) || !strings.Contains(body, "Ultrium 3000") || !strings.Contains(body, "62%") || strings.Contains(body, "I/O") {
		t.Errorf("status %d, want a message only for the queue:\n%s", rec.Code, body)
	}
}

// The card is loaded for every step forward of a job.
func TestTheCardLoadsOnlyWhatIsUnderWay(t *testing.T) {
	a := newRecorder()
	if _, err := a.handler(t).runningCard(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(a.loads) != 1 || slices.ContainsFunc(a.loads[0], func(s job.State) bool { return s == job.Queued || s == job.Scheduled || s.Finished() }) {
		t.Errorf("it has loaded %v", a.loads)
	}
}

func TestActions(t *testing.T) {
	a := newRecorder()
	h := a.handler(t)
	for _, tt := range []struct {
		handler               http.HandlerFunc
		method, pattern, path string
		did, answer           string
	}{
		{h.Pause, "POST", "/jobs/{id}/pause", "/jobs/57/pause", "pause 57", runningCardID},
		{h.Resume, "POST", "/jobs/{id}/resume", "/jobs/57/resume", "resume 57", runningCardID},
		{h.Cancel, "POST", "/jobs/{id}/cancel", "/jobs/57/cancel", "cancel 57", runningCardID},
		{h.RunNow, "POST", "/jobs/{id}/run-now", "/jobs/61/run-now", "run 61", queueID},
		{h.Move, "POST", "/jobs/{id}/move", "/jobs/59/move?to=up", "move up 59", queueID},
		{h.Remove, "DELETE", "/jobs/{id}", "/jobs/58", "remove 58", queueID},
		{h.Pause, "POST", "/jobs/{id}/pause", "/jobs/last/pause", "pause 0", runningCardID}, // no job has this number
		{h.Skip, "POST", "/jobs/{id}/skip", "/jobs/58/skip", "skip 58", runningCardID},
		{h.Skip, "POST", "/jobs/{id}/skip", "/jobs/58/skip?since=2026-12-18T20:55:00Z", "skip waiting since 20:55:00 58", runningCardID},
		{h.Snooze, "POST", "/jobs/{id}/snooze", "/jobs/58/snooze?seconds=3600&since=2026-12-18T20:55:00.5Z", "snooze 1h0m0s waiting since 20:55:00 58", runningCardID},
		{h.Snooze, "POST", "/jobs/{id}/snooze", "/jobs/58/snooze?seconds=3600", "snooze 1h0m0s 58", runningCardID},
		{h.Snooze, "POST", "/jobs/{id}/snooze", "/jobs/58/snooze?seconds=soon", "snooze 0s 58", runningCardID},
		{h.Eject, "POST", "/drives/{id}/eject", "/drives/HU%201/eject", "eject HU 1", drivesID},
		{h.Eject, "POST", "/drives/{id}/eject", "/drives/HU%201/eject?stay=abc", "eject HU 1 abc", drivesID},
		{h.Keep, "POST", "/drives/{id}/keep", "/drives/HU%201/keep?stay=abc", "keep HU 1 abc", drivesID},
		{h.Check, "POST", "/tapes/{id}/check", "/tapes/T001/check", "check T001", notQueuedID},
		{h.Copy, "POST", "/tapes/{id}/copy", "/tapes/T001/copy?copy=3", "copy 3 of T001 for ", notQueuedID},
		{h.SnapshotCopy, "POST", "/collections/{id}/snapshot/copy", "/collections/docs/snapshot/copy?copy=2", "copy 2 of the snapshot of docs", notQueuedID},
		{h.Copy, "POST", "/tapes/{id}/copy", "/tapes/T001/copy?place=family-house", "copy 0 of T001 for family-house", notQueuedID},
		{h.Copy, "POST", "/tapes/{id}/copy", "/tapes/T001/copy?copy=two", "copy -1 of T001 for ", notQueuedID},
		{h.ConfirmDeleted, "POST", "/scan/confirm-deleted", "/scan/confirm-deleted?path=/storage/a+b&version=v1", "deleted /storage/a b v1", problemsID},
	} {
		a.did, a.err = nil, nil
		rec := ask(tt.handler, tt.method, tt.pattern, tt.path)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `<section id="`+tt.answer+`"`) {
			t.Errorf("%s: %d %s, want the fragment %s", tt.did, rec.Code, rec.Body, tt.answer)
		}
		if !slices.Equal(a.did, []string{tt.did}) {
			t.Errorf("%s has done %q", tt.did, a.did)
		}

		a.err = fault.New(fault.Conflict, "Job 57 is done, so it cannot be paused.")
		rec = ask(tt.handler, tt.method, tt.pattern, tt.path)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<section id="`+tt.answer+`"`) || !strings.Contains(body, `<hx-partial hx-target="#`+tt.answer+`-error"`) || !strings.Contains(body, "Job 57 is done, so it cannot be paused.") {
			t.Errorf("%s: too late is %d %s, want the fragment %s and a message next to it", tt.did, rec.Code, body, tt.answer)
		}

		a.err = fault.Invalid("action", "must be one of the list.")
		rec = ask(tt.handler, tt.method, tt.pattern, tt.path)
		if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.HasPrefix(body, `<hx-partial hx-target="#`+tt.answer+`-error"`) {
			t.Errorf("%s: an error is %d %s, want only a message next to %s", tt.did, rec.Code, body, tt.answer)
		}
	}
}

func TestHistory(t *testing.T) {
	a := newRecorder()
	h := a.handler(t)
	rec := ask(h.History, "GET", "/jobs/history", "/jobs/history?after=abc")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "T002 read back, 172 items") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if want := (paging.Request{Limit: historyLimit, Cursor: "abc"}); a.asked[0] != want {
		t.Errorf("asked for %+v, want %+v", a.asked[0], want)
	}
	a.brokenFor, a.broken = job.Done, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	rec = ask(h.History, "GET", "/jobs/history", "/jobs/history?after=abc")
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.Contains(body, "<h1>This page cannot be shown</h1>") || !strings.Contains(body, `<nav class="sidebar"`) {
		t.Errorf("a page that cannot be loaded: %d %s", rec.Code, body)
	}
	next := newHistory(layout.ShellVM{}, paging.Page[job.Job]{Items: sampleJobs(t, finished...), Next: "a+b"}, nil, golden.Now)
	if next.OlderURL != "/jobs/history?after=a%2Bb" {
		t.Errorf("the link to older jobs is %q", next.OlderURL)
	}
	next.Shell.JobBadge = layout.JobBadge("")
	golden.Check(t, "history", History(next))
	golden.Check(t, "history-empty", History(HistoryVM{Shell: layout.ShellVM{JobBadge: layout.JobBadge("")}}))
}

// The log has the names of files that could not be read, whatever is in them.
func TestLog(t *testing.T) {
	a := newRecorder()
	done, err := a.Jobs(t.Context(), finished, paging.Request{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	id := done.Items[0].ID
	h := a.handler(t)
	if page := ask(h.Page, "GET", "/jobs", "/jobs"); !strings.Contains(page.Body.String(), `href="`+routes.JobLog(id)+`"`) {
		t.Error("the page does not lead to the log")
	}
	if rec := ask(h.Log, "GET", "/jobs/{id}/log", routes.JobLog(id)); rec.Code != 200 || !strings.Contains(rec.Body.String(), done.Items[0].Title) {
		t.Errorf("the log answers %d", rec.Code)
	}
	if rec := ask(h.Log, "GET", "/jobs/{id}/log", routes.JobLog(999)); rec.Code != 404 {
		t.Errorf("the log of no job answers %d", rec.Code)
	}
	lines := []job.LogLine{{At: golden.Now, Text: "“a<b>\xff\n.iso” could not be read."}}
	golden.Check(t, "log", Log(newLog(layout.ShellVM{JobBadge: layout.JobBadge("")}, done.Items[0], nil, lines, golden.Now)))
	golden.Check(t, "log-empty", Log(newLog(layout.ShellVM{JobBadge: layout.JobBadge("")}, done.Items[0], nil, nil, golden.Now)))
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	h := newRecorder().handler(t)
	body := ask(h.Page, "GET", "/jobs", "/jobs").Body.String() + ask(h.ProblemsPage, "GET", "/problems", "/problems").Body.String() +
		ask(h.Insert, "GET", "/jobs/{id}/insert-tape", "/jobs/58/insert-tape").Body.String() +
		html(t, Request(newRequest(sampleRequest(t, fixture.Migration, 58), golden.Now)))
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}

// The drive of the first job of a fresh install has an empty tape before the job, which takes
// 322 GB of it, as the job says. The sample data count nothing of a job on its tape yet.
func TestRoomOfTheFirstTape(t *testing.T) {
	t.Parallel()
	for scenario, want := range map[fixture.Scenario]string{
		fixture.FreshInstall: "1.50 TB free before this job, 1.18 TB after",
		fixture.Everyday:     "350 GB free before this job, 254 GB after",
	} {
		a := &recorder{App: fixture.Open(scenario)}
		c, err := a.handler(t).drives(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if body := html(t, c); !strings.Contains(body, want) {
			t.Errorf("%v: the drive says\n%s", scenario, body)
		}
	}
}
