package snapshots

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// broken is the sample data without the tapes.
type broken struct{ *fixture.App }

func (broken) Tapes(context.Context) ([]library.Tape, error) {
	return nil, errors.New("disk I/O error")
}

type source interface {
	App
	sse.App
	StillAllowed(context.Context) error
}

// get asks for the page with the rest of an address, such as "projects-docs/snapshots".
// element is the one that asks, if it matters.
func get(t *testing.T, a source, address string, element ...string) *httptest.ResponseRecorder {
	t.Helper()
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/{id}/snapshots", h.Page)
	mux.HandleFunc("GET /collections/{id}/snapshots/restore", h.Restore)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/collections/"+address, nil)
	if len(element) > 0 {
		r.Header.Set("HX-Source", element[0])
	}
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	for _, s := range fixture.Scenarios[:2] { // Migration has the same snapshots as Everyday
		rec := get(t, fixture.Open(s), "projects-docs/snapshots")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", s, rec.Code)
		}
		golden.Check(t, "page-"+string(s), templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
	for _, tt := range []struct {
		address, want string
		status        int
	}{
		{"projects-docs/snapshots?as_of=2026-06-30T01:00:00Z", `value="2026-06-30T01:00:00Z" selected`, 200},
		{"projects-docs/snapshots?as_of=nonsense", "Jun 30, 2026", 200},
		{"ps5/snapshots", "PS5 is not a collection of snapshots.", 404},
		{"nothing/snapshots", "There is no collection", 404},
	} {
		if rec := get(t, fixture.Open(fixture.Everyday), tt.address); rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%s: status %d, want %d with %s:\n%s", tt.address, rec.Code, tt.status, tt.want, rec.Body)
		}
	}
	if rec := get(t, broken{fixture.Open(fixture.Everyday)}, "projects-docs/snapshots"); rec.Code != 500 || strings.Contains(rec.Body.String(), "I/O") {
		t.Errorf("without the tapes: %d %s", rec.Code, rec.Body)
	}
}

// taking records which snapshots somebody wants now.
type taking struct {
	*fixture.App
	of  []string
	err error
}

func (a *taking) TakeSnapshot(_ context.Context, id string) (*job.Job, error) {
	a.of = append(a.of, id)
	return nil, a.err
}

