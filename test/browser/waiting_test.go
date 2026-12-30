package browser

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/cleaning"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ejecting"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

const problems = "#jobs-problems"

// waitingSite is tapeshelf with one drive, jobs that wait for what the test says, and the
// storage folder root with the empty folder "movies".
type waitingSite struct {
	hub         *remote.Hub // of the computers with a drive agent
	t           *testing.T
	url, movies string
	app         *app.App
	jobs        *job.Engine
	library     *library.Library
	shelf       *fake.Shelf
	drive       *fake.Drive
	other       atomic.Pointer[fake.Drive] // a second one, if it is connected
	elsewhere   atomic.Pointer[elsewhere]  // one in another computer, if that is on
	// flows has what jobs have counted, and staging is the folder for the buffer, which is missing.
	flows   *buffer.Records
	staging string
	// hangs keeps the staging folder from answering while it holds an open channel.
	hangs atomic.Pointer[chan struct{}]
}

func openWaitingSite(t *testing.T) *waitingSite {
	t.Helper()
	s := &waitingSite{t: t}
	root, err := filepath.EvalSymlinks(t.TempDir())
	s.must(err)
	s.movies = filepath.Join(root, "movies")
	s.must(os.Mkdir(s.movies, 0o755))
	s.staging = filepath.Join(t.TempDir(), "staging")
	s.shelf, err = fake.Open(t.TempDir())
	s.must(err)
	s.drive, err = s.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	s.must(err)

	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, func(context.Context) ([]tape.Drive, error) {
		found := []tape.Drive{s.drive}
		if other := s.other.Load(); other != nil {
			found = append(found, other)
		}
		if d := s.elsewhere.Load(); d != nil {
			found = append(found, *d)
		}
		return found, nil
	})
	s.must(err)
	s.jobs = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	s.jobs.Register("wait", &jobtest.Kind{
		OnDescribe: func(params json.RawMessage) (job.Description, error) {
			var w struct {
				Title  string
				Access job.Access
			}
			err := json.Unmarshal(params, &w)
			return job.Description{Title: w.Title, Access: cmp.Or(w.Access, job.ReadTape), Steps: []string{job.StepWrite}}, err
		},
		OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			var w struct {
				Wait     job.Wait
				PowerCut bool
			}
			if err := run.Params(&w); err != nil {
				return job.Outcome{}, err
			}
			if w.PowerCut {
				if run.Wait != nil && run.Wait.Answer == problem.Continue {
					return job.End(), nil
				}
				facts := problem.PowerCutFacts{StoppedAt: time.Now(), SafeUntil: time.Now()}
				return job.Stop("The power was gone.", 0).Opening(problem.New{Kind: problem.PowerCut, Tape: "T008", Facts: facts}), nil
			}
			return job.WaitFor(w.Wait), nil
		},
	})
	s.app = app.New(log, st, registry, s.jobs, app.Versions{})
	s.app.UseSetup(setuptest.Done(t, st, bus))
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	s.must(err)
	current, err := settings.Open(t.Context(), cfg, st)
	s.must(err)
	s.app.UseSettings(current)
	s.app.UseEvents(bus)
	s.app.UseDriveAgents(s.agents(bus))
	ejector := ejecting.New(ejecting.Config{Log: log, Store: st, Bus: bus, Drives: registry, Settings: current.Get, Ready: func(context.Context) (bool, error) { return true, nil }})
	registry.AnnounceEjects(ejector.Leaving)
	s.app.UseEjector(ejector)
	tapes := library.New(st, bus, current)
	s.app.UseLibrary(tapes)
	s.library = tapes
	blank := blanktape.New(st, tapes, registry)
	s.app.UseBlankTapes(blank)
	s.jobs.Register(selftest.Name, selftest.New(registry, blank))
	s.jobs.Register(cleaning.Name, cleaning.New(registry))
	files := storage.New(storage.Config{Root: root, Staging: s.staging, Log: log, Bus: bus, Trial: 2 << 20, Free: s.free})
	s.app.UseCatalog(catalog.New(st), nil)
	s.app.UseStorage(files, current.Get)
	s.flows = buffer.New(log, st, bus, func(context.Context) string { return "" })
	s.app.UseFlows(s.flows)
	collections := collection.New(st, bus, files)
	s.app.UseCollections(collections)
	scanner := scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: catalog.New(st), Layout: collections.Layout, Arrange: collections.Arrange, Files: files, Root: root,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
	})
	s.app.UseScanner(scanner)

	changes := bus.Subscribe()
	defer changes.Close()
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{}, 5)
	dirty := cleaning.Watcher{Log: log, Store: st, Bus: bus, Drives: registry}
	for _, run := range []func(context.Context){registry.Run, scanner.Run, dirty.Run, ejector.Run, files.Run} {
		go func() { run(ctx); ended <- struct{}{} }()
	}
	t.Cleanup(func() {
		stop()
		for range cap(ended) {
			receive(t, "the end of everything that runs", ended)
		}
	})
	s.must(s.jobs.Start(t.Context()))
	t.Cleanup(s.jobs.Stop)
	// A test of the drive needs it.
	receiveUntil(t, "the news about the drive", changes.C, func(m events.Message) bool { return m.Event == events.DriveUpdated{Drive: "HU1"} })
	s.url = serve(t, behindGate(t, web.Routes(log, s.app, bus, nil)))
	return s
}

