package browser

import (
	"fmt"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestStartNowAnyway begins with a collection that waits for more. Its button adds one job,
// also if somebody clicks twice, and the pages about it say so by themselves.
func TestStartNowAnyway(t *testing.T) {
	t.Parallel()
	sim, err := simulator.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := newNASWith(t, sim.Find)
	folders := []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive)}, folders); err != nil {
		t.Fatal(err)
	}
	n.write("work/Holiday/part-1.mov", "work/Holiday/part-2.mov")
	for deadline := time.Now().Add(20 * time.Second); len(n.app.Drives()) == 0 || n.app.Drives()[0].Generation == 0; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the drives are %+v", n.app.Drives())
		}
	}

	server := record(behindGate(t, web.Routes(n.log, n.app, n.bus, sim)))
	url := serve(t, server)
	p, files := open(t, url+routes.Jobs()), open(t, url+routes.CollectionFiles("films"))
	const notQueued, name = "#jobs-not-queued", "Films: 1 new item → Vol. 1"
	start := fmt.Sprintf("%s [hx-action=%q]", notQueued, routes.CollectionArchive("films"))
	p.waitUntil("Films waits for more", shows(notQueued, "waits for 50 GB")+" && "+shows(start, "Start now anyway"))
	files.waitUntil("no tape has the folder", shows(".files-tapes", "none"))

	p.doubleClick(start)
	p.waitUntil("the job is in the queue", shows(jobsQueue, name)+` && !document.querySelector("`+notQueued+` li")`)
	if sent := len(server.all("POST " + routes.CollectionArchive("films"))); sent != 1 {
		t.Errorf("two clicks have sent %d requests", sent)
	}
	files.waitUntil("the folder has a tape", shows(".files-tapes", "queued for T001"))

	// Somebody corrects the number of blank tapes. While they type, another tab changes it too.
	const blank, count = "#jobs-blank-tapes", "#jobs-blank-count"
	p.waitUntil("the box says that nobody has counted them", shows(blank, "What waits needs 1 blank tape."))
	p.click(count)
	p.press("7")
	if _, err := n.app.SetBlankTapes(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the box knows about the other tab", shows(blank, "Planned for T001."))
	if got := value[string](p, `document.activeElement.id + " " + document.querySelector("`+count+`").value`); got != "jobs-blank-count 7" {
		t.Errorf("while somebody types, the box has %q", got)
	}
	p.press(kb.Enter)
	p.waitUntil("the number is saved", `document.querySelector("`+count+`").getAttribute("value") === "7"`)

	p.click(jobsQueue + ` [hx-method="delete"]`)
	p.waitUntil("the tape is free again", shows(blank, "None of them is planned."))
	p.waitUntil("Films waits again", shows(notQueued, "waits for 50 GB")+" && "+shows(jobsQueue, "The queue is empty."))
	files.waitUntil("the folder has none", shows(".files-tapes", "none"))
}
