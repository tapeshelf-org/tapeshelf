package browser

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The tests in this file are about the dialog that chooses folders for a collection.

// state returns what the box of a folder shows: "true", "false" or "mixed".
func (p *page) state(path string) string {
	return value[string](p, `document.querySelector('`+entry(path)+`').ariaChecked`)
}

// foldersOf are the folders of a collection below the storage folder.
func (n *nas) foldersOf(id string) (all []string) {
	n.t.Helper()
	c, err := n.app.Collection(n.t.Context(), id)
	if err != nil {
		n.t.Fatal(err)
	}
	for _, f := range c.Folders {
		all = append(all, strings.TrimPrefix(f.Path, n.root+"/"))
	}
	slices.Sort(all)
	return all
}

// TestChooseFourOfMany makes one collection of four folders out of twenty that lie next to
// each other, with the mouse and with the keyboard, while a scan changes the page below.
func TestChooseFourOfMany(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	for i := range 16 {
		n.put("games/other " + strconv.Itoa(i) + "/a")
	}
	for _, f := range []string{"bios", "cps1", "cps2", "exodos"} {
		n.put("games/" + f + "/roms/a")
	}
	n.put("work/a")
	games := filepath.Join(n.root, "games")
	app := record(behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	url := serve(t, app)
	p := open(t, url+routes.SetupData())
	p.click("#setup-data-collections " + `[id="dialog:` + routes.ChooseFolders(routes.SetupData(), routes.FoldersToNew) + `"]`)
	p.waitUntil("the dialog is open", focused(entry(games)))
	p.press(kb.ArrowRight)
	p.waitUntil("games is open", `document.querySelectorAll('`+entry(games)+` li[data-value]').length === 20`)

	// Two with the mouse, and the others with the keyboard.
	p.click(entry(games+"/bios") + " .tree-label")
	p.click(entry(games+"/cps1") + " input")
	p.press(kb.ArrowDown)
	p.press(" ")
	p.press("e")
	p.press(" ")
	p.waitUntil("four are chosen", ready("Create collection")+" && "+shows(chosenFolder, "4 folders"))
	if got := p.state(games) + " " + p.state(games+"/cps2") + " " + p.state(games+"/other 1"); got != "mixed true false" {
		t.Errorf("the boxes of games, cps2 and another one show %s", got)
	}

	// It stays clear what is chosen when the folder around them is closed or the field hides
	// them, and when a scan changes the page.
	p.press(kb.ArrowLeft)
	p.press(kb.ArrowLeft)
	p.waitUntil("games is closed", `!document.querySelector('`+entry(games+"/bios")+`').checkVisibility()`)
	n.write("work/b")
	p.waitUntil("the scan has ended", shows("#setup-data-scan", "22 files"))
	p.click(findFolder)
	p.press("work")
	p.waitUntil("only one is left", `!document.querySelector('`+entry(games)+`')`)
	if got := value[string](p, `[...document.querySelectorAll("`+chosenFolder+` .chooser-folders code")].map((path) => path.textContent.split("/").pop()).join(" ")`); got != "bios cps1 cps2 exodos" {
		t.Errorf("the dialog says that %q are chosen", got)
	}
	if got := value[string](p, `document.querySelector("#collections-new-name").value`); got != "Games" {
		t.Errorf("the name is %q, want that of the folder around them", got)
	}

	// The list takes one out, and a click brings it back.
	out := chosenFolder + ` [data-drop="` + games + `/cps1"]`
	p.click(out)
	p.waitUntil("three are chosen", shows(chosenFolder, "3 folders")+` && `+focused(`[data-drop="`+games+`/cps2"]`))
	p.run(`document.querySelector("` + findFolder + `").select()`)
	p.press(games + "/cps1" + kb.Enter)
	p.waitUntil("the focus is on the typed path", focused(entry(games+"/cps1")))
	p.press(" ")
	p.waitUntil("four are chosen again", ready("Create collection")+" && "+shows(chosenFolder, "4 folders"))

	p.run(`document.querySelector("#collections-new-name").select()`)
	p.press("Retro games")
	p.click(addFolder)
	p.waitUntil("the collection is there", `!document.querySelector("`+foldersDialog+`") && document.querySelector("#setup-data-collections-retro-games")`)
	if got := n.foldersOf("retro-games"); !slices.Equal(got, []string{"games/bios", "games/cps1", "games/cps2", "games/exodos"}) {
		t.Errorf("the collection has %q", got)
	}
	if posts := len(app.all("POST " + routes.Collections())); posts != 1 {
		t.Errorf("it took %d requests, want one", posts)
	}
}

// TestAddFoldersToACollection adds what a filter finds to a collection that exists. Another
// collection has got one of them meanwhile, so none is added, and the dialog names it.
func TestAddFoldersToACollection(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	for _, f := range []string{"bios", "cps1", "cps2", "cps3"} {
		n.put("games/" + f + "/roms/a")
	}
	create := func(name string, folders ...collection.NewFolder) {
		t.Helper()
		if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: new(collection.Archive)}, folders); err != nil {
			t.Fatal(err)
		}
	}
	games := filepath.Join(n.root, "games")
	create("Retro", collection.NewFolder{Path: games + "/bios", IncludeSubfolders: true})
	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	p := open(t, url+routes.ChooseFolders(routes.CollectionSettings("retro"), "retro"))
	p.resize(390)
	p.waitUntil("the dialog is over the page", focused(entry(games)))
	p.click(entry(games) + " .tree-toggle")
	p.waitUntil("games is open", `document.querySelector('`+entry(games+"/bios")+`')`)
	p.click(entry(games+"/bios") + " .tree-label")
	p.waitUntil("the tree says why it cannot be chosen", shows(foldersDialog+" .tree-said", "This folder is in Retro already."))
	p.click(findFolder)
	p.press("cps")
	p.waitUntil("the others are gone", `!document.querySelector('`+entry(games+"/bios")+`') && document.querySelector('`+entry(games+"/cps1")+`')`)
	p.click(foldersDialog + " [data-all] .tree-text")
	p.waitUntil("all three are chosen", ready("Add 3 folders to Retro"))
	if value[bool](p, `document.querySelector("`+foldersDialog+`").scrollWidth > document.querySelector("`+foldersDialog+`").clientWidth`) {
		t.Error("the dialog is wider than a phone")
	}

	create("Fighters", collection.NewFolder{Path: games + "/cps2", IncludeSubfolders: true})
	p.expect("/folders/batch: status 409")
	p.click(addFolder)
	p.waitUntil("the dialog names the folder", shows(chosenFolder+" .chooser-foot", games+"/cps2 belongs to Fighters."))
	if got := n.foldersOf("retro"); !slices.Equal(got, []string{"games/bios"}) {
		t.Errorf("after the refusal, the collection has %q", got)
	}
	p.run(`document.querySelector('` + chosenFolder + ` [data-drop="` + games + `/cps2"]').focus()`)
	p.press(kb.Enter)
	p.waitUntil("two are left", ready("Add 2 folders to Retro"))
	p.click(addFolder)
	p.waitUntil("the page has them", `!document.querySelector("`+foldersDialog+`") && location.search === "" && document.querySelectorAll("#collections-folders-retro .chip").length === 3`)
	if got := n.foldersOf("retro"); !slices.Equal(got, []string{"games/bios", "games/cps1", "games/cps3"}) {
		t.Errorf("the collection has %q", got)
	}
}

