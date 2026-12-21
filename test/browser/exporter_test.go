package browser

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// An exporter is entered, tested, saved, asked and removed, and nothing else that was typed
// is lost on the way.
func TestExporterSettings(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	name, kind := "Work", collection.Archive
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	n.write("work/a", "work/b", "work/c")
	exporter := summarytest.Start(t)
	exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"The first","picture":"pictures/a.png"}`, `{"path":"work/b"}`, `{"path":"work/z"}`},
		summarytest.File{Name: "pictures/a.png", Content: summarytest.PNG}))
	address := exporter.URL()
	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.CollectionSettings("work"))

	const (
		form  = "#collections-settings-work"
		field = form + ` [name="exporter.address"]`
		said  = "#collections-exporter-work"
		save  = `button[form="collections-settings-work"]`
	)
	// A button does nothing until the request before it has ended.
	p.run(`window.answers = 0; document.addEventListener("htmx:finally:request", (e) => { if (e.detail.ctx.request.method !== "GET") window.answers++ })`)
	answers := 0
	press := func(what, button, until string) {
		t.Helper()
		answers++
		p.click(button)
		p.waitUntil(what, until+fmt.Sprintf(" && window.answers === %d", answers))
	}
	button := func(action string) string { return form + ` [hx-action$="` + action + `"]` }

	p.click(field)
	p.press(address)
	press("the exporter has answered", button("/summary/test"), shows("#collections-tested-work", "✓ films, version 1.2, answered"))
	if c, err := n.app.Collection(t.Context(), "work"); err != nil || c.Settings.Exporter != nil {
		t.Fatalf("a test has stored something: %+v, %v", c.Settings.Exporter, err)
	}
	press("the exporter is saved", save, shows(said, "It was not asked yet."))
	// The summary is stored before the run ends, and until then the button Update is busy and does
	// nothing. An answer can come in between.
	ended := `!document.querySelector("` + said + ` [aria-busy]")`
	press("the exporter was asked", button("/summary/update"), shows(said, "2 films, 1 with a picture · 1 item has no entry · 1 entry is for a file that the collection does not have")+" && "+ended)

	exporter.Answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	p.click(form + ` [name="label_name"]`)
	p.press(" box")
	press("the second question has failed", button("/summary/update"), shows(said, "500")+" && "+shows(said, "The summary above stays.")+" && "+shows(said, "2 films"))

	p.tab.OnDialog(func(string) bool { return true })
	press("the exporter is gone", form+` [hx-vals*="no_exporter"]`, `!document.querySelector("`+said+` button") && document.querySelector('`+field+`').value === ""`)
	if got := value[string](p, `document.querySelector('`+form+` [name="label_name"]').value`); got != "Work box" {
		t.Errorf("the name on the labels is %q", got)
	}
	c, err := n.app.Collection(t.Context(), "work")
	if err != nil || c.Settings.Exporter != nil || c.LabelName != "Work" {
		t.Errorf("at the end, the collection is %+v, %v", c, err)
	}
}