// free is storage.FreeSpace on a disk with much room, because what a page says about a buffer must not depend
// on the computer of the test. The staging folder answers only when hangStaging lets it.
func (s *waitingSite) free(path string) (int64, error) {
	if c := s.hangs.Load(); c != nil && filepath.Base(path) == filepath.Base(s.staging) {
		<-*c
	}
	_, err := storage.FreeSpace(path) // a folder that is missing has none
	return 900e9, err
}

// hangStaging keeps the staging folder from answering until the returned function is called.
func (s *waitingSite) hangStaging() (answer func()) {
	c := make(chan struct{})
	s.hangs.Store(&c)
	var once sync.Once
	answer = func() {
		once.Do(func() {
			s.hangs.Store(nil)
			close(c)
		})
	}
	s.t.Cleanup(answer)
	return answer
}

func (s *waitingSite) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *waitingSite) queue(title string, wait job.Wait) int64 {
	s.t.Helper()
	return s.add(map[string]any{"Title": title, "Wait": wait})
}

func (s *waitingSite) add(values map[string]any) int64 {
	s.t.Helper()
	params, err := json.Marshal(values)
	s.must(err)
	j, err := s.jobs.Queue(s.t.Context(), job.Spec{Kind: "wait", Params: params, Automatic: true})
	s.must(err)
	return j.ID
}

// insert puts a tape with the volume of another program into the drive.
func (s *waitingSite) insert() *fake.Tape {
	s.t.Helper()
	foreign, err := s.shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentVolume})
	s.must(err)
	s.must(s.drive.Insert(foreign))
	return foreign
}

func (s *waitingSite) open(path string, width, height int) *page {
	s.t.Helper()
	p := openSized(s.t, s.url+path, width, height)
	p.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	return p
}

