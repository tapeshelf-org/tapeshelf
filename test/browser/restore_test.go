package browser

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

const restoreButton = `#restore-form [hx-action="/jobs"]`

// planSays waits for the part of the page that asks the drives and the disks.
func (p *page) planSays(text string) {
	p.t.Helper()
	p.waitUntil("the plan says "+text, shows(".restore-plan > section:not(.lazy)", text))
}

// newerDrive is connected in newArchived, but gets no jobs. It could not read the tapes.
const newerDrive = "HU2"

// archived is a NAS whose files are on two tapes, the second of which is in the drive.
type archived struct {
	*nas
	drive *fake.Drive
	tapes [2]*fake.Tape
	files map[string][]byte // by their path below the storage folder
}

func newArchived(t *testing.T) *archived {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	shelf, err := fake.Open(t.TempDir())
	must(err)
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	must(err)
	newer, err := shelf.AddDrive(fake.DriveOptions{Serial: newerDrive, Generation: 8, Speed: fake.Instant})
	must(err)
	a := &archived{drive: drive, files: map[string][]byte{}}
	for i := range a.tapes {
		a.tapes[i], err = shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentBlank, Capacity: 8_000_000})
		must(err)
	}
	must(drive.Insert(a.tapes[0]))

	a.nas = newNASWith(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive, newer}, nil })
	owner := access.With(t.Context(), accesstest.Owner)
	a.waitFor("the old drive gets the jobs", func() bool { // of two, somebody has to choose one
		_, err := a.app.AdoptDrive(owner, "HU1", app.AdoptReplace)
		return err == nil
	})
	folders := []collection.NewFolder{{Path: a.root + "/work", IncludeSubfolders: true}}
	_, err = a.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive)}, folders)
	must(err)
	// The small files go into a pack.
	content := rand.NewChaCha8([32]byte{1})
	for name, size := range map[string]int{
		"work/First/film.mkv": 3_000_000, "work/First/damaged.mkv": 1_500_000, "work/First/notes.txt": 900, "work/First/a \"b\" <i>&amp;\nż.srt": 1200,
		"work/Second/film.mkv": 4_500_000, "work/Second/notes.txt": 700,
	} {
		a.files[name] = make([]byte, size)
		content.Read(a.files[name])
		a.put(name)
		must(os.WriteFile(filepath.Join(a.root, name), a.files[name], 0o600))
	}
	a.write()
	a.waitFor("the files are in the catalog", func() bool {
		found, err := a.app.Search(t.Context(), collection.Search{Text: "work"}, paging.Request{Limit: 10})
		return err == nil && len(found.Items) == len(a.files)
	})
	a.work()
	written, err := a.app.ArchiveCollection(owner, "films", true)
	must(err)
	a.waitFor("the job asks for a second tape", func() bool { return a.state(written.ID) == job.Waiting })
	a.change(a.tapes[1])
	a.waitFor("the files are on tape", func() bool { return a.state(written.ID) == job.Done })
	return a
}

func (a *archived) state(id int64) job.State {
	a.t.Helper()
	j, err := a.app.Job(a.t.Context(), id)
	if err != nil {
		a.t.Fatal(err)
	}
	if j.State == job.Failed || j.State == job.Stopped {
		a.t.Fatalf("the job has stopped: %+v", j.Steps)
	}
	return j.State
}

func (a *archived) waitFor(what string, ready func() bool) {
	a.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ready(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			a.t.Fatalf("waited in vain until %s", what)
		}
	}
}

// change puts another tape into the drive.
func (a *archived) change(next *fake.Tape) {
	a.t.Helper()
	if err := a.drive.TakeOut(); err != nil {
		a.t.Fatal(err)
	}
	if err := a.drive.Insert(next); err != nil {
		a.t.Fatal(err)
	}
}

