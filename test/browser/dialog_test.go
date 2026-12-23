package browser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The tests in this file are about ui.Dialog and ui.Tree, in the demo of /dev/ui.

const (
	opener = `[id="dialog:/dev/ui/dialog"]`
	dialog = "#dev-dialog"
)

// folder returns the selector of an entry of the tree.
func folder(path string) string { return `[id="dev-folder` + path + `"]` }

// focused is a JavaScript expression that is true when an element has the focus.
func focused(selector string) string { return "document.activeElement.matches(`" + selector + "`)" }

func openDialog(t *testing.T, p *page) {
	t.Helper()
	p.click(opener)
	p.waitUntil("the dialog is open with the focus in the tree", `document.querySelector("#dev-dialog")?.open === true && `+focused(folder("/empty")))
}

// TestDialog closes a dialog in each way. The focus goes back to the button every time.
func TestDialog(t *testing.T) {
	t.Parallel()
	url := serve(t, application(t))
	p := openDemo(t, url)
	closed := func(how string) {
		t.Helper()
		p.waitUntil("the dialog is gone after "+how, `!document.querySelector("#dev-dialog") && `+focused(opener))
	}
	openDialog(t, p)
	p.press(kb.Escape)
	closed("Esc")
	openDialog(t, p)
	p.click(dialog + " .dialog-head [data-close]")
	closed("×")

	// The choice is still there after an error, which is in the dialog, and after an update
	// of the page below.
	p.expect("/dev/ui/57/refuse: status 409")
	openDialog(t, p)
	p.click(folder("/games") + " .tree-label")
	p.waitUntil("the folder is chosen", shows("#dev-chosen", "Chosen: /games"))
	p.click("#dev-chosen " + button(routes.DevUIAction("57", "refuse")))
	p.waitUntil("the error is in the dialog", shows(dialog+" [role=alert]", "belongs to another collection"))
	act(t, url, step)
	p.waitUntil("the page below has changed", shows(card, "step 1"))
	if !value[bool](p, `document.querySelector("#dev-dialog [aria-checked=true]").dataset.value === "/games" && document.querySelector("#dev-dialog").open`) {
		t.Error("the update has changed the dialog")
	}
	p.click("#dev-chosen " + button(routes.DevUIAction("57", "choose")))
	closed("an action that has worked")
}

// TestTree uses the tree only with the keyboard. A folder is loaded when it is opened, and
// once.
func TestTree(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	p := openDemo(t, serve(t, app))
	openDialog(t, p)
	press := func(key, want string) {
		t.Helper()
		p.press(key)
		p.waitUntil("the focus is on "+want, focused(folder(want)))
	}
	press(kb.ArrowDown, "/games")
	if n := len(app.all("GET /dev/ui/folders")); n != 0 {
		t.Errorf("there were %d requests for folders, want none before one is opened", n)
	}
	press(kb.ArrowUp, "/empty")
	p.press(kb.ArrowRight)
	p.waitUntil("an empty folder says so", shows(folder("/empty"), "No folders in here"))
	press("g", "/games")
	p.press(kb.ArrowRight)
	p.waitUntil("the folder is open", `document.querySelectorAll('`+folder("/games")+` > ul > li').length === 4`)
	press(kb.ArrowRight, "/games/empty")
	press(kb.ArrowLeft, "/games")
	press(kb.ArrowLeft, "/games") // closes it
	press(kb.ArrowDown, "/music")
	press(kb.ArrowUp, "/games")
	press(kb.ArrowRight, "/games")
	if n := len(app.all("GET /dev/ui/folders")); n != 2 {
		t.Errorf("there were %d requests for folders, want one for each of the two", n)
	}

	// The last line loads the rest, and the focus goes to the first of them.
	press(kb.ArrowRight, "/games/empty")
	press(kb.ArrowDown, "/games/games")
	press(kb.ArrowDown, "/games/music")
	p.press(kb.ArrowDown)
	press(kb.Enter, "/games/photos")
	if !value[bool](p, `document.querySelectorAll('`+folder("/games")+` > ul > li').length === 5`) {
		t.Error("the rest of the folders did not take the place of the last line")
	}

	p.press(" ")
	p.waitUntil("the folder is chosen", shows("#dev-chosen", "Chosen: /games/photos"))
	for what, expression := range map[string]string{
		"one entry is chosen":          `[...document.querySelectorAll('#dev-dialog [aria-checked="true"]')].map(e => e.id).join() === "dev-folder/games/photos"`,
		"the one around it says so":    `document.querySelector('#dev-dialog [aria-checked="mixed"]').id === "dev-folder/games" && document.querySelector('` + folder("/games") + ` input').indeterminate`,
		"one entry is reached by Tab":  `document.querySelectorAll('#dev-dialog [role="tree"] [tabindex="0"]').length === 1`,
		"Enter has not sent the form":  `location.pathname === "/dev/ui"`,
		"the entry has a name of this": `document.getElementById(document.activeElement.getAttribute("aria-labelledby")).textContent.replace(/\s+/g, " ").trim() === "photos/ no collection 38 GB"`,
	} {
		if !value[bool](p, expression) {
			t.Errorf("wrong: %s", what)
		}
	}
	press(kb.Home, "/empty")
	p.press(kb.Tab)
	if !value[bool](p, `document.activeElement.closest('[role="tree"]') === null`) {
		t.Error("Tab stays in the tree")
	}
}