func TestTake(t *testing.T) {
	a := &taking{App: fixture.Open(fixture.Everyday)}
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	h := New(rd, live, a, func() time.Time { return golden.Now })
	live.Add("overview-collections", access.Read, func(context.Context) (templ.Component, error) {
		return templ.Raw(`<section id="overview-collections"></section>`), nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /collections/{id}/snapshot", h.Take)
	for _, tt := range []struct {
		target string
		err    error
		status int
		want   string
	}{
		{"div#snapshots-changed", nil, 200, `<div id="snapshots-changed" hidden></div>`},
		{"section#overview-collections", nil, 200, `<section id="overview-collections"></section>`},
		{"section#overview-collections", fault.New(fault.Conflict, "Job 62 takes one."), 409, `<hx-partial hx-target="#overview-collections-error"`},
	} {
		a.of, a.err = nil, tt.err
		r := httptest.NewRequest(http.MethodPost, "/collections/projects-docs/snapshot", nil)
		r.Header.Set("HX-Target", tt.target)
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
		if body := rec.Body.String(); rec.Code != tt.status || !strings.HasPrefix(body, tt.want) || tt.err != nil && !strings.Contains(body, "Job 62 takes one.") || !slices.Equal(a.of, []string{"projects-docs"}) {
			t.Errorf("%s: %d %s, and %q was asked for", tt.target, rec.Code, body, a.of)
		}
	}
}

// docs is a collection with two folders. Each of its tapes has room for 1000 GB.
func docs(set collection.SnapshotSettings) *collection.Collection {
	return &collection.Collection{
		ID: "docs", Name: "Docs", LabelName: "Docs", Kind: collection.Snapshot, Copies: 1, Settings: collection.Settings{Snapshot: &set},
		Folders: []collection.Folder{{Path: "/storage/a"}, {Path: "/storage/b"}}, Volumes: []library.Volume{{Number: 1}},
		State: collection.Active, Statistics: catalog.Statistics{Totals: catalog.Totals{Files: 1000}},
	}
}

func tapeWith(id string, volume int, used int64, place string) library.Tape {
	return library.Tape{ID: id, Name: "Docs Vol. 1", Collection: "docs", Volume: volume, Copy: 1, Condition: library.OK, Place: place, Usage: tape.Usage{Capacity: 1000e9, Free: (1000 - used) * 1e9}}
}

var places = []library.Place{{ID: "home", Name: "Home", HasDrive: true}, {ID: "office", Name: "Office"}}

func snapshot(id int64, tape string, month time.Month, gb int64, full bool) app.Snapshot {
	return app.Snapshot{ID: id, Tape: tape, TakenAt: time.Date(2026, month, 1, 2, 0, 0, 0, golden.Now.Location()), Full: full, SizeBytes: gb * 1e9, Files: 1000, Changed: 1, New: 2, Deleted: 3}
}

// page is about the collection c on Dec 18. as_of can be "".
func page(c *collection.Collection, all app.Snapshots, tapes []library.Tape, asOf string) PageVM {
	return newPage(pageData{collection: c, all: all, tapes: tapes, places: places, root: "/storage", want: wanted{asOf: asOf}, now: golden.Now})
}

// Two volumes, the first of which also has a copy, which is a chain of its own.
func TestChains(t *testing.T) {
	c := docs(collection.SnapshotSettings{EveryMonths: 1, Mode: "incremental"})
	c.Copies, c.CopyPlaces = 2, []string{"office"}
	all := app.Snapshots{
		Taken: []app.Snapshot{
			snapshot(7, "T003", time.December, 400, true), snapshot(5, "T001", time.November, 20, false),
			snapshot(4, "T001", time.October, 30, false), snapshot(3, "T001", time.September, 10, false),
			snapshot(1, "T001", time.August, 300, true),
		},
		Next: &app.NextSnapshot{At: time.Date(2027, time.January, 1, 2, 0, 0, 0, golden.Now.Location()), SizeBytes: 100e9}, EachBytes: 100e9, Room: 6,
	}
	tapes := []library.Tape{tapeWith("T001", 1, 360, "home"), tapeWith("T003", 2, 400, "home"), tapeWith("T009", 1, 400, "home"), tapeWith("T102", 1, 310, "office")}
	tapes[3].Copy = 2
	// The second chain began in October, and had room for December.
	all.Taken[0].Copies = []app.SnapshotCopy{{Copy: 2, Tape: "T102", SizeBytes: 100e9}}
	all.Taken[1].Copies = []app.SnapshotCopy{{Copy: 2, Tape: "T102", SizeBytes: 20e9, Lacks: 3}}
	all.Taken[2].Copies = []app.SnapshotCopy{{Copy: 2, Tape: "T102", Full: true, SizeBytes: 320e9}}
	vm := page(c, all, tapes, "")
	var got []string
	for _, chain := range vm.Chains {
		got = append(got, chain.Tape)
		if (chain.Pace != "") != (chain.Tape == "T003") {
			t.Errorf("%s says %q about the next one", chain.Tape, chain.Pace)
		}
	}
	if strings.Join(got, " ") != "T003 T102 T001" {
		t.Errorf("the chains are %v", got)
	}
	if vm.Chains[0].NextVolume != "Docs Vol. 3" || !strings.Contains(vm.Chains[0].Pace, "6 more snapshots, roughly 6 months") {
		t.Errorf("the pace is %q %q", vm.Chains[0].Pace, vm.Chains[0].NextVolume)
	}
	if second := vm.Chains[1]; second.Copy != "copy 2" || second.Rows[1].Files[0].Text != "997 files, without 3 that had changed by then" || !second.Rows[2].Full {
		t.Errorf("the second chain is %+v", second)
	}
	first := vm.Chains[2]
	if want := (PartVM{PartChanges, "31.00%", "3.00%", "Changes, Oct 1 · 30 GB"}); len(first.Parts) != 4 || first.Parts[2] != want {
		t.Errorf("the parts are %+v", first.Parts)
	}
	if len(first.Legend) != 2 || first.Legend[1].Text != "Changes, 3 from Sep 1 to Nov 1 · about 20 GB each" {
		t.Errorf("the legend is %+v", first.Legend)
	}
	if !strings.HasPrefix(vm.Risk.Text, "This is true for 2 snapshots, on T001.") || vm.Settings.Copies != "2 · also at Office" || vm.Restore.AsOf[1].Label != "Nov 1, 2026 · T001, T102" {
		t.Errorf("with two copies: %q, %q, %+v", vm.Risk, vm.Settings.Copies, vm.Restore)
	}
	golden.Check(t, "content-three-chains", Content(vm))

	// The older snapshots of a lost tape are still on the other one.
	tapes[0].Condition = library.Lost
	if vm := page(c, all, tapes, ""); !strings.HasPrefix(vm.Risk.Text, "This is true for 2 snapshots, on T102.") {
		t.Errorf("with a lost tape: %+v", vm.Risk)
	}
}

// Why another chain does not have the newest snapshot, or what writes it there.
func TestOtherChains(t *testing.T) {
	c := docs(collection.SnapshotSettings{EveryMonths: 1})
	c.Copies = 2
	tapes := []library.Tape{tapeWith("T001", 1, 310, "home")}
	all := app.Snapshots{Taken: []app.Snapshot{snapshot(1, "T001", time.August, 300, true)}}
	if vm := page(c, all, tapes, ""); len(vm.Others) != 0 {
		t.Errorf("nothing is due: %+v", vm.Others)
	}
	all.Copies = []app.ChainDue{{ChainDue: collection.ChainDue{Collection: "docs", Copy: 2, Reason: collection.NotBlank}}}
	vm := page(c, all, tapes, "")
	if len(vm.Others) != 1 || vm.Others[0].Title != "The last snapshot has no copy 2 yet" || !strings.Contains(vm.Others[0].Text, "blank tape") || vm.Settings.Copies != "2 · the second one is not on tape yet" {
		t.Errorf("without a blank tape: %+v, %q", vm.Others, vm.Settings.Copies)
	}
	all.CopyJob = &job.Job{ID: 58, State: job.Waiting, Wait: &job.Wait{Reason: job.ReasonBlankTape}}
	if vm = page(c, all, tapes, ""); len(vm.Others) != 1 || vm.Others[0].Title != "The last snapshot goes on a second tape" || vm.Others[0].Links[0].Href != "/jobs/58/insert-tape" {
		t.Errorf("a job that waits for a tape: %+v", vm.Others)
	}
	golden.Check(t, "content-copy-waits", Content(vm))
	all.CopyJob.Wait = &job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}
	if vm = page(c, all, tapes, ""); vm.Others[0].Links[0].Href != "/jobs/58/insert-tape" {
		t.Errorf("a job that asks whether it may erase a tape: %+v", vm.Others)
	}
}

func TestOneChain(t *testing.T) {
	c := docs(collection.SnapshotSettings{EveryMonths: 6, Mode: "full"})
	tapes := []library.Tape{tapeWith("T001", 1, 800, "home")}
	all := app.Snapshots{
		Taken: []app.Snapshot{snapshot(2, "T001", time.July, 400, true), snapshot(1, "T001", time.January, 400, true)},
		Next:  &app.NextSnapshot{At: golden.Now.AddDate(0, 0, 12), SizeBytes: 400e9}, EachBytes: 400e9,
	}
	vm := page(c, all, tapes, "")
	chain := vm.Chains[0]
	if len(chain.Parts) != 2 || !strings.HasPrefix(chain.Pace, "The next snapshot does not fit") || chain.Legend[0].Text != "Full copies, Jan 1 and Jul 1 · about 400 GB each" {
		t.Errorf("a tape without room: %+v", chain)
	}
	if vm.Settings.Write != "a full copy every time" || vm.Settings.Every != "every 6 months" || !strings.HasSuffix(vm.Risk.Text, "on a second tape for another place.") || !strings.Contains(vm.Risk.Text, "all 2 snapshots") {
		t.Errorf("the settings are %+v, the risk is %q", vm.Settings, vm.Risk)
	}

	all = app.Snapshots{Taken: all.Taken[1:]}
	vm = page(c, all, tapes, "")
	if vm.Chains[0].Pace != "" || !strings.Contains(vm.Risk.Text, "its snapshot goes with it") || vm.Chains[0].Legend[0].Text != "Full copy, Jan 1 · 400 GB" {
		t.Errorf("one snapshot and nothing scheduled: %+v, %q", vm.Chains[0], vm.Risk)
	}

	// Without a schedule, the last changes say how many more there is room for.
	all = app.Snapshots{Taken: []app.Snapshot{snapshot(2, "T001", time.July, 10, false), snapshot(1, "T001", time.January, 400, true)}, EachBytes: 10e9, Room: 59}
	all.Taken[0].LeftOut = 4
	chain = page(c, all, tapes, "").Chains[0]
	if len(chain.Parts) != 2 || len(chain.Legend) != 2 || !strings.Contains(chain.Pace, "about 59 more snapshots, roughly 30 years") || chain.NextVolume != "Docs Vol. 2" {
		t.Errorf("with changes and nothing scheduled: %+v", chain)
	}
	if got := chain.Rows[0].Files; len(got) != 2 || got[0].Text != "1,000 files" || got[1].Text != "without 4 that changed meanwhile or could not be read" || !strings.HasSuffix(got[1].URL, "only=left_out") {
		t.Errorf("a snapshot without some files has %+v", got)
	}
	one := all.Taken[0]
	one.ID, one.TakenAt = 3, one.TakenAt.Add(time.Hour)
	again := all
	again.Taken = append([]app.Snapshot{one}, all.Taken...)
	if got := page(c, again, tapes, "").Chains[0].Legend[1].Text; got != "Changes, 2 on Jul 1 · about 10 GB each" {
		t.Errorf("two on one day: %q", got)
	}
	all.Room = 1000
	if chain = page(c, all, tapes, "").Chains[0]; !strings.Contains(chain.Pace, "room for more than 100 more snapshots. When") {
		t.Errorf("with room for a thousand: %q", chain.Pace)
	}

	c.Volumes = nil
	if vm := page(c, app.Snapshots{}, nil, ""); vm.Empty == "" || vm.Restore != nil || len(vm.Chains) > 0 || vm.Risk.Text != "" {
		t.Errorf("a collection whose first snapshot has not begun: %+v", vm)
	}
}

// What the page says about the next snapshot, and whether one can be taken.
// Each number leads to the list of its files. What was deleted is in the snapshot before.
func TestNumbers(t *testing.T) {
	taken := []app.Snapshot{
		snapshot(3, "T002", time.July, 400, true), snapshot(2, "T001", time.April, 10, false), snapshot(1, "T001", time.January, 400, true),
	}
	taken[1].New, taken[1].Deleted = 0, 0
	vm := page(docs(collection.SnapshotSettings{EveryMonths: 3}), app.Snapshots{Taken: taken},
		[]library.Tape{tapeWith("T001", 1, 410, "home"), tapeWith("T002", 2, 400, "home")}, "")
	got := ""
	for _, chain := range vm.Chains {
		for _, row := range chain.Rows {
			got += row.Day + ":"
			for _, n := range slices.Concat(row.Changed, row.Deleted, row.Files) {
				_, query, _ := strings.Cut(n.URL, "?collection=docs&as_of=")
				got += " " + n.Text + " [" + strings.NewReplacer("T01%3A00%3A00Z", "", "T00%3A00%3A00Z", "").Replace(query) + "]"
			}
			got += "\n"
		}
	}
	// The full copy on a new tape is compared with the snapshot before too.
	if want := `Jul 1, 2026: 1 changed [2026-07-01&only=changed] 2 new [2026-07-01&only=new] 3 deleted [2026-04-01&only=deleted] 1,000 files [2026-07-01]
Apr 1, 2026: 1 changed [2026-04-01&only=changed] 0 new [] 0 deleted [] 1,000 files [2026-04-01]
Jan 1, 2026: everything [] – [] 1,000 files [2026-01-01]
`; got != want {
		t.Errorf("the numbers are\n%s, want\n%s", got, want)
	}
}

func TestStatus(t *testing.T) {
	was := app.Snapshots{Taken: []app.Snapshot{snapshot(1, "T001", time.November, 300, true)}}
	with := func(change func(*app.Snapshots)) app.Snapshots {
		all := was
		change(&all)
		return all
	}
	takes := func(j job.Job) app.Snapshots {
		return with(func(all *app.Snapshots) { j.ID, all.Job = 61, &j })
	}
	for name, tt := range map[string]struct {
		all    app.Snapshots
		change func(*collection.Collection)
		title  string
		says   string
		pill   string
		link   string
		off    bool // nobody can take a snapshot now
	}{
		"nothing to say":      {all: was},
		"running":             {all: takes(job.Job{State: job.Running}), title: copy.SnapshotsJob, pill: "Running", link: "/jobs", off: true},
		"in the queue":        {all: takes(job.Job{State: job.Queued}), title: copy.SnapshotsJob, pill: "In the queue", link: "/jobs", off: true},
		"needs a tape":        {all: takes(job.Job{State: job.Waiting, Wait: &job.Wait{Reason: job.ReasonBlankTape}}), title: copy.SnapshotsJob, pill: "Waiting for a tape", link: "/jobs/61/insert-tape", off: true},
		"asks about a tape":   {all: takes(job.Job{State: job.Waiting, Wait: &job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}}), title: copy.SnapshotsJob, pill: "Waiting for your decision", link: "/jobs/61/insert-tape", off: true},
		"asks something else": {all: takes(job.Job{State: job.Waiting, Wait: &job.Wait{Reason: job.ReasonDecision}}), title: copy.SnapshotsJob, pill: "Waiting for your decision", link: "/jobs", off: true},
		"has a problem":       {all: takes(job.Job{State: job.Stopped}), title: copy.SnapshotsJob, pill: "Stopped with a problem", link: "/jobs", off: true},
		"stopped":             {all: was, change: func(c *collection.Collection) { c.State = collection.Stopped }, title: copy.SnapshotsStopped, link: "/collections/docs/settings", off: true},
		"stopped with a job":  {all: takes(job.Job{State: job.Paused}), change: func(c *collection.Collection) { c.State = collection.Stopped }, title: copy.SnapshotsJob, pill: "Paused", link: "/jobs", off: true},
		"for later":           {change: func(c *collection.Collection) { c.State = collection.Later }, title: copy.SnapshotsLater, says: "Take one now"},
		"without files":       {change: func(c *collection.Collection) { c.Statistics.Files = 0 }, title: copy.SnapshotsNoFiles, link: "/collections/docs/settings"},
		"after a recovery":    {all: was, change: func(c *collection.Collection) { c.Folders[1].Unseen = true }, title: copy.SnapshotsUnseen, says: "/storage/b since"},
		"no tape for the first one": {
			all:   app.Snapshots{First: &collection.NotQueued{Reason: collection.NotBlank, Snapshot: true}},
			title: copy.SnapshotsNotYet, pill: copy.NotQueuedBlank,
		},
		"skipped":   {link: "/jobs", all: with(func(all *app.Snapshots) { all.Skipped = golden.Now.AddDate(0, 0, -3) }), title: copy.SnapshotsSkipped, says: "On Dec 15, 21:24, a job ended without a snapshot"},
		"taken out": {all: with(func(all *app.Snapshots) { all.Skipped = golden.Now.AddDate(0, 0, 12) }), title: copy.SnapshotsSkipped, says: "The one of Dec 30, 21:24 was taken out of the queue."},
	} {
		c := docs(collection.SnapshotSettings{EveryMonths: 1})
		if tt.change != nil {
			tt.change(c)
		}
		vm := page(c, tt.all, []library.Tape{tapeWith("T001", 1, 300, "home")}, "")
		s := vm.Status
		link := ""
		if len(s.Links) > 0 {
			link = s.Links[0].Href
		}
		if s.Title != tt.title || !strings.Contains(s.Text, tt.says) || s.Pill != tt.pill || link != tt.link || vm.Take.Disabled != tt.off {
			t.Errorf("%s: %+v, and the button is off: %t", name, s, vm.Take.Disabled)
		}
		if vm.Empty != "" {
			t.Errorf("%s: the page says %q too", name, vm.Empty)
		}
		if name == "needs a tape" {
			golden.Check(t, "content-job-waits", Content(vm))
		}
	}
}

