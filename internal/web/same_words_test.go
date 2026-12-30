package web

import (
	"context"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// changedApp is the sample data with other collections and tapes. Several pages show the same
// thing, and these tests compare what they say about it.
type changedApp struct {
	*fixture.App
	collections func([]collection.Collection)
	tapes       func([]library.Tape)
	job         func(*job.Job) // the one that has begun
	due         []app.CopyDue  // why the copies are not made
	drives      []drives.Drive // in place of those of the sample data, if there are some
	hub         *remote.HubState
}

func (a changedApp) Drives() []drives.Drive {
	if a.drives == nil {
		return a.App.Drives()
	}
	return slices.Clone(a.drives)
}

func (a changedApp) DriveAgents() remote.HubState {
	if a.hub == nil {
		return a.App.DriveAgents()
	}
	return *a.hub
}

func (a changedApp) Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error) {
	if a.job == nil {
		return a.App.Jobs(ctx, states, page)
	}
	all, err := a.App.Jobs(ctx, nil, page)
	if i := slices.IndexFunc(all.Items, func(j job.Job) bool { return j.State == job.Running }); i >= 0 {
		a.job(&all.Items[i])
	}
	if len(states) > 0 {
		all.Items = slices.DeleteFunc(all.Items, func(j job.Job) bool { return !slices.Contains(states, j.State) })
	}
	return all, err
}

func (a changedApp) Collections(ctx context.Context) ([]collection.Collection, error) {
	all, err := a.App.Collections(ctx)
	if a.collections != nil {
		a.collections(all)
	}
	return all, err
}

func (a changedApp) Collection(ctx context.Context, id string) (*collection.Collection, error) {
	all, err := a.Collections(ctx)
	if i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id }); err == nil && i >= 0 {
		return &all[i], nil
	}
	return a.App.Collection(ctx, id)
}

func (a changedApp) Changes(ctx context.Context) (*collection.NASChanges, error) {
	n, err := a.App.Changes(ctx)
	if err != nil {
		return nil, err
	}
	for i := range n.Collections {
		if n.Collections[i].Collection, err = a.Collection(ctx, n.Collections[i].Collection.ID); err != nil {
			return nil, err
		}
	}
	return n, nil
}

func (a changedApp) Tapes(ctx context.Context) ([]library.Tape, error) {
	all, err := a.App.Tapes(ctx)
	if a.tapes != nil {
		a.tapes(all)
	}
	return all, err
}

func (a changedApp) CopiesNotQueued(context.Context) ([]app.CopyDue, error) { return a.due, nil }

var (
	tag    = regexp.MustCompile(`<[^>]*>`)
	spaces = regexp.MustCompile(`\s+`)
)

// textOf returns the element with an id of a page as text, also what only a screen reader says.
// The text begins after from and ends before until.
func textOf(t *testing.T, pages http.Handler, url, from, until string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	pages.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	_, body, found := strings.Cut(rec.Body.String(), from)
	if rec.Code != http.StatusOK || !found {
		t.Fatalf("%s has the status %d and has %q: %t", url, rec.Code, from, found)
	}
	if body, _, found = strings.Cut(body, until); !found {
		t.Fatalf("%s does not have %q after %q", url, until, from)
	}
	return html.UnescapeString(spaces.ReplaceAllString(tag.ReplaceAllString(body, " "), " "))
}

func pagesOf(a App) http.Handler {
	return accesstest.As(accesstest.Owner, DemoRoutes(slog.New(slog.DiscardHandler), Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()}))
}

