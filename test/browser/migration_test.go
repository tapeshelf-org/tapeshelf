package browser

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestMigrationFollowsTheChoices goes from the new drive to the new tapes. Every choice
// changes the page and its address, but loads nothing again and keeps the focus. What was
// chosen on the first page is still there on the second one.
func TestMigrationFollowsTheChoices(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := open(t, server+demo.URL(fixture.Migration, routes.Migration()))
	p.run(`window.same = true`)

	p.run(`document.querySelector("#migration-choice-ps5").focus()`)
	p.do("choose with the keyboard", chromedp.KeyEvent("C")) // "Close Vol. 3 now, …"
	p.waitUntil("the address has the choice of PS5", `new URLSearchParams(location.search).get("choice-ps5") === "close_open"`)
	p.waitUntil("the field still has it", `document.querySelector("#migration-choice-ps5").value === "close_open"`)
	if !value[bool](p, `window.same === true && document.activeElement.id === "migration-choice-ps5"`) {
		t.Error("the page was loaded again, or the focus is lost")
	}

	p.click(`input[name="drives"][value="replace"]`)
	p.waitUntil("PS5 has no choice any more", `!document.querySelector("#migration-choice-ps5")`)
	p.waitUntil("the address has the drives", `new URLSearchParams(location.search).get("drives") === "replace"`)
	p.click(`input[name="old"][value="merge"]`)
	p.waitUntil("the footer says what is needed", shows("#migration-footer", "Needs 6 blank LTO-7 tapes by the next snapshot"))
	p.waitUntil("the address has the old tapes", `new URLSearchParams(location.search).get("old") === "merge"`)
	if !value[bool](p, `document.activeElement.value === "merge"`) {
		t.Error("the focus is lost")
	}

	p.expect("/demo/migration/migration/apply: status 409")
	p.click("#migration-footer .btn--primary")
	p.waitUntil("the error is next to the button", shows("#migration-changed-error", "This is demo data, so nothing happens."))

	p.do("go to the new tapes", chromedp.Click(chromedp.CSS(`#migration-drive a[href*="/migration/collections?"]`)))
	p.do("wait for the page", chromedp.WaitVisible(chromedp.CSS("#migration-tapes")))
	p.waitUntil("one tape after the other, because the old drive goes", `document.querySelector("#migration-from").value === "staging"`)

	p.click(`input[value="retro-games"]`)
	p.waitUntil("the design has one tape less", shows("#migration-tapes", "7 LTO-5 tapes → 3 LTO-7"))
	p.waitUntil("so has the footer", shows("#migration-footer", "Needs 3 blank LTO-7 tapes"))
	p.run(`document.querySelector('input[value="photos"]').focus()`)
	p.do("take Photos out with the keyboard", chromedp.KeyEvent(" "))
	p.waitUntil("two tapes are left", shows("#migration-footer", "Needs 2 blank LTO-7 tapes"))
	p.waitUntil("the address has the rest", `new URLSearchParams(location.search).getAll("move").join() === "ps5,ps4"`)
	if got := value[string](p, `location.search`); !value[bool](p, `new URLSearchParams(location.search).get("old") === "merge"`) {
		t.Errorf("the choices of the first page are gone: %s", got)
	}
	// The stream only says that something has changed, and the form asks for the rest. The
	// choices are in its request.
	const asked = `performance.getEntriesByType("resource").filter(e => e.name.includes("/migration/collections?")).length`
	p.run(`window.before = ` + asked + `; document.querySelector("#migration-tapes h3").textContent = "old"`)
	p.swap(`<hx-partial hx-target="#migration-changed" hx-swap="outerMorph"><div id="migration-changed" hidden></div></hx-partial>`)
	p.waitUntil("the page asks again", asked+` === window.before + 1`)
	p.waitUntil("the tapes are current", shows("#migration-tapes h3", "PS5 Vol. 1–3"))
	p.waitUntil("the choice stays", shows("#migration-footer", "Needs 2 blank LTO-7 tapes"))
}

// TestThePlanOnAPhone has every choice in sight, without moving anything to the side.
func TestThePlanOnAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, server+demo.URL(fixture.Migration, routes.Migration()), 390, 844)
	if cut := value[int](p, `[...document.querySelectorAll("#migration-drive select, #migration-drive input[type=radio], #migration-footer .btn")].filter(one => {
		const at = one.getBoundingClientRect();
		return at.width < (one.matches("select") && one.id.startsWith("migration-choice") ? 250 : 1) || at.left < 0 || at.right > innerWidth;
	}).length`); cut > 0 {
		t.Errorf("%d choices are not in sight", cut)
	}
}

// noteHeld is a drive that writes the note into the chip of an old tape only when the test allows it.
type noteHeld struct {
	*fake.Drive
	release chan struct{}
}

