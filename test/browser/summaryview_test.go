package browser

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// framePolicy is what docs/exporters.md, "What a view can use", promises to a view in
// tapeshelf.
const framePolicy = "sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox; default-src 'none'; script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:"

// exampleView writes the view of docs/exporters.md and its data into a folder.
func exampleView(t *testing.T, change func(string) string) string {
	t.Helper()
	text, err := os.ReadFile("../../docs/exporters.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)\n```(?:js|html)\n(.*?)```").FindAllSubmatch(text, -1)
	if len(blocks) != 3 {
		t.Fatalf("docs/exporters.md has %d examples for a view, want data.js, pictures-001.js and index.html", len(blocks))
	}
	dir := t.TempDir()
	for i, name := range []string{"data.js", "pictures-001.js", "index.html"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(change(string(blocks[i][1]))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestTheExampleViewFromAFile(t *testing.T) {
	t.Parallel()
	dir := exampleView(t, func(text string) string { return text })
	p := open(t, "file://"+filepath.ToSlash(dir)+"/index.html#q=young%20ADEPTS&later=1")
	if found := value[string](p, `document.querySelector("#found").textContent`); found != "Golden Sun" {
		t.Errorf("the search of the address finds %q", found)
	}
	p.run(`window.messages = []; onmessage = (e) => messages.push(e.data)`)
	p.click("#found button")
	p.waitUntil("the picture is there", `document.querySelector("#opened img")?.naturalWidth === 8`)
	p.waitUntil("the message came", `messages.length === 1`)
	if got := value[string](p, `JSON.stringify(messages)`); got != `[{"type":"tapeshelf-summary-open","path":"games/retro/gba/Golden Sun (Europe).gba"}]` {
		t.Errorf("the message is %s", got)
	}
	opened := value[string](p, `document.querySelector("#opened").innerText`)
	for _, text := range []string{"Four young adepts…", "games/retro/gba/Golden Sun (Europe).gba", "T007 Retro Games Vol. 1", "RomM: https://romm.example/rom/1234"} {
		if !strings.Contains(opened, text) {
			t.Errorf("%q is missing in the opened entry:\n%s", text, opened)
		}
	}
}

// where answers the page around the frame, which cannot look into it: how many elements a
// selector finds, and where the middle of the first one is.
const where = `<script>addEventListener("message", (e) => {
	const all = document.querySelectorAll(e.data), r = all[0]?.getBoundingClientRect();
	parent.postMessage({ type: "where", found: [all.length, r ? r.x + r.width / 2 : 0, r ? r.y + r.height / 2 : 0] }, "*");
})</script>`

// inFrame asks the script where.
func inFrame(p *page, selector string) []float64 {
	p.t.Helper()
	return value[[]float64](p, `new Promise((done) => {
		addEventListener("message", (e) => { if (e.data.type === "where") done(e.data.found) }, { once: true });
		frames[0].postMessage(`+"`"+selector+"`"+`, "*");
	})`)
}

// clickInFrame uses the mouse, because only a click of a person may open a window.
func clickInFrame(p *page, selector string) {
	p.t.Helper()
	at := inFrame(p, selector)
	if at[0] == 0 {
		p.t.Fatalf("the frame has no %s", selector)
	}
	p.do("click "+selector+" in the frame", chromedp.MouseClickXY(at[1]+value[float64](p, `document.querySelector("iframe").getBoundingClientRect().x + 2`),
		at[2]+value[float64](p, `document.querySelector("iframe").getBoundingClientRect().y + 2`)))
}

// In tapeshelf, a view runs in a frame that can reach nothing. The message and a click on
// a link have to get out of it all the same.
func TestTheExampleViewInAFrame(t *testing.T) {
	t.Parallel()
	forFrame := func(text string) string {
		if strings.HasPrefix(text, "<!DOCTYPE html>") {
			return where
		}
		return ""
	}
	asked := make(chan *http.Request, 1)
	panel := exampleView(t, func(text string) string {
		return strings.Replace(text, `"panel":false`, `"panel":true`, 1) + forFrame(text)
	})
	mux := http.NewServeMux()
	var views [2]http.Handler
	views[1] = http.FileServer(http.Dir(panel))
	frame := func(which int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", framePolicy)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			views[which].ServeHTTP(w, r)
		}
	}
	mux.Handle("/view/", http.StripPrefix("/view/", frame(0)))
	mux.Handle("/panel/", http.StripPrefix("/panel/", frame(1)))
	mux.HandleFunc("/rom", func(_ http.ResponseWriter, r *http.Request) { asked <- r })
	mux.HandleFunc("/outside", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<!DOCTYPE html><title>outside</title><link rel="icon" href="data:,">
			<script>window.messages = []; onmessage = (e) => { if (e.data.type !== "where") messages.push([e.origin, e.data.type, e.data.path, e.source === frames[0]].join(" ")) }</script>
			<iframe style="width: 900px; height: 600px" sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox" src="` + r.URL.Query().Get("view") + `"></iframe>`))
	})
	url := serve(t, mux)
	views[0] = http.FileServer(http.Dir(exampleView(t, func(text string) string {
		return strings.ReplaceAll(text, "https://romm.example/rom/1234", url+"/rom") + forFrame(text)
	})))

	for _, view := range []string{"/view/", "/panel/"} {
		p := open(t, url+"/outside?view="+view+"%23q=golden")
		clickInFrame(p, `#found button`)
		p.waitUntil("the message came", `messages.length === 1`)
		if got, want := value[string](p, `messages[0]`), "null tapeshelf-summary-open games/retro/gba/Golden Sun (Europe).gba true"; got != want {
			t.Errorf("%s: the message is %q, want %q", view, got, want)
		}
		if view == "/panel/" {
			if n := inFrame(p, "#opened *")[0]; n != 0 {
				t.Errorf("with panel, the view shows the entry itself, with %v elements", n)
			}
			continue
		}
		clickInFrame(p, `#opened a`)
		if r := <-asked; r.Referer() != "" {
			t.Errorf("the link tells %q about the page", r.Referer())
		}
	}
}