// Every page that shows a volume says the same about its copies, and none counts one that is not
// finished. PS4 Vol. 2 on T004 keeps two.
func TestEveryPageCountsTheSameCopies(t *testing.T) {
	t.Parallel()
	first := library.Copy{Number: 1, Tape: "T004", Place: "home", State: library.CopyWritten}
	second := func(state library.CopyState, change func(*library.Copy)) []library.Copy {
		c := library.Copy{Number: 2, Tape: "T104", Place: "family-house", State: state}
		if change != nil {
			change(&c)
		}
		return []library.Copy{first, c}
	}
	const without = "Still without a second copy: Vol. 2"
	for _, tt := range []struct {
		name     string
		copies   []library.Copy
		older    []library.OlderCopy
		only     bool
		good     int
		tapes    string // the title in the details of the tape, and the line of the page Files
		list     string // of the page Tapes
		card     string // on the page Collections
		overview string
		settings string // "" if the volume has its copies or a job for them
	}{
		{"complete", second(library.CopyWritten, nil), nil, false, 2, "2 copies, as the collection asks", "2/2", "2 copies", "2 of 2 copies", ""},
		{"queued", second(library.CopyQueued, nil), nil, false, 1, "Copy 2 is in the queue", "1/2 · queued", "copy 2 queued · T104", "1 of 2 copies, copy 2 queued · T104", ""},
		{"being written", second(library.CopyWritten, func(c *library.Copy) { c.Incomplete, c.Job, c.Works = true, 57, true }), nil, false,
			1, "Copy 2 is being made", "1/2 · being made", "copy 2 being made", "1 of 2 copies, copy 2 being made", without},
		{"its job is paused", second(library.CopyWritten, func(c *library.Copy) { c.Incomplete, c.Job = true, 57 }), nil, false,
			1, "Copy 2 is not finished", "1/2 · job waits", "copy 2 not finished (its job waits)", "1 of 2 copies, copy 2 not finished (its job waits)", without},
		{"cancelled halfway", second(library.CopyWritten, func(c *library.Copy) { c.Incomplete = true }), nil, false,
			1, "Copy 2 is not finished", "1/2 · not finished", "copy 2 not finished", "1 of 2 copies, copy 2 not finished", without},
		{"cancelled halfway in place of a lost one", second(library.CopyQueued, func(c *library.Copy) { c.Incomplete = true }), nil, false,
			1, "Copy 2 is not finished", "1/2 · not finished", "copy 2 not finished", "1 of 2 copies, copy 2 not finished", without},
		{"lost", second(library.CopyLost, nil), nil, false, 1, "Copy 2 is missing", "1/2 · not queued", "copy 2 lost", "1 of 2 copies, copy 2 lost", without},
		{"only an older one", []library.Copy{{Number: 1, State: library.CopyLost, Tape: "T090"}}, []library.OlderCopy{{Copy: first, Name: "PS4 Vol. 2"}}, true,
			0, "", "–", "copy 1 lost", "0 of 1 copy, copy 1 lost", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := changedApp{App: fixture.Open(fixture.Everyday), collections: func(all []collection.Collection) {
				for i := range all {
					if all[i].ID == "ps4" {
						v := slices.Clone(all[i].Volumes)
						v[1].Copies, v[1].Older, v[1].OnlyOlder = tt.copies, tt.older, tt.only
						if got := v[1].GoodCopies(); got != tt.good {
							t.Errorf("GoodCopies is %d, want %d", got, tt.good)
						}
						all[i].Volumes = v
					}
				}
			}, tapes: func(all []library.Tape) {
				if i := slices.IndexFunc(all, func(one library.Tape) bool { return one.ID == "T004" }); tt.only {
					all[i].PartOf, all[i].PartOfIs = "T090", library.Lost
				}
			}}
			pages := pagesOf(a)
			has := func(page, text, want string) {
				t.Helper()
				if !strings.Contains(text, want) {
					t.Errorf("%s does not say %q: %s", page, want, text)
				}
			}
			panel := textOf(t, pages, routes.TapesWith(routes.TapesView{Tape: "T004"}), `id="tapes-panel-T004"`, "</section>")
			files := textOf(t, pages, routes.TapeFiles("T004"), `id="files-tape-panel-T004"`, "</section>")
			has("Tapes, the details", panel, tt.tapes)
			has("Files", files, tt.tapes)
			if tt.tapes == "" && strings.Contains(files, "Copies") {
				t.Errorf("Files says something about copies that Tapes does not: %s", files)
			}
			if tt.good < 2 && strings.Contains(files, "T104") {
				t.Errorf("Files names the tape of a copy that does not count: %s", files)
			}
			has("Tapes, the list", textOf(t, pages, routes.Tapes(), `id="tapes-list-row-T004"`, "</tr>"), tt.list)
			has("Collections", textOf(t, pages, routes.Collections(), `id="collections-list-ps4"`, "</article>"), tt.card)
			_, volume, _ := strings.Cut(textOf(t, pages, routes.Overview(), `id="overview-collections-ps4"`, "</section>"), " Vol. 2 ")
			has("Overview", volume, tt.overview)
			settings := textOf(t, pages, routes.CollectionSettings("ps4"), "<main", "</main>")
			if tt.settings != "" {
				has("the settings", settings, tt.settings)
			} else if strings.Contains(settings, "Still without") {
				t.Errorf("the settings say that a copy is missing")
			}
		})
	}
}