// TestRestoreWhatWasDeleted goes the whole way: find a file that is gone, select it together
// with a folder from another search, read why a folder is refused, choose another one, add the
// job, bring the tapes, and find out which file could not be read.
func TestRestoreWhatWasDeleted(t *testing.T) {
	t.Parallel()
	a := newArchived(t)
	var damaged error
	for _, tp := range a.tapes {
		files, err := tp.Files()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f.Path, "damaged.mkv") {
				damaged = errors.Join(damaged, tp.MakeUnreadable(f.Path, 0))
			}
		}
	}
	if err := errors.Join(damaged, os.RemoveAll(filepath.Join(a.root, "work", "First")), os.Remove(filepath.Join(a.root, "work", "Second", "film.mkv")), os.Mkdir(filepath.Join(a.root, "back"), 0o755)); err != nil {
		t.Fatal(err)
	}

	server := record(behindGate(t, web.Routes(a.log, a.app, a.bus, nil)))
	p := open(t, serve(t, server)+routes.Overview())
	p.expect("/jobs: status 400")
	p.run(`document.querySelector("main [type=search]").focus()`)
	p.press("second film" + kb.Enter)
	p.waitUntil("the search has the file", `location.pathname === "/restore" && document.querySelectorAll('.restore-pick input[name="file"]').length === 1`)
	p.click(`.restore-pick input[name="file"]`)
	p.planSays("T002 · Films Vol. 2 · in the drive")

	// Somebody types while the plan is there. It stays, and is not asked for again.
	p.run(`window.finished = 0; document.addEventListener("htmx:finally:request", () => window.finished++)`)
	asked := len(server.all("GET /restore/plan"))
	p.click("#restore-q")
	p.press(strings.Repeat(kb.Backspace, len("second film")) + "first")
	p.waitUntil("the other search has its folder", `document.querySelectorAll('.restore-pick input[name="file"]').length === 4 && window.finished > 0`)
	p.planSays("in the drive")
	if again := len(server.all("GET /restore/plan")); again != asked {
		t.Errorf("typing has asked for the plan %d more times", again-asked)
	}
	p.click(`.restore-pick input[name="item"]`)
	p.waitUntil("everything is selected", panelSays("Restore 5 files"))
	p.planSays("to insert T001;")

	// A folder of the collection is refused, next to the field and with what was typed.
	p.click(`[name="to"][value="other"]`)
	p.waitUntil("the field for the folder is there", `document.querySelector("#restore-other").checkVisibility() && !document.querySelector("#restore-form.htmx-request")`)
	p.run(`window.finished = 0`)
	p.click(restoreButton)
	p.waitUntil("the folder is missing", shows("#restore-to-error", copy.RestoreOtherMissing)+" && window.finished === 1")
	p.click("#restore-other")
	p.press(a.root + "/work/x")
	p.press("\t")
	p.planSays("/work/x is in " + a.root + "/work, which is a folder of a collection")
	p.run(`window.finished = 0`)
	p.click(restoreButton)
	p.waitUntil("the refusal stands next to the folder", shows("#restore-to-error", "/work/x is in ")+` && window.finished === 1 && !document.querySelector(".restore-refused").checkVisibility()`)
	if got := value[string](p, `document.querySelector("#restore-other").value`); got != a.root+"/work/x" {
		t.Errorf("after the refusal, the folder is %q", got)
	}

	p.run(`document.querySelector("#restore-other").select()`)
	p.press(a.root + "/back")
	p.press("\t")
	p.planSays("free at " + a.root + "/back")
	again := open(t, value[string](p, "location.href")) // what a reload shows
	again.planSays("free at " + a.root + "/back")
	again.waitUntil("the selection is in the address", panelSays("Restore 5 files"))

	p.click(restoreButton)
	p.waitUntil("the job is on Jobs", `location.pathname === "/jobs" && `+shows("#jobs-running-card", "Restore "))
	p.waitUntil("the job asks for the other tape", shows("#jobs-running-card", "T001"))
	list, err := a.app.Jobs(t.Context(), []job.State{job.Running, job.Waiting}, paging.Request{Limit: 10})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("the jobs are %+v, %v", list.Items, err)
	}
	id := list.Items[0].ID
	a.waitFor("the job needs the first tape", func() bool { return a.state(id) == job.Waiting })
	a.change(a.tapes[0])
	p.waitUntil("the job has ended", shows("#jobs-done", "4 files were restored to "+a.root+"/back. 1 could not be read."))
	p.click(`#jobs-done a[href="` + routes.JobLog(id) + `"]`)
	p.waitUntil("the log names the file", shows(".job-log", "First/damaged.mkv"))

	for name, want := range a.files {
		got, err := os.ReadFile(filepath.Join(a.root, "back", name))
		switch {
		case name == "work/Second/notes.txt", strings.Contains(name, "damaged"):
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%q is there: %v", name, err)
			}
		case err != nil || !bytes.Equal(got, want):
			t.Errorf("%q has %d bytes, %v, want the %d that were written", name, len(got), err, len(want))
		}
	}
}

