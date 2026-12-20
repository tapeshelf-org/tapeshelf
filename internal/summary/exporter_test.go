package summary

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// exporterAt returns an Exporter whose answers come from h.
func exporterAt(t *testing.T, h http.HandlerFunc) *Exporter {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	e, err := At(server.URL + "/films/")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func export(ctx context.Context, e *Exporter) (Counts, error) {
	return e.Export(ctx, Request{}, slices.Values([]Item{}), DefaultLimits(), Handler{})
}

func TestAt(t *testing.T) {
	for _, address := range []string{"http://films:8080", "https://films.example/a/", "http://[::1]:8080"} {
		if _, err := At(address); err != nil {
			t.Errorf("At(%q) = %v", address, err)
		}
	}
	for _, address := range []string{"", "films:8080", "//films", "http://", "http://:8080", "ftp://films", "file:///etc/passwd", "http://films/?a=b", "http://films/#a", "http://me:secret@films", "http://a b"} {
		if _, err := At(address); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("At(%q) = %v, want an error without the password", address, err)
		}
	}
}

func TestExport(t *testing.T) {
	var got, length string
	e := exporterAt(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got, length = fmt.Sprintf("%s %s\n%s", r.Method, r.URL.Path, body), fmt.Sprint(int64(len(body)) == r.ContentLength)
		w.Write(archive(t, lines(goodHeader, `{"path":"a"}`)))
	})
	counts, err := e.Export(t.Context(), Request{Collection: Collection{"films", "Films & more", "archive"}, Folders: []string{"films"}, Reason: ForWrite, Job: 57},
		slices.Values([]Item{{"films/Żółć", 5, time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC)}, {"films/b", 6, time.Time{}}}), DefaultLimits(), Handler{})
	if err != nil || counts.Entries != 1 {
		t.Errorf("%+v, %v", counts, err)
	}
	want := `POST /films/export
{"contract":1,"collection":{"id":"films","name":"Films & more","kind":"archive"},"folders":["films"],"reason":"write","job":57}
{"path":"films/Żółć","size":5,"modified":"2026-12-18T19:00:00Z"}
{"path":"films/b","size":6}
`
	if got != want || length != "true" {
		t.Errorf("the request is\n%s\nwant\n%s\nwith its length: %s", got, want, length)
	}
}

func TestAbout(t *testing.T) {
	for body, want := range map[string]string{
		`{"exporter":"romm","version":"0.1","contracts":[2,1],"new":1}`: "",
		`{"exporter":"romm","contracts":[2]}`:                           "knows the contracts [2], and this tapeshelf only knows 1",
		`{"exporter":"romm"}`:                                           "not an exporter",
		`{"exporter":"romm","contracts":["1"]}`:                         "not an exporter",
		`<html>`:                                                        "not an exporter",
		`{"exporter":"` + strings.Repeat("x", 1<<20) + `"}`:             "not an exporter",
	} {
		e := exporterAt(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/films/" {
				t.Errorf("the request is %s %s", r.Method, r.URL.Path)
			}
			io.WriteString(w, body)
		})
		about, err := e.About(t.Context())
		if want == "" && (err != nil || about.Exporter != "romm" || about.Version != "0.1") || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%.60s: %+v, %v, want %q", body, about, err, want)
		}
	}
}