// T001 has to be read back in the sample data, and both pages say so with the same words.
func TestADueCheckIsOnBothPages(t *testing.T) {
	t.Parallel()
	pages := pagesOf(changedApp{App: fixture.Open(fixture.Everyday)})
	const line = "Last check Dec 9, 2025 · written and read back, 96 of 96 items OK. The next one has been due since Dec 9."
	for url, id := range map[string]string{routes.TapesWith(routes.TapesView{Tape: "T001"}): "tapes-panel-T001", routes.TapeFiles("T001"): "files-tape-panel-T001"} {
		if text := textOf(t, pages, url, `id="`+id+`"`, "</section>"); !strings.Contains(text, line) {
			t.Errorf("%s does not say %q: %s", url, line, text)
		}
	}
}

// Overview, Collections, the settings of the drives and What changed have the same words for what a
// job is doing. A step, a state or a reason to wait that is new in the job engine has no words here, and fails the test.
func TestEveryPageHasTheSameWordsForAJob(t *testing.T) {
	t.Parallel()
	source, err := os.ReadFile("../job/kind.go")
	if err != nil {
		t.Fatal(err)
	}
	named := func(pattern string) (all []string) {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(source), -1) {
			all = append(all, m[1])
		}
		if len(all) < 6 {
			t.Fatalf("%s finds only %q", pattern, all)
		}
		return all
	}
	steps := map[string]string{
		job.StepSummary: "Asking the exporter", job.StepPrepare: "Preparing", job.StepPlan: "Preparing", job.StepFormat: "Formatting", job.StepRead: "Reading",
		job.StepWrite: "Writing", job.StepVerify: "Reading back", job.StepFinalize: "Finishing", job.StepClean: "Cleaning",
	}
	reasons := map[job.Reason]string{
		job.ReasonTape: "Waiting for a tape", job.ReasonBlankTape: "Waiting for a tape", job.ReasonDrive: "Waiting for the drive",
		job.ReasonSource: "Waiting for a folder", job.ReasonCleaning: "Waiting for a cleaning", job.ReasonDecision: "Waiting for your decision",
	}
	states := map[job.State]string{job.Pausing: "Pausing", job.Paused: "Paused", job.Stopped: "Stopped with a problem"}

	type row struct {
		name, want, now string // now is what the line of a collection says
		link            string // where the line of a collection leads
		change          func(j *job.Job)
	}
	var rows []row
	add := func(name, want, link string, change func(j *job.Job)) {
		if want == "" {
			t.Errorf("there are no words for %s", name)
			return
		}
		rows = append(rows, row{name, want, want, link, change})
	}
	for _, step := range named(`(?m)^\tStep\w+\s+= "(\w+)"`) {
		add("the step "+step, steps[step], "Open job", func(j *job.Job) { j.Steps = []job.Step{{Name: step, State: job.StepRunning}} })
		rows[len(rows)-1].now += " now"
	}
	add("no step", "Running", "Open job", func(j *job.Job) { j.Steps = nil })
	rows[len(rows)-1].now += " now"
	for _, name := range named(`(?m)^\tReason\w+\s+Reason = "(\w+)"`) {
		reason := job.Reason(name)
		link := "Open job"
		if reason == job.ReasonTape || reason == job.ReasonBlankTape {
			link = "Insert the tape"
		}
		add("the reason "+name, reasons[reason], link, func(j *job.Job) { j.State, j.Wait = job.Waiting, &job.Wait{Reason: reason} })
	}
	question := func(answer string) func(j *job.Job) {
		return func(j *job.Job) {
			j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape, Answer: answer}
		}
	}
	add("a question about the tape inside", "Waiting for your decision", "Decide about this tape", question(""))
	add("an answered question", "Waiting for your decision", "Open job", question("erase"))
	for _, state := range job.States() {
		if state.Finished() || slices.Contains([]job.State{job.Scheduled, job.Queued, job.Running, job.Waiting}, state) {
			continue // it has not begun, or it is over, or it is above
		}
		add("the state "+string(state), states[state], "Open job", func(j *job.Job) { j.State = state })
	}
	add("cancelling", "Cancelling", "Open job", func(j *job.Job) { j.Cancelling = true })

	for _, tt := range rows {
		pages := pagesOf(changedApp{App: fixture.Open(fixture.Everyday), job: func(j *job.Job) {
			j.Progress = nil
			tt.change(j)
		}})
		lower := strings.ToLower(tt.now[:1]) + tt.now[1:]
		for _, page := range []struct{ url, from, until, want string }{
			{routes.Overview(), `<div class="overview-state stack stack--tight">`, `</b>`, tt.now}, // PS5 is the first row
			{routes.Collections(), `id="collections-job-ps5"`, `</div>`, tt.now},
			{routes.SettingsDrives(), `<code>HU10427XJK</code></p>`, `</span>`, tt.want},
			{routes.Changes(), `>PS5</a>`, `</a>`, lower},
		} {
			// What stands before the words is of the row, such as the numbers of the collection.
			got := strings.TrimSpace(textOf(t, pages, page.url, page.from, page.until))
			if got != page.want && !strings.HasSuffix(got, " "+page.want) {
				t.Errorf("%s: %s says %q, want %q at the end", tt.name, page.url, got, page.want)
			}
		}
		for _, page := range []struct{ url, from, until string }{
			{routes.Overview(), `id="overview-collections"`, `</section>`},
			{routes.Collections(), `id="collections-list-ps5"`, `id="collections-list-`},
		} {
			got := textOf(t, pages, page.url, page.from, page.until)
			for _, link := range []string{"Insert the tape", "Decide about this tape", "Open job"} {
				if strings.Contains(got, link) != (link == tt.link) {
					t.Errorf("%s: %s has the link %q: %t, want only %q", tt.name, page.url, link, link != tt.link, tt.link)
				}
			}
		}
	}
}