// TestInsertTapeByPhone is somebody at the drive with a tape of another program. The page
// follows what happens without being loaded again.
func TestInsertTapeByPhone(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	first := s.queue("Photos Vol. 2", job.Wait{Reason: job.ReasonBlankTape, Generation: 5})
	second := s.queue("Movies Vol. 1", job.Wait{Reason: job.ReasonTape, Tape: "T007"})
	p := s.open(routes.JobInsertTape(first), 375, 667)
	p.run(`window.same = true`)
	p.waitUntil("the page asks for a tape", shows(".insert-title", "Insert a blank LTO-5 tape")+" && "+shows(".insert-tape", "Skip, run the next job"))
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 375 {
		t.Errorf("the page is %d px wide", wide)
	}
	if y := value[float64](p, `document.querySelector(".insert-title").getBoundingClientRect().bottom`); y > 667 {
		t.Errorf("the title ends at %.0f px, below the screen", y)
	}

	// A wrong tape.
	s.insert()
	p.waitUntil("the page says what is wrong", shows(".insert-wrong", "not in your catalog")+" && "+shows(".insert-tape [role=status]", "not in your catalog"))
	if small := value[string](p, `[...document.querySelectorAll(".insert-tape button")].map(b => b.getBoundingClientRect())
		.filter(r => r.height < 44 || r.width < 250).map(r => r.width + "x" + r.height).join()`); small != "" {
		t.Errorf("there are buttons that a thumb misses: %s", small)
	}
	if got := value[string](p, `[...document.querySelectorAll(".insert-tape button, .insert-tape input")].map(b => b.textContent.trim()).join()`); got != "Eject now,Skip, run the next job,Remind me in 1 h" {
		t.Errorf("without a question of the job, the page offers %q", got)
	}
	p.click(".insert-tape " + button(routes.DriveEject("HU1")))
	p.waitUntil("the tape is out", `!document.querySelector(".insert-wrong") && !document.querySelector(".insert-tape .htmx-request")`)

	// Not now.
	p.click(button(routes.JobSnoozeFor(first, time.Hour)))
	p.waitUntil("the reminder is set", shows(".insert-tape", "You will be reminded on"))
	j, err := s.jobs.Get(t.Context(), first)
	s.must(err)
	if j.Wait == nil || j.Wait.SnoozedUntil == nil || time.Until(*j.Wait.SnoozedUntil) < 55*time.Minute {
		t.Errorf("after the snooze, the job waits for %+v", j.Wait)
	}
	p.click(button(routes.JobSkip(first)))
	p.waitUntil("the button is gone", `!document.querySelector('`+button(routes.JobSkip(first))+`')`)
	other := s.open(routes.JobInsertTape(second), 375, 667)
	other.waitUntil("the next job asks for its tape", shows(".insert-title", "Insert T007")+" && "+shows(".insert-tape", "Skip, run the next job"))

	// The job ends in another tab.
	_, err = s.jobs.Cancel(t.Context(), first)
	s.must(err)
	p.waitUntil("no tape is needed", shows(".insert-title", "There is nothing to insert now")+` && !document.querySelector(".insert-tape button")`)
	if !value[bool](p, `window.same === true`) {
		t.Error("the page was loaded again")
	}
}

// TestEraseIsTyped has a job that asks about the tape in the drive. No click alone can
// erase it, and what somebody types survives an update.
func TestEraseIsTyped(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	j, err := s.jobs.Queue(t.Context(), selftest.Spec("HU1"))
	s.must(err)
	id := j.ID
	foreign := s.insert()
	p := s.open(routes.JobInsertTape(id), 1440, 900)
	const word, send = `.insert-erase [name="confirm"]`, `.insert-erase [type="submit"]`
	p.waitUntil("the page asks", `document.querySelector('`+word+`')`)
	sent := `performance.getEntriesByType("resource").filter(e => e.name.includes("/problems/")).length`

	p.click(send)
	p.click(word)
	p.press("erase" + kb.Enter) // small letters are not enough
	if n := value[int](p, sent); n != 0 || !value[bool](p, `document.querySelector('`+word+`').matches(":invalid")`) {
		t.Fatalf("without the word, the form was sent %d times", n)
	}
	p.run(`document.querySelector('` + word + `').value = ""`)
	p.press("ERA")
	p.click(button(routes.JobSnoozeFor(id, time.Hour))) // its answer replaces everything around the form
	p.waitUntil("the update is there", shows(".insert-tape", "You will be reminded on"))
	if got := value[string](p, `document.querySelector('`+word+`').value`); got != "ERA" {
		t.Errorf("after the update, the field has %q", got)
	}

	if state := foreign.State(); state.Content != tape.ContentVolume || state.Volume.Name != "BACKUP" {
		t.Fatalf("without the word, the tape is %+v", state)
	}

	p.do("go back to the field", chromedp.Focus(chromedp.CSS(word)))
	p.press(kb.End + "SE" + kb.Enter)
	p.waitUntil("the question is gone", `!document.querySelector(".insert-erase")`)
	p.waitUntil("the job is over", shows(".insert-tape", "The job is over."))
	if n := value[int](p, sent); n != 1 {
		t.Errorf("with the word, the form was sent %d times", n)
	}
	if state := foreign.State(); state.Content != tape.ContentBlank {
		t.Errorf("after the test, the tape is %+v", state)
	}
}