func TestAnswersThatAreNoBundle(t *testing.T) {
	whole := archive(t, lines(goodHeader, `{"path":"a"}`), file("later", strings.Repeat("x", 5000)))
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") }))
	defer other.Close()
	for name, c := range map[string]struct {
		answer  http.HandlerFunc
		want    string
		refused bool
	}{
		"an error with a text": {func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(500)
			io.WriteString(w, `{"error":"RomM \u001b[31mdoes not\n answer"}`)
		}, "the exporter answered 500 Internal Server Error: RomM [31mdoes not  answer", false},
		"an error that is long": {func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"`+strings.Repeat("ż", 1000)+`"}`)
		}, "400 Bad Request: " + strings.Repeat("ż", 250) + "…", false},
		"an error of a proxy": {func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(502)
			io.WriteString(w, `<html><h1>502`)
		}, "502 Bad Gateway: it does not say why", false},
		"an error without an end": {func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(500)
			io.Copy(w, io.LimitReader(endless{}, 1<<20))
		}, "500 Internal Server Error: it does not say why", false},
		"no content": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, "answered 204 No Content", false},
		"a redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		},
			`has moved to "` + other.URL + `"; use that address`, false},
		"gzip by HTTP": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(whole)
		}, "Content-Encoding", true},
		"a page":              {func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<!DOCTYPE html>") }, "not a tar stream", true},
		"no content with 200": {func(http.ResponseWriter, *http.Request) {}, "is empty", true},
		"less than the length": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(whole)))
			w.Write(whole[:3000])
		}, "ends in the middle", true},
		"chunks that were cut": {func(w http.ResponseWriter, _ *http.Request) {
			w.Write(whole[:3000])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}, "ends in the middle", true},
		// HTTP itself sees nothing wrong here.
		"chunks that end early": {func(w http.ResponseWriter, _ *http.Request) { w.Write(whole[:len(whole)-1024]) }, "ends in the middle", true},
		"no length at all": {func(w http.ResponseWriter, _ *http.Request) {
			conn, out, _ := w.(http.Hijacker).Hijack()
			fmt.Fprintf(out, "HTTP/1.0 200 OK\r\n\r\n%s", whole[:len(whole)-1024])
			out.Flush()
			conn.Close()
		}, "ends in the middle", true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := export(t.Context(), exporterAt(t, c.answer))
			if err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrRefused) != c.refused {
				t.Errorf("the error is %v, want %q", err, c.want)
			}
		})
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	gone, err := At("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := export(t.Context(), gone); err == nil || !strings.Contains(err.Error(), "nothing answers at this port") {
		t.Errorf("without a server: %v", err)
	}
}

// The address can belong to something else by mistake, or on purpose. What that sends is
// nobody's matter.
func TestNothingOfAnotherServiceIsShown(t *testing.T) {
	for name, c := range map[string]struct{ sent, want string }{
		"SSH":               {"SSH-2.0-secret\r\n", "does not speak HTTP"},
		"a strange status":  {"HTTP/1.1 secret\r\n\r\n", "does not speak HTTP"},
		"a strange header":  {"HTTP/1.1 200 OK\r\nsecret\r\n\r\n", "does not speak HTTP"},
		"nothing":           {"", "closed the connection"},
		"a redirect":        {"HTTP/1.1 302 Found\r\nLocation: https://me:secret@login.example/in?token=secret#secret\r\n\r\n", `"https://login.example/in"`},
		"a short redirect":  {"HTTP/1.1 302 Found\r\nLocation: /in?token=secret\r\n\r\n", `/in"; use that`},
		"a broken redirect": {"HTTP/1.1 302 Found\r\nLocation: ://secret\r\n\r\n", "does not speak HTTP"},
		"strange chunks":    {"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nsecret\r\n", "the connection broke"},
		"a page":            {"HTTP/1.1 404 Not Found\r\n\r\n<html>secret", "it does not say why"},
	} {
		t.Run(name, func(t *testing.T) {
			e := exporterAt(t, func(w http.ResponseWriter, _ *http.Request) {
				conn, out, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				out.WriteString(c.sent)
				out.Flush()
				conn.Close()
			})
			_, err := export(t.Context(), e)
			if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("the error is %v, want %q", err, c.want)
			}
			if _, err := e.About(t.Context()); err == nil || strings.Contains(err.Error(), "secret") {
				t.Errorf("the question who it is gives %v", err)
			}
		})
	}
	for address, want := range map[string]string{
		"http://films.invalid":                                    "no server with this name",
		"http://127.0.0.1:99999":                                  "cannot be reached",
		strings.Replace(plainServer(t), "http://", "https://", 1): "begin with http://",
	} {
		e, err := At(address)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := export(t.Context(), e); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", address, err, want)
		}
	}
}

func plainServer(t *testing.T) string {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	return server.URL
}

// Wherever an exporter stops, everything ends with the context, and the connection is
// closed, so that the exporter sees it too.
func TestAnExporterThatHangs(t *testing.T) {
	t.Parallel()
	whole := archive(t, lines(goodHeader, `{"path":"a","picture":"pictures/1"}`), file("pictures/1", strings.Repeat("x", 5000)))
	for name, sent := range map[string]string{
		"before it answers": "",
		"in the headers":    "HTTP/1.1 200 OK\r\n",
		"before the bundle": "HTTP/1.1 200 OK\r\n\r\n",
		"in summary.jsonl":  "HTTP/1.1 200 OK\r\n\r\n" + string(whole[:600]),
		"in a picture":      "HTTP/1.1 200 OK\r\n\r\n" + string(whole[:3000]),
		"before the end":    "HTTP/1.1 200 OK\r\n\r\n" + string(whole[:len(whole)-1024]),
		"in an error":       "HTTP/1.1 500 No\r\n\r\n{",
		"in a short answer": "HTTP/1.1 500 No\r\nContent-Length: 100\r\n\r\n{",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancelCause(t.Context())
			closed := make(chan error, 1)
			e := exporterAt(t, func(w http.ResponseWriter, _ *http.Request) {
				conn, out, err := w.(http.Hijacker).Hijack()
				if err != nil {
					closed <- err
					return
				}
				defer conn.Close()
				out.WriteString(sent)
				out.Flush()
				context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now().Add(10 * time.Second)) })
				time.AfterFunc(20*time.Millisecond, func() { cancel(errors.New("not done after a moment")) })
				_, err = bufio.NewReader(conn).ReadByte()
				closed <- err
			})
			want := "not done after a moment"
			if strings.Contains(sent, " 500 ") {
				want = "the exporter answered 500 Internal Server Error: it does not say why" // which says more
			}
			if _, err := export(ctx, e); err == nil || err.Error() != want {
				t.Errorf("the error is %v, want %q", err, want)
			}
			if err := <-closed; err != io.EOF && !strings.Contains(fmt.Sprint(err), "reset") {
				t.Errorf("the exporter sees %v, want that the connection is closed", err)
			}
		})
	}
}

func recordBody(to io.Writer, answer []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		io.Copy(to, r.Body)
		w.Write(answer)
	}
}