// A chain is history, whatever has become of its tape.
func TestTapeOfAChain(t *testing.T) {
	all := app.Snapshots{Taken: []app.Snapshot{snapshot(2, "T001", time.November, 10, false), snapshot(1, "T001", time.August, 300, true)}, EachBytes: 10e9}
	for name, tt := range map[string]struct {
		change           func(*library.Tape)
		pill, note, used string
		pace             string
		risk             bool
	}{
		"full":       {func(tape *library.Tape) { tape.Full = true }, "", "", "at Home", copy.SnapshotsNoMore, true},
		"no room":    {func(*library.Tape) {}, "", "", "at Home", copy.SnapshotsNoRoom, true},
		"lost":       {func(tape *library.Tape) { tape.Condition = library.Lost }, "Lost", copy.SnapshotsTapeLost, "", copy.SnapshotsNoMore, false},
		"damaged":    {func(tape *library.Tape) { tape.Condition = library.Damaged }, "Damaged", copy.SnapshotsTapeDamaged, "", copy.SnapshotsNoMore, false},
		"destroyed":  {func(tape *library.Tape) { tape.Condition = library.Destroyed }, "Destroyed", copy.SnapshotsTapeGone, "", copy.SnapshotsNoMore, false},
		"retired":    {func(tape *library.Tape) { tape.Condition = library.Retired }, "Retired", copy.SnapshotsTapeGone, "", copy.SnapshotsNoMore, false},
		"replaced":   {func(tape *library.Tape) { tape.Condition = library.Replaced }, "Replaced", copy.SnapshotsTapeMoved, "", copy.SnapshotsNoMore, false},
		"suspect":    {func(tape *library.Tape) { tape.Suspect, tape.Full = true, true }, "Suspect", copy.SnapshotsTapeSuspect, "at Home", copy.SnapshotsNoMore, true},
		"on its way": {func(tape *library.Tape) { tape.Trip = 4 }, "", "", "on the way to Office", copy.SnapshotsNoRoom, true},
	} {
		tape := tapeWith("T001", 1, 310, "home")
		tt.change(&tape)
		c := docs(collection.SnapshotSettings{EveryMonths: 1})
		vm := newPage(pageData{collection: c, all: all, tapes: []library.Tape{tape}, places: places, trips: []library.Trip{{ID: 4, To: "office"}}, root: "/storage", now: golden.Now})
		chain := vm.Chains[0]
		_, used, _ := strings.Cut(chain.Used, " · ")
		if chain.Pill != tt.pill || chain.Note != tt.note || used != tt.used || chain.Pace != tt.pace || (vm.Risk.Text != "") != tt.risk || len(chain.Rows) != 2 || vm.Restore == nil {
			t.Errorf("%s: %+v, risk %q", name, chain, vm.Risk)
		}
	}
	// A second copy that nobody has written does not protect anything.
	c := docs(collection.SnapshotSettings{EveryMonths: 1})
	c.Copies = 2
	if vm := page(c, all, []library.Tape{tapeWith("T001", 1, 310, "home")}, ""); vm.Risk.Text == "" || vm.Settings.Copies != "2 · the second one begins with the next snapshot" {
		t.Errorf("with a second copy that is missing: %q, %q", vm.Risk, vm.Settings.Copies)
	}
}