// TestErasingAfterAnExchange has somebody who exchanges the tape while the word is in the
// field. What was typed about the first tape is gone with it.
func TestErasingAfterAnExchange(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	j, err := s.jobs.Queue(t.Context(), selftest.Spec("HU1"))
	s.must(err)
	first := s.insert()
	p := s.open(routes.JobInsertTape(j.ID), 390, 844)
	const word = `.insert-erase [name="confirm"]`
	p.waitUntil("the page asks", `document.querySelector('`+word+`')`)
	p.click(word)
	p.press("ERASE")
	form := value[string](p, `document.querySelector(".insert-erase form").id`)
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}
	s.must(s.drive.PullOut())
	second := s.insert()
	p.waitUntil("the page asks about the second tape", `document.querySelector(".insert-erase form") && document.querySelector(".insert-erase form").id !== "`+form+`"`)
	if got := value[string](p, `document.querySelector('`+word+`').value`); got != "" {
		t.Errorf("the field for the second tape has %q", got)
	}
	for _, tp := range []*fake.Tape{first, second} {
		if tp.State().Content != tape.ContentVolume {
			t.Errorf("the tape %s is %+v", tp.ID(), tp.State())
		}
	}
}

// follow clicks on the link or the button with these words, as somebody does who does not know the
// address of a page.
func (p *page) follow(words string) {
	p.t.Helper()
	p.waitUntil("there is "+words, `[...document.querySelectorAll("a, button")].some(e => e.checkVisibility() && e.textContent.trim() === "`+words+`")`)
	p.run(`[...document.querySelectorAll("a, button")].find(e => e.checkVisibility() && e.textContent.trim() === "` + words + `").click()`)
}

// TestTheQuestionIsFoundFromOverview has somebody who opens tapeshelf while a job asks about the tape
// in the drive. The box is on the first page, its one button leads to the field, and the same field is
// on the page Jobs. Nothing on the way asks for a tape or looks like writing.
func TestTheQuestionIsFoundFromOverview(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	_, err := s.jobs.Queue(t.Context(), selftest.Spec("HU1"))
	s.must(err)
	p := s.open(routes.Overview(), 1440, 900)
	const box = "#overview-decision"
	if value[bool](p, `document.querySelector("`+box+`").checkVisibility()`) {
		t.Error("before there is a tape, the box is there")
	}
	foreign := s.insert()
	p.waitUntil("the box is there", `document.querySelector("`+box+`").checkVisibility() && `+shows(box, "Waiting for your decision")+" && "+shows(box, "BACKUP"))
	if n := value[int](p, `document.querySelectorAll("`+box+` a, `+box+` button").length`); n != 1 {
		t.Errorf("the box has %d buttons, want one", n)
	}
	p.follow("Decide about this tape")
	const field = `document.querySelector("[name=confirm]")`
	p.waitUntil("the field is there", shows("h1", "Decide about this tape")+` && `+field+`?.checkVisibility()`)
	if y := value[float64](p, field+`.getBoundingClientRect().bottom`); y > 900 {
		t.Errorf("the field ends at %.0f px, below the window", y)
	}
	if text := value[string](p, `document.querySelector("main").innerText`); strings.Contains(text, "Insert a tape") || strings.Contains(text, "Writing") {
		t.Errorf("the page says something else:\n%s", text)
	}

	jobs := s.open(routes.Jobs(), 1440, 900)
	const card = "#jobs-running-card"
	jobs.waitUntil("the job asks on its card", shows(card, "The tape in the drive has data on it")+` && `+field+`?.checkVisibility()`)
	if value[bool](jobs, `!!document.querySelector("`+card+` [role=progressbar]")`) {
		t.Error("a job that waits for an answer has a bar")
	}

	// Somebody takes the tape out: both pages ask for a blank one then.
	s.must(s.drive.PullOut())
	p.waitUntil("the title follows", shows("h1", "Insert a tape")+` && !`+field)
	jobs.waitUntil("the card follows", shows(card, "Insert the tape")+` && !`+field)
	s.must(s.drive.Insert(foreign))
	p.waitUntil("the page asks again", shows("h1", "Decide about this tape")+` && `+field+`?.checkVisibility()`)
	jobs.waitUntil("the card asks again", field+`?.checkVisibility()`)

	jobs.click("[name=confirm]")
	jobs.press("ERASE" + kb.Enter)
	jobs.waitUntil("the job is over", shows("#jobs-done", "verified")+` || `+shows("#jobs-done", "done"))
	p.waitUntil("the page says so too", shows("h1", "The tape of this job")+" && "+shows(".insert-tape", "The job is over."))
	if state := foreign.State(); state.Content != tape.ContentBlank {
		t.Errorf("after the test, the tape is %+v", state)
	}
}

