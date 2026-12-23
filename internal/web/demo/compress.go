package demo

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// compressed is h with its texts compressed by gzip, for whoever accepts that. The proxy of
// Fly.io would do it too, but only after Limited has counted the bytes. It leaves alone what is
// compressed already, so Limited counts what the visitor gets.
func compressed(h http.Handler) http.Handler {
	c := &compressor{gz: gzip.NewWriter(nil), files: map[string][]byte{}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := staticFile(r.URL.Path)
		z := &compressing{ResponseWriter: w, accepted: acceptsGzip(r.Header.Values("Accept-Encoding"))}
		h.ServeHTTP(z, r)
		// Not deferred: after a panic, half an answer must not look like a whole one.
		z.finish(c, file)
	})
}

// staticFile returns the name of the file of the package static at a path, or "".
func staticFile(path string) string {
	_, inScenario, _ := strings.Cut(strings.TrimPrefix(path, root), "/")
	if file, found := strings.CutPrefix("/"+inScenario, routes.Static("")); found {
		return file
	}
	return ""
}

// acceptsGzip understands the header of browsers and of curl. Whoever writes it in another way
// gets the text as it is, which is right too.
func acceptsGzip(accepted []string) bool {
	for one := range strings.SplitSeq(strings.Join(accepted, ","), ",") {
		name, quality, weighted := strings.Cut(one, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if !weighted {
			return true
		}
		q, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(quality), "q="), 64)
		return err == nil && q > 0
	}
	return false
}

// compressor compresses one answer after the other, because a gzip.Writer has almost 1 MB, and
// the machine of the public demo has little memory and one processor. It is safe for concurrent
// use.
type compressor struct {
	mu sync.Mutex
	gz *gzip.Writer
	// files has the files of the package static, which never change while the program runs. There
	// are only as many as that package has.
	files map[string][]byte
}

// pack returns text compressed. file is its name if it is one of the package static, and else
// empty.
func (c *compressor) pack(text []byte, file string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if packed := c.files[file]; packed != nil {
		return packed
	}
	var packed bytes.Buffer
	gz := c.gz
	if file != "" {
		gz, _ = gzip.NewWriterLevel(nil, gzip.BestCompression) // fails only for a level that does not exist
	}
	gz.Reset(&packed)
	gz.Write(text) // a bytes.Buffer takes everything
	gz.Close()
	if file != "" {
		c.files[file] = packed.Bytes()
	}
	return packed.Bytes()
}

// compressing keeps a text until it is complete, and passes everything else on at once: pictures
// and fonts, which are compressed already, and streams of events, which would be held back.
type compressing struct {
	http.ResponseWriter
	accepted bool

	begun  bool
	keep   bool
	status int
	text   bytes.Buffer
}

// begin decides once, when the headers are complete.
func (w *compressing) begin(status int) {
	if w.begun {
		return
	}
	w.begun, w.status = true, status
	h := w.Header()
	if !isText(h.Get("Content-Type")) || h.Get("Content-Encoding") != "" {
		return
	}
	h.Add("Vary", "Accept-Encoding")
	// A part of a file and a tag are for the text as it is.
	w.keep = w.accepted && status != http.StatusPartialContent && h.Get("ETag") == ""
}

func isText(kind string) bool {
	kind, _, _ = strings.Cut(kind, ";")
	switch kind {
	case "application/json", "application/javascript", "image/svg+xml":
		return true
	}
	return strings.HasPrefix(kind, "text/") && kind != "text/event-stream"
}

func (w *compressing) WriteHeader(status int) {
	w.begin(status)
	if !w.keep {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *compressing) Write(p []byte) (int, error) {
	w.begin(http.StatusOK)
	if w.keep {
		return w.text.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// finish sends the text that was kept.
func (w *compressing) finish(c *compressor, file string) {
	if !w.keep {
		return
	}
	if w.text.Len() == 0 { // such as the answer to HEAD
		w.ResponseWriter.WriteHeader(w.status)
		return
	}
	if w.status != http.StatusOK {
		file = "" // the text of an error
	}
	packed := c.pack(w.text.Bytes(), file)
	h := w.Header()
	h.Del("Accept-Ranges")
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(packed)))
	w.ResponseWriter.WriteHeader(w.status)
	w.ResponseWriter.Write(packed) // fails only when the client is gone
}

// FlushError is for http.ResponseController. Only a stream flushes, and that is never kept.
func (w *compressing) FlushError() error {
	w.begin(http.StatusOK)
	if w.keep {
		return http.ErrNotSupported
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController set the deadlines of the connection.
func (w *compressing) Unwrap() http.ResponseWriter { return w.ResponseWriter }
