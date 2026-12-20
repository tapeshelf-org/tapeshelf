package browser

import (
	"errors"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestANewDrive connects a second drive in the panel for developers and goes from the banner on Overview
// to a plan that is applied, with the keyboard. Every page follows by itself, and nothing that somebody
// has just chosen is lost.
func TestANewDrive(t *testing.T) {
	t.Parallel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sim, err := simulator.Open(t.TempDir())
	must(err)
	n := newNASWith(t, sim.Find)
	create := func(name string) {
		t.Helper()
		_, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: new(collection.Archive)}, nil)
		must(err)
	}
	create("Films")
	must(n.tapes.Change(t.Context(), func(tx *library.Tx) error {
		_, reserved := tx.Reserve(900, library.Target{Collection: "films", Copy: 1})
		begun, err := tx.Begin(900, tape.Tape{Generation: 5})
		room := tape.Usage{Capacity: 1000, Free: 100}
		_, formatted := tx.Formatted(900, tape.VolumeInfo{UUID: "u1", Barcode: begun.Barcode}, room)
		return errors.Join(reserved, err, formatted, tx.Written("T001", room))
	}))

	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, sim)))
	p, overview, settings, panel := open(t, url+routes.Overview()), open(t, url+routes.Overview()), open(t, url+routes.SettingsDrives()), open(t, url+routes.DevDrive())
	const banner, choice = "#overview-new-drives", "#migration-choice-films"
	for _, one := range []*page{p, overview} {
		one.waitUntil("there is no new drive", `document.querySelector("`+banner+`").hidden`)
	}
	panel.run(`document.querySelector("form[action='` + routes.DevDriveAdd() + `'] select").value = "7"`)
	panel.click(`form[action="` + routes.DevDriveAdd() + `"] button`)
	panel.waitUntil("the panel shows it", shows("main", "SIMULATOR-LTO7")+` && location.search.includes("SIMULATOR-LTO7")`)

	p.waitUntil("the banner comes by itself", shows(banner, "LTO-7")+` && !document.querySelector("`+banner+`").hidden`)
	p.run(`document.querySelector("` + banner + ` a.btn").focus()`)
	p.press(kb.Enter)
	p.waitUntil("this is the plan", `document.querySelector("`+choice+`")?.value === "finish_open"`)
	p.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	p.run(`window.same = true; document.querySelector("` + choice + `").focus()`)
	p.press("C") // "Close Vol. 1 now, …"
	p.waitUntil("the address has the choice", `new URLSearchParams(location.search).get("choice-films") === "close_open"`)

	// Somebody else changes the library. The page follows, with the choice and the focus.
	create("Docs")
	p.waitUntil("the page has the new collection", shows("#migration-drive", "Docs"))
	if !value[bool](p, `window.same && document.activeElement.id === "migration-choice-films" && document.activeElement.value === "close_open"`) {
		t.Error("the choice or the focus is lost")
	}

	// Nobody can press in the moment before the page follows, so this button is as it was then.
	const apply = "#migration-footer .btn--primary"
	p.expect(routes.MigrationApply() + ": status 409")
	p.run(`document.querySelector("` + apply + `").setAttribute("hx-vals", '{"version":"before"}'); document.querySelector("` + apply + `").focus()`)
	p.press(kb.Enter)
	p.waitUntil("it says why nothing has happened", shows("#migration-changed-error", "nothing was applied"))
	p.waitUntil("the button has the new plan", `!document.querySelector("`+apply+`").getAttribute("hx-vals").includes("before")`)
	p.waitUntil("the choice and the reason are still there", `document.querySelector("`+choice+`").value === "close_open" && `+shows("#migration-changed-error", "nothing was applied"))
	for _, d := range n.app.Drives() {
		if d.Chosen() != (d.Serial == simulator.Serial) {
			t.Errorf("after a refusal, the drive %s has the role %q", d.Serial, d.Role)
		}
	}

	p.run(`document.querySelector("` + apply + `").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the page says that it is applied", shows("main", "You applied this plan")+" && "+shows("#migration-footer", "This is what you applied")+` && document.querySelector("`+apply+`").ariaDisabled`)
	overview.waitUntil("the banner is gone", `document.querySelector("`+banner+`").hidden`)
	for serial, role := range map[string]drives.Role{simulator.Serial: drives.RoleFinishVolumes, "SIMULATOR-LTO7": drives.RoleAll} {
		if d, err := n.app.Drive(serial); err != nil || d.Role != role {
			t.Errorf("%s has the role %q, want %q, %v", serial, d.Role, role, err)
		}
	}

	// It can be changed again. A second letter right after the first one would be a part of the same word.
	p.run(`const list = document.querySelector("` + choice + `"); list.value = "finish_open"; list.dispatchEvent(new Event("change", {bubbles: true}))`)
	p.waitUntil("there is something to apply", shows("#migration-footer", "Apply the changes")+` && !document.querySelector("`+apply+`").ariaDisabled`)
	p.run(`document.querySelector("` + apply + `").focus()`)
	p.press(kb.Enter)
	p.waitUntil("this is applied too", shows("#migration-footer", "This is what you applied"))

	// The role of a drive that somebody is just choosing survives what somebody else does meanwhile.
	const form = `form[hx-patch="/drives/SIMULATOR-LTO7"]`
	settings.waitUntil("both drives have a role", `document.querySelectorAll("#settings-drives-list select").length === 2`)
	settings.run(`document.querySelector('` + form + ` select').focus()`)
	settings.press("R") // "Read only"
	settings.waitUntil("the role is chosen", `document.activeElement.value === "read_only"`)
	for _, change := range []struct {
		serial string
		role   drives.Role
	}{{"SIMULATOR-LTO7", drives.RoleNewVolumes}, {simulator.Serial, drives.RoleReadOnly}} {
		d, err := n.app.Drive(change.serial)
		must(err)
		_, err = n.app.SetDriveRole(t.Context(), d.Serial, d.Version, change.role)
		must(err)
	}
	settings.waitUntil("the open tape has no drive, and the page says so", shows("#settings-drives-list", "T001"))
	if !value[bool](settings, `document.activeElement.value === "read_only"`) {
		t.Error("the chosen role is lost")
	}
	save := func() {
		t.Helper()
		settings.run(`document.querySelector('` + form + ` button').focus()`)
		settings.press(kb.Enter)
	}
	settings.expect("/drives/SIMULATOR-LTO7: status 409")
	save()
	settings.waitUntil("it says that somebody else was faster, and shows that role", shows("#settings-drives-list-error", "changed")+` && document.querySelector('`+form+` select').value === "new_volumes"`)
	settings.run(`document.querySelector('` + form + ` select').value = "read_only"`)
	save()
	settings.waitUntil("nobody begins new volumes, and the page says so", shows("#settings-drives-list", "No drive begins new volumes"))
}