// TestCleanTheDriveFirst has the button on the card of a drive that asks for cleaning.
func TestCleanTheDriveFirst(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	s.drive.RaiseAlert(tape.AlertCleanNow)
	p := s.open(routes.Problems(), 390, 844)
	p.waitUntil("the drive asks", shows(problems, "The drive asks for cleaning"))
	p.click(button(routes.DriveClean("HU1")))
	p.waitUntil("the job asks for the cartridge", shows(problems, "Waiting for a cleaning")+" && "+shows(problems, "Insert a cleaning cartridge."))
	cleaner, err := s.shelf.AddTape(fake.TapeOptions{Cleaning: true})
	s.must(err)
	s.must(s.drive.Insert(cleaner))
	p.waitUntil("nothing is open", shows(problems, "No problem is open"))
}

// TestUseThisDriveInstead connects a newer drive, presses the button and has the job on that one.
// A list in another tab, and the two pages about the old tape, say that it cannot be checked any
// more.
func TestUseThisDriveInstead(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	_, err := s.app.CreateCollection(t.Context(), collection.Changes{Name: new("Movies"), Kind: new(collection.Kind("archive"))}, nil)
	s.must(err)
	s.must(s.library.Change(t.Context(), func(tx *library.Tx) error {
		_, reserved := tx.Reserve(900, library.Target{Collection: "movies", Copy: 1})
		begun, err := tx.Begin(900, tape.Tape{Generation: 5})
		room := tape.Usage{Capacity: 1000, Free: 100}
		_, formatted := tx.Formatted(900, tape.VolumeInfo{UUID: "u1", Barcode: begun.Barcode}, room)
		return errors.Join(reserved, err, formatted, tx.Written("T001", room), tx.Suspect("T001"))
	}))
	id := s.queue("Movies Vol. 2", job.Wait{Reason: job.ReasonBlankTape, Generation: 5})
	jobs, p := s.open(routes.Jobs(), 1440, 900), s.open(routes.SettingsDrives(), 1440, 900)
	const list = "#jobs-not-queued"
	jobs.waitUntil("the check has a button", shows(list, "Check Movies Vol. 1")+` && document.querySelector('`+list+" "+button(routes.TapeCheck("T001"))+`')`)

	about := []*page{s.open(routes.TapesWith(routes.TapesView{Tape: "T001"}), 1440, 900), s.open(routes.TapeFiles("T001"), 1440, 900)}
	for _, one := range about {
		one.waitUntil("the page of the tape has the button", `document.querySelector('`+button(routes.TapeCheck("T001"))+`')`)
	}

	other, err := s.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 8, Speed: fake.Instant})
	s.must(err)
	s.other.Store(other)
	const drivesOf = "#settings-drives-list"
	adopt := button(routes.DriveAdopt("HU2")) + `[hx-vals*="replace"]`
	p.waitUntil("the new drive is there, with what it cannot do", shows(drivesOf, "Use this drive instead")+" && "+shows(drivesOf, "It cannot read T001."))
	p.click(adopt)
	p.waitUntil("the button is at the old drive", `!document.querySelector('`+adopt+`') && document.querySelector('`+button(routes.DriveAdopt("HU1"))+`')`)
	jobs.waitUntil("the check has a reason in place of the button", shows(list, "no drive here can read T001")+` && !document.querySelector('`+list+" button')")
	for _, one := range about {
		one.waitUntil("the page of the tape has the reason", shows("main", "No drive here can read T001, so it cannot be checked.")+` && !document.querySelector('`+button(routes.TapeCheck("T001"))+`')`)
	}

	for _, d := range s.app.Drives() {
		if d.Chosen() != (d.Serial == "HU2") {
			t.Errorf("after the click, the drive %s has the role %q", d.Serial, d.Role)
		}
	}
	if j, err := s.jobs.Get(t.Context(), id); err != nil || j.Drive == "HU1" {
		t.Errorf("after the click, the job is on the old drive: %+v, %v", j, err)
	}
}