// Every choice has another name, however close together the snapshots are.
func TestLabels(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	at := func(text string) time.Time {
		at, err := time.Parse(time.RFC3339, text)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	taken := []app.Snapshot{
		{ID: 7, TakenAt: at("2026-12-18T20:05:00Z")},
		{ID: 6, TakenAt: at("2026-12-17T20:05:31Z")},
		{ID: 5, TakenAt: at("2026-12-17T20:05:02Z")},
		{ID: 4, TakenAt: at("2026-12-17T08:00:00Z")},
		{ID: 3, TakenAt: at("2026-10-25T01:00:00Z")}, // the second 02:00 of that night
		{ID: 2, TakenAt: at("2026-10-25T00:00:00Z")},
		{ID: 1, TakenAt: at("2025-10-25T00:00:00Z")},
	}
	got := labelsOf(taken, golden.Now.In(berlin))
	for id, want := range map[int64]string{
		7: "Dec 18, 2026", 6: "Dec 17, 2026, 21:05:31", 5: "Dec 17, 2026, 21:05:02", 4: "Dec 17, 2026, 09:00",
		3: "Oct 25, 2026, 02:00 CET", 2: "Oct 25, 2026, 02:00 CEST", 1: "Oct 25, 2025",
	} {
		if got[id] != want {
			t.Errorf("snapshot %d is %q, want %q", id, got[id], want)
		}
	}

	// Each choice is exactly its snapshot.
	vm := page(docs(collection.SnapshotSettings{EveryMonths: 1}), app.Snapshots{Taken: taken}, nil, "2026-10-25T00:00:00Z")
	for i, one := range vm.Restore.AsOf {
		if one.Value != taken[i].TakenAt.Format(time.RFC3339) || one.Selected != (taken[i].ID == 2) {
			t.Errorf("the choice %d is %+v", i, one)
		}
	}
}

// The time in the address does not have to be that of a snapshot.
func TestWanted(t *testing.T) {
	all := app.Snapshots{Taken: []app.Snapshot{snapshot(3, "T001", time.October, 10, false), snapshot(2, "T001", time.November, 10, false), snapshot(1, "T001", time.August, 300, true)}}
	november := stamp(all.Taken[1].TakenAt)
	for asOf, tt := range map[string]struct {
		chosen int
		note   string
	}{
		"":                     {-1, ""},
		"nonsense":             {-1, ""},
		november:               {1, ""}, // also if a clock that was wrong has given the next one an earlier time
		"2026-09-15T00:00:00Z": {2, "The last snapshot before it is chosen."},
		"2026-01-15T00:00:00Z": {-1, "nothing can come back from then"},
	} {
		vm := page(docs(collection.SnapshotSettings{EveryMonths: 1}), all, []library.Tape{tapeWith("T001", 1, 310, "home")}, asOf).Restore
		chosen := slices.IndexFunc(vm.AsOf, func(one OptionVM) bool { return one.Selected })
		if chosen != tt.chosen || (tt.note == "") != (vm.Note == "") || !strings.Contains(vm.Note, tt.note) || (vm.Plan != nil) != (tt.chosen >= 0) {
			t.Errorf("%q: the choice %d with %q, and the plan %+v", asOf, chosen, vm.Note, vm.Plan)
		}
	}
}

// planning records the dry runs.
type planning struct {
	*fixture.App
	asked []string
	plan  *restoring.Plan // instead of that of the samples
	err   error
	// damaged refuses the first dry run, because only a damaged tape has it.
	damaged bool
}

func (a *planning) DryRunJob(ctx context.Context, kind string, params json.RawMessage) (*restoring.Plan, error) {
	a.asked = append(a.asked, kind+" "+string(params))
	if a.damaged && !strings.Contains(string(params), `"allow_damaged_tapes":true`) {
		f := fault.New(fault.Conflict, "Only T001 has what is selected.")
		f.Details = map[string]any{"tapes": []string{"T001"}}
		return nil, f
	}
	if a.plan != nil || a.err != nil {
		return a.plan, a.err
	}
	return a.App.DryRunJob(ctx, kind, params)
}

func TestRestore(t *testing.T) {
	a := &planning{App: fixture.Open(fixture.Everyday)}
	rec := get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z&path=/storage", "form#snapshots-choice")
	golden.Check(t, "restore", templ.Raw(rec.Body.String()))
	// The time of the snapshot and not the one of the request, and no folder: so it never goes
	// back to where the files were.
	want := `restore {"files":[],"items":[],"folders":[{"collection":"projects-docs","path":"/storage"}],"as_of":"2026-06-30T01:00:00Z","to":"","on_conflict":"rename"}`
	if len(a.asked) != 1 || a.asked[0] != want {
		t.Errorf("the dry run is %q", a.asked)
	}
	if got := rec.Header().Get("HX-Replace-Url"); got != routes.SnapshotsAsOf("projects-docs", "2026-06-30T01:00:00Z") {
		t.Errorf("the address becomes %q", got)
	}

	// A folder, and a time between two snapshots.
	rec = get(t, a, "projects-docs/snapshots/restore?as_of=2026-07-30T12:00:00%2B02:00&path=/storage/docs", "form#snapshots-choice")
	body := rec.Body.String()
	for _, want := range []string{"/storage/docs/ as it was on Jun 30, 2026", `name="as_of" value="2026-06-30T01:00:00Z"`, `name="folder" value="projects-docs:/storage/docs"`, "/storage/restore/projects-docs-2026-06-30-020000/", "Restore · insert T009"} {
		if !strings.Contains(body, want) {
			t.Errorf("the plan for a folder lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `name="to"`) {
		t.Error("the form names a folder for the files")
	}
	if got := rec.Header().Get("HX-Replace-Url"); got != routes.SnapshotsFolder("projects-docs", "2026-06-30T01:00:00Z", "/storage/docs") {
		t.Errorf("the address becomes %q", got)
	}

	if got := get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z", "section#snapshots-plan").Header().Get("HX-Replace-Url"); got != "" {
		t.Errorf("the page loses its place, because its address becomes %q", got)
	}

	// Which tape to insert.
	on := func(numbers ...string) (all []collection.OnTapes) {
		for _, number := range numbers {
			all = append(all, collection.OnTapes{Tape: library.Tape{ID: number, Condition: library.OK}})
		}
		return all
	}
	for _, tt := range []struct {
		tapes, inside, never []string
		want                 string
	}{
		{[]string{"T009", "T001"}, nil, []string{"T001"}, ">Restore · insert T009<"},
		{[]string{"T009"}, []string{"T009"}, nil, ">Restore<"},
		{[]string{"T009", "T001"}, []string{"T009"}, nil, ">Restore · insert T001<"},
		{[]string{"T009", "T001"}, nil, nil, ">Restore · insert T009, then T001<"},
		{[]string{"T009", "T001", "T002"}, nil, nil, ">Restore · insert 3 tapes<"},
	} {
		a.plan = &restoring.Plan{To: "/storage/restore/x", Tapes: on(tt.tapes...), InDrive: tt.inside, CannotRead: tt.never, AsOf: new(golden.Now)}
		body := strings.Join(strings.Fields(get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z").Body.String()), " ")
		if !strings.Contains(strings.NewReplacer("> ", ">", " <", "<").Replace(body), tt.want) {
			t.Errorf("%v with %v in a drive: no button %q in %s", tt.tapes, tt.inside, tt.want, body)
		}
	}

	// If no drive here can read any of the tapes, that takes the place of the button.
	a.plan = &restoring.Plan{To: "/storage/restore/x", Tapes: on("T001"), CannotRead: []string{"T001"}, AsOf: new(golden.Now)}
	body = get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z").Body.String()
	if !strings.Contains(body, "No drive here can read T001, and only this tape has what is selected.") || strings.Contains(body, "<button") || strings.Contains(body, "/storage/restore/x") {
		t.Errorf("the plan without a tape that can be read is %s", body)
	}

	// What only a damaged tape has comes back after a question. The button for the rest is there only if there is a rest.
	bad := []collection.OnTapes{{Tape: library.Tape{ID: "T001", Condition: library.Damaged}, Amount: catalog.Amount{Files: 7, Bytes: 7e9}}}
	a.plan, a.damaged = &restoring.Plan{To: "/storage/restore/x", Amount: bad[0].Amount, Rest: collection.Rest{Amount: bad[0].Amount, Tapes: bad}, Tapes: bad, AsOf: new(golden.Now)}, true
	rec = get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z")
	golden.Check(t, "restore-damaged", templ.Raw(rec.Body.String()))
	if n := strings.Count(rec.Body.String(), "<button"); n != 1 {
		t.Errorf("the plan from a damaged tape has %d buttons, want the one that asks", n)
	}
	a.damaged, a.plan.OnNoTape, a.plan.Tapes = false, 7, on("T009")
	if n := strings.Count(get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z").Body.String(), "<button"); n != 2 {
		t.Errorf("the plan from a damaged and another tape has %d buttons, want 2", n)
	}

	// A refusal has no button, and an error does not look like a plan.
	a.plan, a.err = nil, fault.Invalid("as_of", "is before the first snapshot of Projects & docs.")
	body = get(t, a, "projects-docs/snapshots/restore?as_of=2020-06-30T00:00:00Z").Body.String()
	if !strings.Contains(body, "The date is before the first snapshot of Projects &amp; docs.") || strings.Contains(body, "<button") {
		t.Errorf("a refusal answers %s", body)
	}
	a.err = errors.New("disk on fire")
	if rec = get(t, a, "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z"); rec.Code != 500 || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(rec.Body.String(), `id="snapshots-plan"`) {
		t.Errorf("an error answers %d %s", rec.Code, rec.Body)
	}
	for address, status := range map[string]int{"projects-docs/snapshots/restore?as_of=yesterday": 400, "ps5/snapshots/restore?as_of=2026-06-30T01:00:00Z": 404, "x/snapshots/restore?as_of=2026-06-30T01:00:00Z": 404} {
		if rec = get(t, a, address); rec.Code != status {
			t.Errorf("%s answers %d, want %d", address, rec.Code, status)
		}
	}
}

func TestSpan(t *testing.T) {
	for months, want := range map[int]string{1: "1 month", 11: "11 months", 12: "1 year", 17: "1 year", 18: "2 years", 108: "9 years"} {
		if got := span(months); got != want {
			t.Errorf("%d months are %q, want %q", months, got, want)
		}
	}
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	body := get(t, fixture.Open(fixture.Everyday), "projects-docs/snapshots").Body.String() +
		get(t, fixture.Open(fixture.FreshInstall), "projects-docs/snapshots").Body.String() +
		get(t, fixture.Open(fixture.Everyday), "projects-docs/snapshots/restore?as_of=2026-06-30T01:00:00Z").Body.String()
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}