func (d noteHeld) WriteChip(ctx context.Context, cartridge, text string) error {
	if strings.Contains(text, "replaced by") {
		select {
		case <-d.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return d.Drive.WriteChip(ctx, cartridge, text)
}

// TestMoveAndReplace moves a small collection from an LTO-5 tape to an LTO-7 one, with a drive for
// each, from the plan to the replacement. The old tape gets its note by itself when it is in a drive
// that writes to it again, and Print labels has a sticker for it.
func TestMoveAndReplace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"One", "Two", "Three"} {
		path := filepath.Join(root, "games", name, "disc.iso")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("the content of "+name), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20_000_000})
	if err := errors.Join(err, old.Insert(blank)); err != nil {
		t.Fatal(err)
	}
	var plugged sync.Mutex
	release := make(chan struct{})
	connected := []tape.Drive{noteHeld{old, release}}
	source := func(context.Context) ([]tape.Drive, error) {
		plugged.Lock()
		defer plugged.Unlock()
		return slices.Clone(connected), nil
	}
	p := open(t, program(t, root, source, nil)+routes.Setup())
	p.waitUntil("the tape is in the drive", shows("#setup-drive-checks", "HU1"))
	p.writeFirstTape(object{"name": "Games", "kind": "archive", "folders": []object{{"path": filepath.Join(root, "games")}}})

	// The new drive comes with a blank tape, and gets jobs.
	next, err := shelf.AddDrive(fake.DriveOptions{Serial: "NEW", Generation: 7, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	lto7, err := shelf.AddTape(fake.TapeOptions{Generation: 7, Capacity: 60_000_000})
	if err := errors.Join(err, next.Insert(lto7)); err != nil {
		t.Fatal(err)
	}
	plugged.Lock()
	connected = append(connected, next)
	plugged.Unlock()
	p.run(`(async () => {
		while (!(await (await fetch("/api/v1/drives")).text()).includes('"NEW"')) await new Promise((done) => setTimeout(done, 100));
		const answer = await fetch("/api/v1/drives/NEW/adopt", {method: "POST", headers: {"Content-Type": "application/json"}, body: '{"mode": "add"}'});
		if (!answer.ok) throw new Error(await answer.text());
	})()`)

	// The plan has the collection, and starts it.
	p.run(`location.href = "` + routes.MigrationPlan() + `"`)
	const start = "#migration-footer .btn--primary"
	p.waitUntil("the plan has Games", at(routes.MigrationPlan(), start)+` && `+shows(start, "Start with Games"))
	p.click(start)
	p.waitUntil("the plan follows the job", shows("#migration-tapes", "Games"))
	p.run(`location.href = "` + routes.MigrationVerify("games") + `"`)
	const replace = `button[hx-action$="/replace"]`
	p.waitUntil("the move is checked", shows("main", "Games → LTO-7: checked, ready to replace")+` && document.querySelector('`+replace+`')`)
	for _, want := range []string{"Copied", "from 1 tape", "T001 read in order", "T001 Games Vol. 1 · LTO-5", "→ T002"} {
		if !value[bool](p, shows("main", want)) {
			t.Errorf("the page does not say %q:\n%s", want, value[string](p, `document.querySelector("main").innerText`))
		}
	}
	if got := value[string](p, `fetch("/api/v1/tapes/T001").then(r => r.json()).then(t => t.state)`); got == "replaced" {
		t.Error("the old tape is replaced before anybody has pressed Replace")
	}

	// Replace. The old tape is in a drive that writes to it, and gets its note by itself.
	p.click(replace)
	p.waitUntil("the new tape counts", shows("main", "Games → LTO-7: moved")+` && `+shows("main", "Replaced in the library"))
	// The row of the old tape: its number, what is to be done with it, and its state on the right.
	row := func(test string) string {
		return `[...document.querySelectorAll(".migration-rows li")].some(row => row.querySelector("code").textContent === "T001" && ` + test + `)`
	}
	p.waitUntil("the page asks for the old tape", row(`row.querySelector(".grow").textContent.includes("insert it in the LTO-5 drive")`))
	if err := errors.Join(old.PullOut(), old.Insert(blank)); err != nil {
		t.Fatal(err)
	}
	// The marker has begun and is held, and the row says so. Then the state alone tells that it is done.
	p.waitUntil("the note is being written", row(`row.querySelector(".grow").textContent.includes("in the LTO-5 drive, its note is being written now") && row.querySelector(".grow + .small")?.textContent === "marking"`))
	close(release)
	p.waitUntil("the old tape is marked", row(`row.querySelector(".grow + .small")?.textContent === "marked"`))
	if got := value[string](p, `fetch("/api/v1/tapes/T001").then(r => r.json()).then(t => t.state + " " + t.mark.state)`); got != "replaced done" {
		t.Errorf("the old tape is %q", got)
	}
	if !value[bool](p, `fetch("`+routes.TapesWith(routes.TapesView{Tape: "T001"})+`").then(r => r.text()).then(page => page.includes("Note on the tape: Games Vol. 1 · replaced by T002"))`) {
		t.Error("the panel of the old tape does not show its note")
	}

	// Its sticker.
	p.click(`.migration-buttons a[href="` + routes.TapeStickers("T001") + `"]`)
	p.waitUntil("Print labels has the sticker", shows("main", "Stickers for old tapes")+` && `+shows("main", "PDF for 1 old tape sticker"))
}