// TestScanFromTheDialog reads in the dialog when a folder could not be read, and starts a scan
// there, which leaves the dialog and what is chosen in it alone.
func TestScanFromTheDialog(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	closed := filepath.Join(n.root, "closed")
	if err := os.Mkdir(closed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(closed, 0o755) })
	n.write("work/a")
	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.Collections())
	opener := `[id="dialog:` + routes.CollectionNew() + `"]`
	p.waitUntil("the scan has ended", shows("#collections-undecided-unread", "1 folder could not be read"))
	p.click(opener)
	p.waitUntil("the line says when it was", shows(entry(closed), "could not be read at ")+" && "+shows(entry(closed), "no permission"))
	p.click(entry(filepath.Join(n.root, "work")) + " input")
	p.waitUntil("a folder is chosen", shows(chosenFolder, "1 folder"))
	if err := os.Chmod(closed, 0o755); err != nil {
		t.Fatal(err)
	}
	p.click(`[id="collections-chooser-scan:post:/scan"]`)
	p.waitUntil("the dialog says what follows", shows("#collections-chooser-scan", "open this dialog again")+" && "+shows(chosenFolder, "1 folder"))
	p.waitUntil("the scan has ended", `!document.querySelector("#collections-undecided-unread")`)
	p.press(kb.Escape)
	p.waitUntil("the dialog is closed", focused(opener))
	p.click(opener)
	p.waitUntil("the line has nothing of it any more", shows(entry(closed), "no collection"))
	if value[bool](p, `!!document.querySelector("#collections-chooser-scan .hint")`) {
		t.Error("the dialog still speaks of a scan")
	}
}
