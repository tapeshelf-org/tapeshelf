package demo

import (
	"bytes"
	"net/http"
	"strings"
)

// rewriter adds the prefix of a scenario to the URLs in an answer. The renderer writes
// a page or a fragment with one call of Write, and so does the event stream with a
// message, so no URL is ever cut in two.
type rewriter struct {
	http.ResponseWriter
	prefix string
	begun  bool
	html   bool
	json   bool
}

// withURL has the attributes with a URL of this server.
var withURL = func() map[string]bool {
	names := map[string]bool{}
	for _, name := range strings.Fields(`href src action formaction data-months data-photos data-page
		hx-action hx-get hx-post hx-put hx-patch hx-delete hx-sse:connect`) {
		names[name] = true
	}
	return names
}()

func (w *rewriter) WriteHeader(status int) {
	w.begin()
	w.ResponseWriter.WriteHeader(status)
}

// begin looks at the headers once, when they are complete.
func (w *rewriter) begin() {
	if w.begun {
		return
	}
	w.begun = true
	kind := w.Header().Get("Content-Type")
	w.html = strings.HasPrefix(kind, "text/html") || strings.HasPrefix(kind, "text/event-stream")
	w.json = strings.HasPrefix(kind, "application/json")
	for _, name := range []string{"Location", "HX-Replace-Url"} {
		if to := w.Header().Get(name); strings.HasPrefix(to, "/") {
			w.Header().Set(name, w.place(to))
		}
	}
}

func (w *rewriter) Write(p []byte) (int, error) {
	w.begin()
	changed := p
	switch {
	case w.json:
		// The addresses of the pictures in the lists of photos.
		changed = w.places(p, `"url":"`, func([]byte) bool { return true })
	case w.html:
		// In a text, templ escapes the quotation mark.
		changed = w.places(p, `="`, func(before []byte) bool {
			space := bytes.LastIndexByte(before, ' ')
			return space >= 0 && withURL[string(before[space+1:])]
		})
	}
	if _, err := w.ResponseWriter.Write(changed); err != nil {
		return 0, err
	}
	return len(p), nil
}

// places returns a text with the prefix in every URL of this server that follows after
// opening, if is agrees with what is in front of that. It does not use a regular
// expression, which would take longer than making the page.
func (w *rewriter) places(p []byte, opening string, is func(before []byte) bool) []byte {
	from := []byte(opening + "/")
	changed := make([]byte, 0, len(p)+len(p)/8)
	for {
		i := bytes.Index(p, from)
		if i < 0 {
			return append(changed, p...)
		}
		url := i + len(opening)
		changed = append(changed, p[:url]...)
		if is(p[:i]) && !bytes.HasPrefix(p[url:], []byte(root)) {
			changed = append(changed, w.prefix...)
		}
		changed, p = append(changed, '/'), p[url+1:]
	}
}

// place puts a URL into the scenario, except for the links to the others.
func (w *rewriter) place(url string) string {
	if strings.HasPrefix(url, root) {
		return url
	}
	return w.prefix + url
}

// Unwrap lets http.ResponseController flush the event stream.
func (w *rewriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
