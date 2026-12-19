package browser

import (
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// The tests in this file are about the step Your data of the setup.

const (
	foldersDialog = "#setup-folders-dialog"
	chosenFolder  = "#setup-folders-chosen"
	addFolder     = chosenFolder + " button[hx-action]"
)

// entry returns the selector of a folder in the dialog.
func entry(path string) string {
	return `[role="treeitem"]:has(> .tree-row > [value="` + path + `"])`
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
		for _, r := range site.all("GET " + demo.URL(fixture.FreshInstall, routes.SetupFolders()+"/tree")) {
			if r.URL.Query().Get("in") == folder {
				n++
			}
		}
		return n
	}

	opener := `[id="dialog:` + routes.SetupFoldersWith(routes.FoldersView{Collection: "family-archive"}) + `"]`
	p.click(opener)
	p.waitUntil("the dialog is open", focused(entry("/storage/cloud")))
	p.press("h")
	p.waitUntil("the focus is on home", focused(entry("/storage/home")))
	p.press(kb.ArrowRight)
	p.waitUntil("home is open", `document.querySelectorAll('`+entry("/storage/home")+` > ul > li').length === 3`)
	if asked("/storage/home") != 1 || asked("/storage/games") != 0 {
		t.Errorf("home was asked for %d times and games %d times", asked("/storage/home"), asked("/storage/games"))
	}
	p.press(kb.ArrowRight)
	p.waitUntil("the focus is on the first one", focused(entry("/storage/home/mikolaj")))
	p.press(kb.ArrowRight)
	p.waitUntil("it is open", `document.querySelectorAll('`+entry("/storage/home/mikolaj")+` > ul > li').length === 2`)
	p.click(entry("/storage/home/mikolaj/recordings") + " .tree-label")
	p.waitUntil("the button is for it", ready("Add to Family archive"))

	// A refusal stays in the dialog, with everything that was chosen.
	p.expect("/folders: status 409")
	p.click(addFolder)
	p.waitUntil("the refusal is next to the button", `document.querySelector("#setup-folders-chosen-error").textContent !== ""`)
	p.press(kb.Escape)
	p.waitUntil("the focus is back", `!document.querySelector("`+foldersDialog+`") && `+focused(opener))
	if n := len(site.all("GET " + page)); n != 1 {
		t.Errorf("the page was loaded %d times", n)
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
	p := open(t, url+routes.SetupFoldersWith(routes.FoldersView{Collection: routes.FoldersToNew}))
	p.waitUntil("the dialog is open", `document.querySelector("`+foldersDialog+`")?.open === true && `+focused(entry(music)))
	p.click("#setup-folders-typed")
	p.run(`document.execCommand("insertText", false, ` + strconv.Quote(work) + `)`)
	p.press(kb.Enter)
	p.waitUntil("the typed folder is chosen", ready("Create the collection")+" && "+focused(entry(work)))

	// The name is typed, and the button pressed directly after it.
	p.run(`document.querySelector("` + chosenFolder + ` [name=name]").select()`)
	p.press("Docs")
	p.click(addFolder)
	p.waitUntil("the dialog is gone, and its address too", `!document.querySelector("`+foldersDialog+`") && location.pathname === "`+routes.SetupData()+`"`)
	p.waitUntil("the focus is on the button that opens the same dialog", focused(`[id="dialog:`+routes.SetupFoldersWith(routes.FoldersView{Collection: routes.FoldersToNew})+`"]`))
	card := "#setup-data-collections-docs"
	p.waitUntil("the collection is there", `document.querySelector("`+card+` [name=name]")?.value === "Docs"`)

	// What somebody chooses in the dialog stays while a scan changes the page below.
	p.click(card + ` a[aria-haspopup="dialog"]`)
	p.waitUntil("the dialog is open", focused(entry(music)))
	p.press(" ")
	p.waitUntil("music is chosen", ready("Add to Docs"))
	p.run(`document.querySelector("` + foldersDialog + `").dataset.mine = "yes"`)
	n.write("work/a.txt", "work/b.txt", "music/old/c.txt")
	p.waitUntil("the scan has ended", shows("#setup-data-scan", "3 files"))
	if !value[bool](p, `document.querySelector("`+foldersDialog+`").dataset.mine === "yes" && document.querySelector("`+foldersDialog+` [name=folder]:checked").value === "`+music+`"`) {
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

	// A typed path brings another dialog, which still knows its button.
	opener := `[id="dialog:` + routes.SetupFoldersWith(routes.FoldersView{Folder: music}) + `"]`
	p.click(opener)
	p.waitUntil("the dialog has chosen music", focused(entry(music)))
	p.run(`document.querySelector("#setup-folders-typed").select()`)
	p.run(`document.execCommand("insertText", false, ` + strconv.Quote(work) + `)`)
	p.press(kb.Enter)
	p.waitUntil("it has chosen work", focused(entry(work)))
	p.press(kb.Escape)
	p.waitUntil("the focus is back", focused(opener))

	// What is left out is off the list, and can come back.
	p.click(`#setup-data-undecided button[aria-label="Leave out, ` + music + `"]`)
	p.waitUntil("one is left", shows("#setup-data-left", "1 folder"))
	if out, err := n.app.Exclusions(t.Context()); err != nil || len(out) != 1 || out[0] != music {
		t.Errorf("left out are %v, %v", out, err)
	}
}