// Overview, Jobs and Settings › Drives say the same about a drive: its name, its state, the tape in
// it with the job, what needs an explanation, and whether the tape can be ejected.
func TestEveryPageSaysTheSameAboutADrive(t *testing.T) {
	t.Parallel()
	drive := func(serial string, state drives.State, change func(d *drives.Drive)) drives.Drive {
		d := fixture.Open(fixture.Everyday).Drives()[0]
		d.Serial, d.State, d.Job, d.Loaded = serial, state, 0, nil
		if change != nil {
			change(&d)
		}
		return d
	}
	seven := func(d *drives.Drive) { d.Model, d.Generation = "Ultrium 15000", 7 }
	loaded := func(id, name string) *drives.Loaded {
		return &drives.Loaded{Tape: id, Cartridge: tape.Tape{Volume: tape.VolumeInfo{Name: name}}}
	}
	type said struct{ serial, name, state, rest string }
	const ultrium = "HP Ultrium 3000 · LTO-5"
	for name, tt := range map[string]struct {
		drives []drives.Drive
		want   []said
		eject  int
	}{
		"one": {fixture.Open(fixture.Everyday).Drives(), []said{{"HU10427XJK", ultrium, "Writing", "PS5 Vol. 3 T008 · job #57"}}, 0},
		"one with a tape and no job": {[]drives.Drive{drive("HU1", drives.StateIdle, func(d *drives.Drive) { d.Loaded = loaded("T001", "PS5 Vol. 1") })},
			[]said{{"HU1", ultrium, "Idle", "PS5 Vol. 1 T001"}}, 1},
		"two of a model": {[]drives.Drive{drive("HU1", drives.StateIdle, func(d *drives.Drive) { d.Loaded = &drives.Loaded{Blank: true} }), drive("HU2", drives.StateNeedsCleaning, nil)},
			[]said{{"HU1", "HP Ultrium 3000 HU1 · LTO-5", "Idle", "Blank tape"}, {"HU2", "HP Ultrium 3000 HU2 · LTO-5", "Needs cleaning", "No tape is in the drive"}}, 1},
		"one in another computer, and one that is new": {[]drives.Drive{
			drive("HU1", drives.StateIdle, func(d *drives.Drive) { d.Computer = "workshop" }),
			drive(fixture.Open(fixture.Migration).Drives()[1].Serial, drives.StateNew, func(d *drives.Drive) { seven(d); d.Role, d.Loaded = "", loaded("T004", "PS4 Vol. 2") }),
		}, []said{{"HU1", ultrium + " in workshop", "Idle", "No tape is in the drive"}, {fixture.Open(fixture.Migration).Drives()[1].Serial, "HP Ultrium 15000 · LTO-7", "New", "PS4 Vol. 2 T004"}}, 1},
		"two that are off": {[]drives.Drive{
			drive("HU1", drives.StateGone, func(d *drives.Drive) { d.Computer, d.OffSince = "workshop", fixture.Now.Add(-time.Hour) }),
			drive("HU7", drives.StateGone, func(d *drives.Drive) { seven(d); d.Computer = "attic" }),
		}, []said{{"HU1", ultrium + " in workshop", "Switched off", "Switched off by tapeshelf at 20:24. The drive comes back when its computer is on."},
			{"HU7", "HP Ultrium 15000 · LTO-7 in attic", "Not connected", "The computer is off. Its drive comes back when it is on."}}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			hub := remote.HubState{Agents: []remote.AgentState{{Computer: remote.Computer{Name: "workshop"}}}}
			if tt.drives[0].State == drives.StateGone {
				hub.Agents = nil
			}
			pages := pagesOf(changedApp{App: fixture.Open(fixture.Migration), drives: tt.drives, hub: &hub})
			for url, id := range map[string]string{routes.Overview(): "#overview-drives", routes.Jobs(): "#jobs-drives", routes.SettingsDrives(): "main"} {
				part := pageAt(t, pages, url).first(id)
				text := part.text()
				for _, want := range tt.want {
					line := want.name + " " + want.state + " " + want.rest
					switch {
					case url == routes.SettingsDrives():
						line = want.name + " Serial " + want.serial + " " + want.state + " " + want.rest
					case url == routes.Overview() && len(tt.want) == 1: // the state is next to the title
						line = want.state + " " + want.name + " " + want.rest
					}
					if !strings.Contains(text, line) {
						t.Errorf("%s does not say %q: %s", url, line, text)
					}
				}
				eject := 0
				for _, button := range part.all("button") {
					if strings.HasPrefix(button.text(), "Eject") {
						eject++
					}
				}
				if eject != tt.eject {
					t.Errorf("%s has %d buttons that eject a tape, want %d", url, eject, tt.eject)
				}
			}
		})
	}
}

