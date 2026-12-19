package demo

import (
	"net/http"
	"regexp"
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

// link matches the attributes with a URL of this server. In a text, templ escapes the
// quotation mark.
var link = regexp.MustCompile(`( (?:href|src|action|formaction|data-months|data-photos|data-page|hx-(?:action|get|post|put|patch|delete)|hx-sse:connect)=")(/[^"]*)`)

// linkInJSON matches the addresses of the pictures in the lists of photos.
var linkInJSON = regexp.MustCompile(`("url":")(/[^"]*)`)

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
	if to := w.Header().Get("Location"); strings.HasPrefix(to, "/") {
		w.Header().Set("Location", w.place(to))
	}
}

func (w *rewriter) Write(p []byte) (int, error) {
	w.begin()
	link := link
	switch {
	case w.json:
		link = linkInJSON
	case !w.html:
		return w.ResponseWriter.Write(p)
	}
	changed := link.ReplaceAllStringFunc(string(p), func(attribute string) string {
		m := link.FindStringSubmatch(attribute)
		return m[1] + w.place(m[2])
	})
	if _, err := w.ResponseWriter.Write([]byte(changed)); err != nil {
		return 0, err
	}
	return len(p), nil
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