// TestProblemIsSolvedInAnotherTab empties a folder for real, and says so.
func TestProblemIsSolvedInAnotherTab(t *testing.T) {
	t.Parallel()
	s := openWaitingSite(t)
	film := filepath.Join(s.movies, "film.mkv")
	s.must(os.WriteFile(film, []byte("film"), 0o644))
	_, err := s.app.CreateCollection(t.Context(), collection.Changes{Name: new("Movies"), Kind: new(collection.Kind("archive"))},
		[]collection.NewFolder{{Path: s.movies, IncludeSubfolders: true}})
	s.must(err)
	_, err = s.app.StartScan(t.Context(), scan.Options{})
	s.must(err)
	p, other, jobs := s.open(routes.Problems(), 390, 844), s.open(routes.Problems(), 1440, 900), s.open(routes.Jobs(), 1440, 900)
	p.waitUntil("nothing is wrong", shows(problems, "No problem is open")+` && !document.querySelector(".box--info")`)

	s.must(os.Remove(film))
	_, err = s.app.StartScan(t.Context(), scan.Options{})
	s.must(err)
	const article = problems + " article"
	p.waitUntil("the question is there", shows(article, "1 file, 4 B"))
	other.waitUntil("the question is there", shows(article, "1 file, 4 B"))
	jobs.waitUntil("the page Jobs has the number", shows("#jobs-problem-note", "1 problem is waiting for you."))
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}

	// The first answer is no.
	answer := false
	p.tab.OnDialog(func(string) bool { return answer })
	p.click(button(routes.ScanConfirmDeleted()))
	if !value[bool](p, shows(article, "1 file, 4 B")) {
		t.Error("the question is gone without an answer")
	}
	answer = true
	p.do("focus the button", chromedp.Focus(chromedp.CSS(button(routes.ScanConfirmDeleted()))))
	p.press(kb.Enter)
	for _, tab := range []*page{p, other} {
		tab.waitUntil("the question is gone", shows(problems, "No problem is open"))
	}
	jobs.waitUntil("the number is gone", `document.querySelector("#jobs-problem-note").textContent.trim() === ""`)

	// A job that waits for more than a tape is there too, until it is cancelled.
	id := s.queue("Photos Vol. 2", job.Wait{Reason: job.ReasonSource})
	p.waitUntil("the job is there", shows(article, "Waiting for a folder"))
	other.waitUntil("the job is there", shows(article, "Waiting for a folder"))
	p.click(button(routes.JobCancel(id)))
	for _, tab := range []*page{p, other} {
		tab.waitUntil("the job is gone", `!document.querySelector("`+article+`")`)
	}

	// After a power cut, the job goes on when somebody says so.
	id = s.add(map[string]any{"Title": "Movies Vol. 1", "PowerCut": true})
	for _, tab := range []*page{p, other} {
		tab.waitUntil("the question is there", shows(article, "Stopped by a power cut")+" && "+shows(article, "T008"))
	}
	found, err := s.app.Problems(t.Context())
	s.must(err)
	p.do("focus the button", chromedp.Focus(chromedp.CSS(button(routes.ProblemResolve(found.All[0].ID)))))
	p.press(kb.Enter)
	for _, tab := range []*page{p, other} {
		tab.waitUntil("the question is gone", shows(problems, "No problem is open"))
	}
	jobs.waitUntil("the job is done", `document.querySelector('#jobs-done a[href="`+routes.JobLog(id)+`"]') && `+shows("#jobs-done", "finished late")+" && "+shows("#jobs-done", "the power was gone"))
}