// The table of the mounts is the same during the setup and after it, on the page about the buffer.
func TestTheSameTableOfMounts(t *testing.T) {
	t.Parallel()
	pages := pagesOf(fixture.Open(fixture.Everyday))
	during, after := pageAt(t, pages, routes.SetupStorage()).first("#setup-storage-mounts"), pageAt(t, pages, routes.SettingsBuffer()).first("#settings-buffer-mounts")
	if got, want := after.text(), during.text(); got != want || !strings.Contains(got, "/storage/photos") || !strings.Contains(got, "MB/s") {
		t.Errorf("after the setup, the table says %q, want %q", got, want)
	}
	if button := after.first("button"); button.attr("hx-target") != "#settings-buffer-mounts" {
		t.Errorf("its button updates %q", button.attr("hx-target"))
	}
}

// Tapes and Jobs say the same about the blank tapes, and what is said is about the queue.
func TestTheSameNumberOfBlankTapes(t *testing.T) {
	t.Parallel()
	pages := pagesOf(fixture.Open(fixture.Everyday))
	const want = "Blank tapes you have − + Planned for T010, T011 and T106. Buy 1 more for copy 2 of PS4 Vol. 2. tapeshelf takes off each one that it writes to."
	for url, id := range map[string]string{routes.Tapes(): "#tapes-blank", routes.Jobs(): "#jobs-blank-tapes"} {
		part := pageAt(t, pages, url).first(id)
		if got := part.text(); got != want {
			t.Errorf("%s says %q, want %q", url, got, want)
		}
		if got := part.first("input").attr("value"); got != "3" {
			t.Errorf("%s has the number %q", url, got)
		}
	}
}