// TestRestoreFromADamagedTape: on a phone and with the keyboard, the question comes before anything is read from the
// tape, and No adds no job.
func TestRestoreFromADamagedTape(t *testing.T) {
	t.Parallel()
	a := newArchived(t)
	first, err := a.app.Tape(t.Context(), "T001")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(a.root, "work", "First")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.app.MarkTape(access.With(t.Context(), accesstest.Owner), "T001", library.Damaged, first.Version); err != nil {
		t.Fatal(err)
	}
	server := record(behindGate(t, web.Routes(a.log, a.app, a.bus, nil)))
	p := openSized(t, serve(t, server)+routes.RestorePath("work/First"), 390, 844)
	p.planSays("which is marked as damaged")
	const ask = `.restore-plan [hx-confirm]`
	for _, width := range []int{390, 320} {
		p.resize(width)
		if !value[bool](p, `(() => {
			const b = document.querySelector('`+ask+`'), r = b.getBoundingClientRect(), box = b.closest(".box").getBoundingClientRect();
			return document.documentElement.scrollWidth <= innerWidth && r.height >= 44 && r.left >= box.left && r.right <= box.right && b.scrollWidth <= b.clientWidth;
		})()`) {
			t.Errorf("at %d px the button does not fit", width)
		}
	}
	p.resize(390)
	if value[bool](p, `[...document.querySelectorAll('`+restoreButton+`')].some(b => !b.hasAttribute("hx-confirm") && b.checkVisibility())`) {
		t.Error("there is a button that does not ask")
	}

	// The keyboard gets there from the choice of the folder.
	p.run(`document.querySelector('#restore-form [name="to"]:checked').focus()`)
	for range 10 {
		if value[bool](p, focused(ask)) {
			break
		}
		p.press("\t")
	}
	if !value[bool](p, focused(ask)) {
		t.Fatal("the keyboard does not reach the button")
	}
	asked, yes := make(chan string, 1), false
	p.tab.OnDialog(func(question string) bool { asked <- question; return yes })
	for _, yes = range []bool{false, true} {
		p.press(kb.Enter)
		if got := receive(t, "the question", asked); got != copy.RestoreDamagedAsk("T001", true) {
			t.Errorf("the question is %q", got)
		}
		if n := len(server.all("POST " + routes.QueueJob())); !yes && n != 0 {
			t.Errorf("No has added %d jobs", n)
		}
	}
	p.waitUntil("the job is on Jobs", `location.pathname === "/jobs"`)
	if n := len(server.all("POST " + routes.QueueJob())); n != 1 { // test/e2e has what the job does
		t.Errorf("Yes has sent %d requests, want 1", n)
	}
	a.waitFor("the job asks for the damaged tape", func() bool {
		list, err := a.app.Jobs(t.Context(), []job.State{job.Waiting}, paging.Request{Limit: 10})
		return err == nil && len(list.Items) == 1 && list.Items[0].Kind == restoring.Name
	})
}

// TestRestoreWithoutTheDrive: the button goes if no drive here can read what is selected, and
// comes back with a plan that can be done.
func TestRestoreWithoutTheDrive(t *testing.T) {
	t.Parallel()
	a := newArchived(t)
	owner := access.With(t.Context(), accesstest.Owner)
	choose := func(serial string) {
		t.Helper()
		if _, err := a.app.AdoptDrive(owner, serial, app.AdoptReplace); err != nil {
			t.Fatal(err)
		}
	}
	p := open(t, serve(t, behindGate(t, web.Routes(a.log, a.app, a.bus, nil)))+routes.RestorePath("work"))
	button := `document.querySelector('` + restoreButton + `').checkVisibility()`
	p.planSays("It goes into the queue")
	if !value[bool](p, button) {
		t.Error("there is no button")
	}

	choose(newerDrive)
	p.click(`[name="to"][value="` + a.root + `"]`)
	p.planSays("no drive here can read it")
	p.waitUntil("the plan says why", shows(".restore-never", "and only these tapes have what is selected.")+" && !"+button)

	choose("HU1")
	p.click(`[name="to"][value=""]`)
	p.planSays("It goes into the queue")
	if !value[bool](p, button) {
		t.Error("the button does not come back with the next plan")
	}
}

// TestRestoreByPath: another page can lead to a file or a folder by its path. A name can have
// everything in it, and comes back exactly from the checkbox.
func TestRestoreByPath(t *testing.T) {
	t.Parallel()
	a := newArchived(t)
	server := record(behindGate(t, web.Routes(a.log, a.app, a.bus, nil)))
	url := serve(t, server)
	names := slices.Sorted(func(yield func(string) bool) {
		for name := range a.files {
			if !yield(name) {
				return
			}
		}
	})
	odd := names[slices.IndexFunc(names, func(name string) bool { return strings.Contains(name, "\n") })]

	p := open(t, url+routes.RestorePath(odd))
	p.waitUntil("the file is selected", panelSays("Restore 1 file")+` && document.querySelectorAll(".restore-pick input:checked").length === 1`)
	if got, want := value[string](p, `document.querySelector("tr:has(.restore-pick input:checked) code").textContent`), "a \"b\" <i>&amp;␊ż.srt"; got != want {
		t.Errorf("the page shows %q, want %q", got, want)
	}
	p.planSays("T00")
	p.click(`.restore-pick input:not(:checked)`)
	p.waitUntil("the next change has the selection in the address", panelSays("Restore 2 files")+` && location.search.split("file=").length === 3 && !location.search.includes("select=")`)

	p = open(t, url+routes.RestorePath("work/Second"))
	p.waitUntil("the folder is selected", panelSays("Restore 2 files")+` && document.querySelectorAll('.restore-also input[name="folder"]:checked').length === 1`)

	p = open(t, url+routes.RestorePath(a.root+"/elsewhere/film.mkv"))
	p.waitUntil("the page says that it is not there, and looks for the name", shows("#restore-form", copy.RestorePathUnknown(a.root+"/elsewhere/film.mkv"))+
		` && document.querySelector("#restore-q").value === "film.mkv" && `+panelSays(copy.RestoreNone))
	p.results("4 results")
}
