package browser

import (
	"context"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestTheFirstTapeIsAUsedOne has somebody in the setup who has only used tapes. The step First tape
// leads to the question and shows it, and the word that was typed about one tape erases no other one.
func TestTheFirstTapeIsAUsedOne(t *testing.T) {
	t.Parallel()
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
	insert := func() *fake.Tape {
		t.Helper()
		used, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentVolume})
		must(err)
		must(drive.Insert(used))
		return used
	}
	n := openNAS(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil },
		func(_ testing.TB, st *store.Store, bus *events.Bus) *setup.Setup { return setup.New(st, bus) })
	_, err = n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive)},
		[]collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}})
	must(err)
	n.write("work/film.mkv")
	n.work()
	first := insert()

	p := openSized(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.SetupFirstTape(), 1440, 900)
	const field = `document.querySelector("[name=confirm]")`
	p.waitUntil("the page says what is in the drive, and leads on",
		shows("h1", "Decide about this tape")+" && "+shows("#setup-first-tape", "It has the LTFS volume “BACKUP”.")+" && "+shows("#setup-first-start", "Decide about the tape in the drive"))
	if state, err := n.app.SetupState(t.Context()); err != nil || state.Done {
		t.Errorf("before the click, the setup is %+v, %v", state, err)
	}
	if value[bool](p, `!!`+field) {
		t.Error("before a job has looked at the tape, there is a field to erase it")
	}
	p.run(`window.same = true`)
	p.follow("Decide about this tape")
	p.waitUntil("the job asks on this page", field+`?.checkVisibility() && `+shows("#setup-first-tape", "The tape in the drive has data on it")+" && "+shows("#setup-first-tape", "Waiting for your decision"))
	if done, err := n.app.SetupState(t.Context()); err != nil || !done.Done {
		t.Errorf("with the job, the setup is %+v, %v", done, err)
	}

	// Somebody exchanges the tape while the word is in the field.
	p.click("[name=confirm]")
	p.press("ERASE")
	form := value[string](p, field+`.form.id`)
	must(drive.PullOut())
	p.waitUntil("the question is gone with the tape", `!`+field)
	second := insert()
	p.waitUntil("the page asks about the second tape", field+` && `+field+`.form.id !== "`+form+`"`)
	if got := value[string](p, field+`.value`); got != "" {
		t.Errorf("the field for the second tape has %q", got)
	}
	for _, tp := range []*fake.Tape{first, second} {
		if state := tp.State(); state.Content != tape.ContentVolume || state.Volume.Name != "BACKUP" {
			t.Errorf("before the word was sent, the tape %s is %+v", tp.ID(), state)
		}
	}

	p.click("[name=confirm]")
	p.press("ERASE" + kb.Enter)
	p.waitUntil("tape 1 is written", shows("#setup-first-tape", "You have your first tape"))
	if state := first.State(); state.Volume.Name != "BACKUP" {
		t.Errorf("the first tape was changed: %+v", state)
	}
	if state := second.State(); state.Volume.Name != "Films Vol. 1" {
		t.Errorf("the second tape is %+v", state)
	}
	if !value[bool](p, `window.same === true`) {
		t.Error("the page was loaded again")
	}
}
