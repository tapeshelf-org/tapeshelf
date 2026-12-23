package browser

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The tests in this file are about the step Your data of the setup.

const (
	foldersDialog = "#collections-chooser"
	chosenFolder  = "#collections-chooser-chosen"
	addFolder     = chosenFolder + " .chooser-foot button[hx-action]"
)

const (
	findFolder = "#collections-chooser-q"
	nameError  = "#collections-new-name-error"
)

// entry returns the selector of a folder in the dialog.
func entry(path string) string {
	return `[role="treeitem"][data-value="` + path + `"]`
}

func ready(label string) string {
	return shows(addFolder, label) + ` && !document.querySelector("` + addFolder + `").ariaDisabled`
}

// TestFoldersOfTheNAS expands a folder in the dialog, which loads its children and nothing
// else, and only once.
func TestFoldersOfTheNAS(t *testing.T) {
	t.Parallel()
	site := record(behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	page := demo.URL(fixture.FreshInstall, routes.SetupData())
	p := open(t, serve(t, site)+page)
	asked := func(folder string) int {
		n := 0
		for _, r := range site.all("GET " + demo.URL(fixture.FreshInstall, routes.ChooserTree())) {
			if r.URL.Query().Get("in") == folder {
				n++
			}
		}
		return n
	}

	opener := `[id="dialog:` + routes.ChooseFolders(routes.SetupData(), "family-archive") + `"]`
	p.click(opener)
	p.waitUntil("the dialog is open", focused(entry("/storage/cloud")))
	p.press("h")
	p.waitUntil("the focus is on home", focused(entry("/storage/home")))
	p.press(kb.ArrowRight)
	p.waitUntil("home is open", `document.querySelectorAll('`+entry("/storage/home")+` > ul > li[data-value]').length === 3`)
	if asked("/storage/home") != 1 || asked("/storage/games") != 0 {
		t.Errorf("home was asked for %d times and games %d times", asked("/storage/home"), asked("/storage/games"))
	}
	p.press("m") // the first line ticks all of them
	p.waitUntil("the focus is on the first one", focused(entry("/storage/home/mikolaj")))
	p.press(kb.ArrowRight)
	p.waitUntil("it is open", `document.querySelectorAll('`+entry("/storage/home/mikolaj")+` > ul > li[data-value]').length === 2`)
	p.click(entry("/storage/home/mikolaj/recordings") + " .tree-label")
	p.waitUntil("the button is for it", ready("Add 1 folder to Family archive"))

	// A refusal stays in the dialog, with everything that was chosen.
	p.expect("/folders/batch: status 409")
	p.click(addFolder)
	p.waitUntil("the refusal is next to the button", `document.querySelector("#collections-chooser-chosen-error").textContent !== ""`)
	p.press(kb.Escape)
	p.waitUntil("the focus is back", `!document.querySelector("`+foldersDialog+`") && `+focused(opener))
	loaded := slices.DeleteFunc(site.all("GET "+page), func(r *http.Request) bool { return r.URL.Query().Has("choose") })
	if len(loaded) != 1 {
		t.Errorf("the page was loaded %d times", len(loaded))
	}
}

// TestYourData goes from an empty application to two collections while scans come and go.
func TestYourData(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	for _, f := range []string{"music/old", "music/new"} {
		if err := os.MkdirAll(filepath.Join(n.root, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	music, work := filepath.Join(n.root, "music"), filepath.Join(n.root, "work")
	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))

	// The address of the dialog opens it over the page. A path can be typed.
	p := open(t, url+routes.ChooseFolders(routes.SetupData(), routes.FoldersToNew))
	p.waitUntil("the dialog is open", `document.querySelector("`+foldersDialog+`")?.open === true && `+focused(entry(music)))
	p.click(findFolder)
	p.run(`document.execCommand("insertText", false, ` + strconv.Quote(work) + `)`)
	p.press(kb.Enter)
	p.waitUntil("the focus is on the typed folder", focused(entry(work)))
	p.press(" ")
	p.waitUntil("it is chosen", ready("Create collection")+" && "+shows(chosenFolder, work))

	// The name of another collection is refused next to the field, and stays there.
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Taken"), Kind: new(collection.Archive)}, nil); err != nil {
		t.Fatal(err)
	}
	p.expect("/collections: status 400")
	p.run(`document.querySelector("` + chosenFolder + ` [name=name]").select()`)
	p.press("taken")
	p.resize(390) // where the field is out of sight when somebody presses the button
	p.run(`document.querySelector("` + foldersDialog + `").scrollTop = 0`)
	p.click(addFolder)
	p.waitUntil("the message is at the name", shows(nameError, "already taken by the collection Taken")+` && document.querySelector("`+chosenFolder+` [name=name]").value === "taken"`)
	p.waitUntil("the message is in sight", `(() => {
		const at = document.querySelector("`+nameError+`").getBoundingClientRect();
		return document.elementFromPoint(at.left + 5, at.top + at.height / 2)?.matches("`+nameError+`");
	})()`)
	p.resize(1440)

	// The name is typed, and the button pressed directly after it.
	p.run(`document.querySelector("` + chosenFolder + ` [name=name]").select()`)
	p.press("Docs")
	p.click(addFolder)
	p.waitUntil("the dialog is gone, and its address too", `!document.querySelector("`+foldersDialog+`") && location.pathname === "`+routes.SetupData()+`"`)
	p.waitUntil("the focus is on the button that opens the same dialog", focused(`[id="dialog:`+routes.ChooseFolders(routes.SetupData(), routes.FoldersToNew)+`"]`))
	card := "#setup-data-collections-docs"
	p.waitUntil("the collection is there", `document.querySelector("`+card+` [name=name]")?.value === "Docs"`)

	// What somebody chooses in the dialog stays while a scan changes the page below.
	p.click(card + ` a[aria-haspopup="dialog"]`)
	p.waitUntil("the dialog is open", focused(entry(music)))
	p.press(" ")
	p.waitUntil("music is chosen", ready("Add 1 folder to Docs"))
	p.run(`document.querySelector("` + foldersDialog + `").dataset.mine = "yes"`)
	n.write("work/a.txt", "work/b.txt", "music/old/c.txt")
	p.waitUntil("the scan has ended", shows("#setup-data-scan", "3 files"))
	if !value[bool](p, `document.querySelector("`+foldersDialog+`").dataset.mine === "yes" && document.querySelector("`+foldersDialog+` [name=folder]").value === "`+music+`"`) {
		t.Error("the scan has changed the dialog")
	}
	p.click(addFolder)
	p.waitUntil("the collection has both folders", `document.querySelectorAll("`+card+` .chip").length === 2 && !document.querySelector("`+foldersDialog+`")`)

	// The numbers of the items come by themselves, and what is being typed stays.
	p.waitUntil("the items are counted", shows(card+" .collection-counts", "items"))
	p.run(`document.querySelector("` + card + ` [name=name]").select()`)
	p.press("Papers")
	n.write("work/d.txt")
	p.waitUntil("the next scan has ended", shows("#setup-data-scan", "4 files"))
	if got := value[string](p, `document.activeElement.value`); got != "Papers" {
		t.Errorf("the name is %q after an update", got)
	}
	p.press(kb.Tab)
	p.waitUntil("the name is saved", `document.querySelector("`+card+`").ariaLabel === "Papers"`)
	p.run(`{
		const copies = document.querySelector("` + card + ` [name=copies]");
		copies.value = "2";
		copies.dispatchEvent(new Event("change", {bubbles: true}));
	}`)
	p.waitUntil("there are two copies", `document.querySelector("`+card+` [name='was.copies']").value === "2"`)
	c, err := n.app.Collection(t.Context(), "docs")
	if err != nil || c.Name != "Papers" || c.Copies != 2 || len(c.Folders) != 2 {
		t.Errorf("the collection is %+v, error %v", c, err)
	}

	// Somebody else takes away the collection that is chosen in the dialog.
	p.click(card + ` a[aria-haspopup="dialog"]`)
	p.waitUntil("the dialog is open again", focused(entry(music)))
	if err := n.app.DeleteCollection(t.Context(), "docs"); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the page knows", `!document.querySelector("`+card+`")`)
	p.press(kb.Escape)
	p.waitUntil("the dialog is closed", `!document.querySelector("`+foldersDialog+`")`)
	p.waitUntil("both folders have no collection", `document.querySelectorAll("#setup-data-undecided .rows > li").length >= 2`)
	p.waitUntil("the page says so next to the button", shows("#setup-data-left", "2 folders"))

	// The dialog has the folder of the button, and the focus goes back there.
	opener := `[id="dialog:` + routes.ChooseFolders(routes.SetupData(), "", music) + `"]`
	p.click(opener)
	p.waitUntil("the dialog has chosen music", focused(entry(music)))
	if got := value[string](p, `document.querySelector("`+foldersDialog+` [name=folder]").value + document.activeElement.ariaChecked`); got != music+"true" {
		t.Errorf("chosen is %q", got)
	}
	p.press(kb.Escape)
	p.waitUntil("the focus is back", focused(opener))

	// What is left out is off the list, and can come back.
	p.click(`#setup-data-undecided button[aria-label="Leave out, ` + music + `"]`)
	p.waitUntil("one is left", shows("#setup-data-left", "1 folder"))
	if out, err := n.app.Exclusions(t.Context()); err != nil || len(out.Paths) != 1 || out.Paths[0] != music {
		t.Errorf("left out are %v, %v", out, err)
	}
}

// TestCardInTwoTabs changes a collection in two tabs whose cards save every change at once.
func TestCardInTwoTabs(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	name := "Work"
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: new(collection.Archive)}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Taken"), Kind: new(collection.Archive)}, nil); err != nil {
		t.Fatal(err)
	}
	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil))) + routes.SetupData()
	first, second := open(t, url), open(t, url)
	const card = "#setup-data-collections-work"
	field := func(name string) string { return `document.querySelector('` + card + ` [name="` + name + `"]')` }
	choose := func(p *page, name, value string) {
		t.Helper()
		p.run(`{ const e = ` + field(name) + `; e.value = "` + value + `"; e.dispatchEvent(new Event("change", {bubbles: true})); }`)
	}

	// The note about a collection without numbers is in the box about the scan, and its
	// button is the way to get them. Somebody has used the field in the first tab before.
	first.waitUntil("the numbers are missing", shows("#setup-data-scan", "Scan now"))
	first.run(field("name") + `.select()`)
	first.press("Films" + kb.Tab)
	second.waitUntil("the second tab has the new name", field("name")+`.value === "Films"`)
	second.run(field("name") + `.select()`)
	second.press("Movies" + kb.Tab)
	first.waitUntil("the first tab follows, though somebody has typed there", field("name")+`.value === "Movies"`)

	// A name that somebody is typing stays, and nobody undoes the change of the other.
	first.run(field("name") + `.select()`)
	first.press("Cinema")
	choose(second, "archive.item_depth", "2")
	first.waitUntil("the first tab has the new depth", field("archive.item_depth")+`.value === "2"`)
	if got := value[string](first, field("name")+`.value`); got != "Cinema" {
		t.Errorf("what somebody is typing has become %q", got)
	}
	first.press(kb.Tab)
	second.waitUntil("the second tab has the name of the first", field("name")+`.value === "Cinema"`)
	c, err := n.app.Collection(t.Context(), "work")
	if err != nil || c.Name != "Cinema" || c.Settings.Archive.ItemDepth != 2 {
		t.Errorf("stored %+v, %v", c, err)
	}

	// The name of another collection is refused next to the field. It stays there to be
	// corrected, also when the card changes, and the other tab has what is stored.
	const refused = card + " .field-error"
	first.expect("/collections/work: status 400")
	first.run(field("name") + `.select()`)
	first.press("TAKEN" + kb.Tab)
	first.waitUntil("the message is at the name", shows(refused, "already taken by the collection Taken"))
	choose(second, "archive.item_depth", "3")
	first.waitUntil("the first tab has the new depth", field("archive.item_depth")+`.value === "3"`)
	if got := value[string](first, field("name")+`.value + document.querySelector("`+refused+`").textContent`); !strings.HasPrefix(got, "TAKENName is already taken") {
		t.Errorf("the name and its message have become %q", got)
	}
	first.run(field("name") + `.select()`)
	first.press("Cinema 2" + kb.Tab)
	first.waitUntil("the message is gone", `document.querySelector("`+refused+`").textContent === ""`)
	second.waitUntil("the second tab has the corrected name", field("name")+`.value === "Cinema 2"`)

	// Both change the same before the first tab hears of it.
	first.expect("/collections/work: status 409")
	first.run(field("version") + `.value = "1"; ` + field("was.name") + `.value = "Work"`)
	choose(first, "name", "Mine")
	first.waitUntil("the first tab has what is stored, and the message has what was typed", shows("#setup-data-collections-error", "You had typed “Mine”.")+" && "+field("name")+`.value === "Cinema 2"`)
}