// TestTreeChoosesSeveral ticks entries one by one, as a range and all that come with another.
func TestTreeChoosesSeveral(t *testing.T) {
	t.Parallel()
	p := openDemo(t, serve(t, application(t)))
	openDialog(t, p)
	chosen := func(want string) {
		t.Helper()
		p.waitUntil("chosen is "+want, `document.querySelector("#dev-chosen p").textContent.trim() === "`+strings.TrimSpace("Chosen: "+want)+`"`)
	}
	click := func(path string, shift bool) {
		t.Helper()
		p.run(fmt.Sprintf("document.querySelector(`%s .tree-label`).dispatchEvent(new MouseEvent(\"click\", {bubbles: true, shiftKey: %t}))", folder(path), shift))
	}
	said := func(want string) {
		t.Helper()
		p.waitUntil("the tree says "+want, `document.querySelector("#dev-dialog .tree-said").textContent === "`+want+`"`)
	}
	click("/empty", false)
	chosen("/empty")
	click("/music", true)
	chosen("/empty /games /music")
	click("/games", true) // to the last one, and takes both out
	chosen("/empty")
	click("/empty", false)
	chosen("")
	p.press(" ")
	chosen("/empty")
	p.run(`document.activeElement.dispatchEvent(new KeyboardEvent("keydown", {key: "ArrowDown", shiftKey: true, bubbles: true}))`)
	chosen("/empty /games")

	// What is in a chosen folder comes with it. Pressing it changes nothing and says why.
	p.press(kb.ArrowRight)
	const inside = `document.querySelector('[id="dev-folder/games/music"]')`
	p.waitUntil("what is inside is ticked and off", inside+`?.ariaChecked === "true" && `+inside+`.ariaDisabled === "true" && `+inside+`.querySelector("input").disabled`)
	click("/games/music", false)
	said("This folder comes with the one around it.")
	chosen("/empty /games")

	// So does one that belongs to somebody else, which cannot be chosen at all.
	p.run(`document.querySelector("#dev-dialog [id='dev-folder-more']").dispatchEvent(new CustomEvent("open"))`)
	p.waitUntil("the rest is there", `document.querySelector('`+folder("/videos")+`')`)
	click("/videos", false)
	said("This folder belongs to another collection.")
	click("/photos", false)
	said("")
	chosen("/empty /games /photos")
	click("/photos", false)
	click("/videos", true) // a range leaves it out
	chosen("/empty /games /photos")
}

// TestEnterOpensADialogOnce holds the key Enter down on the button of a dialog until the dialog
// is there. The rest of the same key press neither closes it nor chooses something in it.
func TestEnterOpensADialogOnce(t *testing.T) {
	t.Parallel()
	p := openDemo(t, serve(t, application(t)))
	p.run(`document.querySelector('` + opener + `').focus()`)
	enter := kb.Encode('\r')
	p.sendKey(enter[0])
	p.waitUntil("the dialog is open", focused(folder("/empty")))
	p.run(`document.activeElement.dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", repeat: true, bubbles: true, cancelable: true}))`)
	p.run(`document.querySelector("#dev-dialog [data-close]").focus()`)
	for _, key := range enter[1:] {
		p.sendKey(key)
	}
	if got := value[string](p, `document.querySelector("#dev-dialog")?.open + " " + document.querySelectorAll("#dev-dialog [name=folder]").length`); got != "true 0" {
		t.Errorf("the dialog is open, and has so many chosen folders: %s, want true 0", got)
	}
	p.press(kb.Enter) // another press
	p.waitUntil("the dialog is closed", `!document.querySelector("#dev-dialog")`)
}

// Until the page knows about the folder that was chosen last, its buttons belong to the one
// before and do nothing.
func TestButtonsWaitForTheChoice(t *testing.T) {
	t.Parallel()
	app := record(application(t))
	chosen := hold(app, "GET "+routes.DevUIChosen())
	p := openDemo(t, serve(t, chosen))
	openDialog(t, p)
	add := "#dev-chosen " + button(routes.DevUIAction("57", "choose"))
	p.click(folder("/games") + " .tree-label")
	p.waitUntil("the button is off", `document.querySelector('`+add+`').ariaDisabled === "true"`)
	p.click(add)
	chosen.letOne(t)
	p.waitUntil("the button is on again", shows("#dev-chosen", "Chosen: /games")+` && document.querySelector('`+add+`').ariaDisabled === null`)
	if n := len(app.all("POST " + routes.DevUIAction("57", "choose"))); n != 0 {
		t.Errorf("the button has sent %d requests while it was off", n)
	}
	p.click(add)
	p.waitUntil("the dialog is gone", `!document.querySelector("#dev-dialog")`)
}
