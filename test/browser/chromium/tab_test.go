package chromium

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// TestStandstill has a page with every kind of open request, which then stops answering itself,
// because its script waits for a file.
func TestStandstill(t *testing.T) {
	b, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	tab, err := b.OpenTab(800, 600)
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!DOCTYPE html><link rel="icon" href="data:,">`)
			return
		case "/begun":
			fmt.Fprint(w, "a part")
			w.(http.Flusher).Flush()
		case "/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
		}
		asked <- r.URL.Path
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	t.Cleanup(tab.Close) // before the server, which waits for the requests
	comes := func(path string) {
		t.Helper()
		select {
		case got := <-asked:
			if got != path {
				t.Fatalf("the page has asked for %s, want %s", got, path)
			}
		case <-time.After(limit):
			t.Fatalf("the page has not asked for %s", path)
		}
	}
	says := func(want ...string) {
		t.Helper()
		got := tab.standstill(time.Second)
		for _, text := range want {
			if !strings.Contains(got, text) {
				t.Errorf("%q is missing in: %s", text, got)
			}
		}
	}

	if err := tab.Open(server.URL); err != nil {
		t.Fatal(err)
	}
	says("Open requests: none.", "The browser answers after ", "The page answers after ", server.URL+"/ is complete.")

	const begin = `fetch("/begun").then(() => fetch("/stream")).then(() => { fetch("/silent") })`
	if _, err := Run(tab, "send the requests", chromedp.Evaluate[chromedp.Void](begin, chromedp.EvalAwaitPromise)); err != nil {
		t.Fatal(err)
	}
	comes("/begun")
	comes("/stream")
	comes("/silent")
	const block = `setTimeout(() => { const r = new XMLHttpRequest(); r.open("GET", "/block", false); r.send() })`
	if _, err := Run(tab, "stop the page", chromedp.Evaluate[chromedp.Void](block)); err != nil {
		t.Fatal(err)
	}
	comes("/block")
	open := "GET " + server.URL
	says(open+"/begun (", "with a part of its answer), "+open, open+"/silent (", "without an answer), "+open+"/stream (", "an event stream).", "The browser answers after ", "The page does not answer: ")
}
