package browser

import (
	"context"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// below returns the content of every file in a folder of the storage, by its path in there.
func (n *nas) below(folder string) map[string]string {
	n.t.Helper()
	files := map[string]string{}
	root := os.DirFS(filepath.Join(n.root, folder))
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := fs.ReadFile(root, name)
		files[name] = string(content)
		return err
	})
	if err != nil {
		n.t.Fatal(err)
	}
	return files
}

// TestSnapshots takes two snapshots with the keyboard on a small screen, and brings the older
// one back. What somebody has chosen stays when the newer one arrives, and so does the plan.
func TestSnapshots(t *testing.T) {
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
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentBlank, Capacity: 50_000_000})
	must(err)
	must(drive.Insert(blank))
	n := newNASWith(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil })
	_, err = n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Docs"), Kind: new(collection.Snapshot)}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}})
	must(err)
	n.write("work/plan.txt", "work/deleted later.txt", "work/app/main.go")
	before := n.below("work")
	n.work()

	server := record(behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	url := serve(t, server)
	p := openSized(t, url+routes.Snapshots("docs"), 390, 844)
	p.waitUntil("the stream is open", `document.body._htmx?.sse?.status === 200`)
	take := button(routes.CollectionSnapshot("docs"))
	free := `!document.querySelector('` + take + `').matches(".htmx-request, [aria-disabled=true]")`
	rows := func(count string) string {
		return `document.querySelectorAll(".snapshots-rows tr").length === ` + count
	}
	p.waitUntil("the files are known", free+" && "+shows("#snapshots-status", copy.SnapshotsNotYet))

	p.run(`document.querySelector('` + take + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the first snapshot is there", rows("1")+" && "+free)
	if got := value[string](p, `document.activeElement.id + " " + (document.querySelector("#snapshots-status")?.textContent ?? "")`); got != value[string](p, `document.querySelector('`+take+`').id`)+" " {
		t.Errorf("afterwards, the focus and the status are %q", got)
	}
	first, err := n.app.Snapshots(t.Context(), "docs")
	must(err)

	// Nothing asks for a plan before somebody wants it: that goes through all files.
	if asked := len(server.all("GET /collections/{id}/snapshots/restore")); asked != 0 {
		t.Errorf("the page has asked for %d plans by itself", asked)
	}
	p.run(`document.querySelector("#snapshots-choice button").focus()`)
	p.press(kb.Enter)
	const plan = "#snapshots-plan:not(.lazy)"
	p.waitUntil("the plan is there", shows(plan, "3 files")+" && "+shows(plan, "T001"))
	p.run(`document.querySelector("#snapshots-as-of").focus(); window.planned = document.querySelector("#snapshots-plan h2").textContent`)

	// Another snapshot. The catalog knows a time only to the second.
	must(os.Remove(filepath.Join(n.root, "work", "deleted later.txt")))
	must(os.WriteFile(filepath.Join(n.root, "work", "plan.txt"), []byte("a better plan"), 0o600))
	after := n.below("work")
	for time.Now().Unix() == first.Taken[0].TakenAt.Unix() {
		time.Sleep(5 * time.Millisecond)
	}
	_, err = n.app.TakeSnapshot(access.With(t.Context(), accesstest.Owner), "docs")
	must(err)
	// Only T001 has the deleted file now, so the job asks before it adds to the tape.
	asks, add := openSized(t, url+routes.Problems(), 390, 844), `document.querySelector('[id^="jobs-problems:"][id$=":continue"]')`
	asks.waitUntil("the job asks", shows("#jobs-problems", copy.ProblemOnlyCopy("T001", true))+" && "+add+" !== null")
	asks.run(add + `.focus()`)
	asks.press(kb.Enter)
	asks.waitUntil("the answer is taken", add+" === null")
	p.waitUntil("the second snapshot is there", rows("2")+" && "+free+` && document.querySelectorAll("#snapshots-as-of option").length === 2`)
	older := first.Taken[0].TakenAt.UTC().Format(time.RFC3339)
	if got := value[string](p, `[document.activeElement.id, document.querySelector("#snapshots-as-of").value, document.querySelector("#snapshots-plan h2").textContent === window.planned].join()`); got != "snapshots-as-of,"+older+",true" {
		t.Errorf("after the second snapshot, the form has %q, want the one of %s", got, older)
	}
	if got := value[string](p, `document.querySelector('#snapshots-plan [name="as_of"]').value`); got != older {
		t.Errorf("the button restores the snapshot of %s, want %s", got, older)
	}
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}

	// Another choice, and its plan. The address follows, so a reload shows the same.
	p.run(`{ const list = document.querySelector("#snapshots-as-of"); list.selectedIndex = 0; list.dispatchEvent(new Event("change", { bubbles: true })); }`)
	p.waitUntil("the plan is that of the newer one", shows(plan, "2 files")+` && !location.search.includes("`+strings.ReplaceAll(older, ":", "%3A")+`") && location.search.includes("as_of")`)

	// The link in the table chooses the older one, and the page shows what comes back.
	p.run(`document.querySelector(".snapshots-rows tr:last-child td:last-child a").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the older one is chosen", shows(plan, "3 files")+` && document.querySelector("#snapshots-as-of").value === "`+older+`" && location.hash === "#snapshots-restore"`)
	p.run(`document.querySelector('#snapshots-plan ` + button(routes.QueueJob()) + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the job is on Jobs", `location.pathname === "/jobs" && `+shows("#jobs-done", "3 files were restored to "+n.root+"/restore/docs-"))

	list, err := n.app.Jobs(t.Context(), []job.State{job.Running, job.Waiting, job.Stopped, job.Failed}, paging.Request{Limit: 10})
	if err != nil || len(list.Items) != 0 {
		t.Errorf("there are other jobs: %+v, %v", list.Items, err)
	}
	back, err := filepath.Glob(filepath.Join(n.root, "restore", "docs-*"))
	if err != nil || len(back) != 1 {
		t.Fatalf("the folders that came back are %q, %v", back, err)
	}
	if got := n.below(strings.TrimPrefix(back[0], n.root)); !maps.Equal(got, map[string]string{
		"work/plan.txt": before["plan.txt"], "work/deleted later.txt": before["deleted later.txt"], "work/app/main.go": before["app/main.go"],
	}) {
		t.Errorf("%q came back", got)
	}
	if got := n.below("work"); !maps.Equal(got, after) {
		t.Errorf("the folder has %q now, want %q", got, after)
	}
	must(os.RemoveAll(back[0]))

	// Somebody has deleted something and does not know its name. The number of the newer snapshot
	// leads to it, and only that comes back.
	p.run(`location.assign("` + routes.Snapshots("docs") + `")`)
	p.waitUntil("the table is there again", rows("2"))
	p.run(`document.querySelector('.snapshots-rows tr:first-child a[href$="only=deleted"]').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the list is there", `location.pathname === "/restore" && `+shows("#restore-form", "1 file was deleted by")+" && "+shows("#restore-form", "deleted later.txt")+" && "+shows("#restore-form", "This is the past: Docs"))
	p.run(`document.querySelector('[name="all"]').focus()`)
	p.press(kb.Enter)
	p.waitUntil("it is selected", shows("#restore-panel", "Restore 1 file")+" && "+shows(".restore-bar", "Restore 1 file")+" && "+shows("#restore-panel", "from the snapshot of"))
	if got := value[string](p, `document.querySelector('[name="only"]').value + " " + document.documentElement.scrollWidth`); got != "deleted 390" {
		t.Errorf("the list and its width are %q", got)
	}
	// On this screen, the restore is below the list.
	p.run(`document.querySelector(".restore-bar a").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the restore is in sight", `document.activeElement.id === "restore-panel" && document.querySelector("#restore-panel").getBoundingClientRect().top < innerHeight`)
	p.run(`document.querySelector('` + button(routes.QueueJob()) + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("this job is on Jobs too", `location.pathname === "/jobs" && `+shows("#jobs-done", "1 file was restored to "+n.root+"/restore/docs-"))
	if got := n.below(strings.TrimPrefix(back[0], n.root)); !maps.Equal(got, map[string]string{"work/deleted later.txt": before["deleted later.txt"]}) {
		t.Errorf("%q came back", got)
	}
}

// TestRestoreFromAChain chooses a snapshot whose files are on several tapes of a chain. The form names
// the tapes, and the links in the box about lost tapes lead to the page of each one.
func TestRestoreFromAChain(t *testing.T) {
	t.Parallel()
	site := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, site+demo.URL(fixture.LongChain, routes.Snapshots("projects-docs")), 390, 844)
	p.waitUntil("the chain has three tapes", `document.querySelectorAll(".snapshots-tape").length === 3 && document.querySelectorAll(".snapshots-rows tr:has(td)").length === 9`)
	p.run(`document.querySelector("#snapshots-choice button").focus()`)
	p.press(kb.Enter)
	const plan = "#snapshots-plan:not(.lazy)"
	p.waitUntil("everything needs all tapes", shows(plan, "insert 3 tapes"))
	p.run(`{ const list = document.querySelector("#snapshots-as-of"); list.selectedIndex = list.options.length - 1; list.dispatchEvent(new Event("change", { bubbles: true })); }`)
	p.waitUntil("the first snapshot needs one", shows(plan, "insert T009")+` && location.search.includes("as_of")`)
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}
	p.run(`document.querySelector('a[href$="` + routes.TapeLost("T010") + `"]').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the page about the lost tape", `location.pathname === "`+demo.URL(fixture.LongChain, routes.TapeLost("T010"))+`"`)
}
