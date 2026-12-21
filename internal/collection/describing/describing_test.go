package describing_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
)

// rig is a service with a collection "films" and an exporter in memory. Create it in a
// bubble.
type rig struct {
	*describing.Service
	t           *testing.T
	store       *store.Store
	catalog     *catalog.Catalog
	collections *collection.Collections
	exporter    *summarytest.Exporter
	bus         *events.Bus
	folder      string
	free        atomic.Int64
	row         int64
	scan        int64
	log         bytes.Buffer
	stop        func()
	pictures    *describing.Pictures // see pictures_test.go
	tapes       []library.Tape
}

func start(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: storetest.New(t), bus: events.New(), exporter: summarytest.Start(t), folder: filepath.Join(t.TempDir(), "summaries")}
	setuptest.Done(t, r.store, r.bus)
	r.free.Store(1 << 40)
	root := t.TempDir()
	r.must(os.Mkdir(filepath.Join(root, "films"), 0o755))
	folders := storage.New(storage.Config{Root: root, Log: slog.New(slog.DiscardHandler), Bus: r.bus})
	r.collections, r.catalog = collection.New(r.store, r.bus, folders), catalog.New(r.store)
	name, kind := "Films", collection.Archive
	_, err := r.collections.Create(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: filepath.Join(root, "films"), IncludeSubfolders: true}})
	r.must(err)
	d, err := r.collections.Described(t.Context(), "films")
	r.must(err)
	r.row = d.Row
	r.run()
	r.set(collection.ExporterChanges{Address: new(summarytest.Address)})
	return r
}

// run starts the service, as after a start of the server.
func (r *rig) run() {
	r.Service = describing.New(describing.Config{
		Log: slog.New(slog.NewTextHandler(&r.log, nil)), Collections: r.collections, Catalog: r.catalog, Bus: r.bus, Folder: r.folder,
		Dial: r.exporter.Dial, Size: r.store.Size, Free: func(string) (int64, error) { return r.free.Load(), nil },
		Pictures: r.pictures, DefaultView: map[string][]byte{"index.html": []byte("the page of tapeshelf")},
		Tapes: func(context.Context) ([]library.Tape, error) { return r.tapes, nil },
	})
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	service := r.Service
	go func() {
		defer close(done)
		service.Run(ctx)
	}()
	stopped := false
	r.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	r.t.Cleanup(r.stop)
	synctest.Wait()
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) set(e collection.ExporterChanges) {
	r.t.Helper()
	c, err := r.collections.Get(r.t.Context(), "films")
	r.must(err)
	_, err = r.collections.Update(r.t.Context(), "films", c.Version, collection.Changes{Exporter: &e})
	r.must(err)
	r.Settle(r.t.Context(), "films")
}

// files puts files on the NAS, each an item. A path that begins with "-" is gone.
func (r *rig) files(paths ...string) {
	r.t.Helper()
	ctx := r.t.Context()
	var err error
	if r.scan, err = r.catalog.StartScan(ctx, catalogtest.Now); err != nil {
		r.t.Fatal(err)
	}
	batch := catalog.Batch{Scan: r.scan, Collection: r.row}
	for _, path := range paths {
		if path, gone := strings.CutPrefix(path, "-"); gone {
			batch.Gone = append(batch.Gone, r.file(path))
			continue
		}
		batch.Found = append(batch.Found, catalog.Found{Path: path, Item: path, Size: 1, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(path)})
	}
	_, err = r.catalog.RecordScan(ctx, batch)
	r.must(err)
}

func (r *rig) file(path string) (id int64) {
	r.t.Helper()
	r.must(r.store.ReadTx(r.t.Context(), func(q *gen.Queries) error {
		d, err := r.catalog.Folder(r.t.Context(), r.row, filepath.Dir(path))
		if err != nil {
			return err
		}
		f, err := q.FindFile(r.t.Context(), gen.FindFileParams{DirID: d.ID, Name: filepath.Base(path)})
		id = f.ID
		return err
	}))
	return id
}

// archive puts files on another tape.
func (r *rig) archive(paths ...string) {
	r.t.Helper()
	r.archiveOn(catalogtest.Tape(r.t, r.store, r.row), paths...)
}

func (r *rig) archiveOn(tape int64, paths ...string) {
	r.t.Helper()
	var all []catalog.Written
	for i, path := range paths {
		all = append(all, catalog.Written{Partition: "b", Block: int64(i + 1), Size: 1, Content: &catalog.WrittenContent{
			File: r.file(path), Size: 1, ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(path),
		}})
	}
	ids, err := r.catalog.RecordWritten(r.t.Context(), tape, 1, catalogtest.Now, all)
	r.must(err)
	r.must(r.catalog.Verified(r.t.Context(), ids, catalogtest.Now))
}

func (r *rig) write() describing.Result {
	r.t.Helper()
	result, err := r.ForWrite(r.t.Context(), "films", 7, quiet)
	r.must(err)
	return result
}

func (r *rig) last() *catalog.Summary {
	r.t.Helper()
	s, err := r.Summary(r.t.Context(), "films")
	r.must(err)
	if s.Last == nil {
		r.t.Fatal("there is no state")
	}
	return s.Last
}

func (r *rig) want(when, entries string) {
	r.t.Helper()
	all, err := r.catalog.SummaryEntries(r.t.Context(), r.row, "", 1000)
	r.must(err)
	var got []string
	for _, e := range all {
		text := e.Title
		if e.Kept {
			text += "*"
		}
		got = append(got, text)
	}
	if text := strings.Join(got, " "); text != entries {
		r.t.Errorf("%s: the entries are %q, want %q", when, text, entries)
	}
}

// disk returns what is in the folder of the collection.
func (r *rig) disk() (all []string) {
	r.t.Helper()
	err := filepath.WalkDir(r.folder, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(r.folder, path)
			if i := strings.Index(rel, "pictures/"); i >= 0 {
				rel = rel[:i+len("pictures/")+4]
			}
			all = append(all, rel)
		}
		return err
	})
	if !errors.Is(err, fs.ErrNotExist) {
		r.must(err)
	}
	return all
}

func bubble(t *testing.T, f func(t *testing.T, r *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { f(t, start(t)) })
}

func entry(title, path string) string { return fmt.Sprintf(`{"title":%q,"path":%q}`, title, path) }

func TestAnExporterIsAsked(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b", "films/c", "films/bad\xff")
		r.exporter.Sends(summarytest.Bundle(t, []string{
			`{"title":"A","path":"films/a","picture":"pictures/1.png"}`, `{"title":"B","path":"films/b","picture":"pictures/2.png"}`,
			entry("None", "films/none"), `{"path":"films/c","year":"x"}`,
		}, summarytest.File{Name: "pictures/1.png", Content: summarytest.PNG}, summarytest.File{Name: "pictures/2.png", Content: "<svg>"},
			summarytest.File{Name: "view/index.html", Content: "hello"}, summarytest.File{Name: "view/js/a.js", Content: "1"}))
		sub := r.bus.Subscribe()
		defer sub.Close()
		result := r.write()
		if !result.Asked || result.Failure != "" || result.Who != "the exporter films" || result.Summary.Entries != 2 {
			t.Errorf("the result is %+v", result)
		}
		r.want("after the run", "A B")
		asked := r.exporter.Requests()
		if len(asked) != 1 || asked[0].Reason != "write" || asked[0].Job != 7 || asked[0].Collection.ID != "films" || asked[0].Collection.Kind != "archive" ||
			!slices.Equal(asked[0].Folders, []string{"films"}) || len(asked[0].Items) != 3 || asked[0].Items[0].Path != "films/a" || asked[0].Items[0].Size != 1 ||
			!asked[0].Items[0].Modified.Equal(catalogtest.Now) {
			t.Errorf("the exporter was asked %+v", asked)
		}
		s := r.last()
		if s.Exporter.Name != "films" || s.Entry.Many != "films" || s.Pictures != 1 || s.WithoutPath != 1 || s.LeftOut != 1 || s.ItemsWithout != 2 || s.ProblemCount != 2 ||
			len(s.Problems) != 2 || s.Problems[0].Line != 5 || s.Problems[1].File != "pictures/2.png" || s.Failure != nil || s.Reason != "write" {
			t.Errorf("the state is %+v", s)
		}
		hash := *catalogtest.Hash(summarytest.PNG)
		if got, want := r.disk(), []string{"films/1/pictures/" + hash.String()[:4], "films/1/view/index.html", "films/1/view/js/a.js"}; !slices.Equal(got, want) {
			t.Errorf("on the disk are %q, want %q", got, want)
		}
		if n := len(sub.C); n != 2 { // the beginning and the end
			t.Errorf("there were %d events", n)
		}

		// The next one takes its place, on the disk too.
		r.exporter.Says(entry("A2", "films/a"))
		r.write()
		r.want("the second run", "A2")
		if got := r.disk(); len(got) != 0 {
			t.Errorf("on the disk are %q", got)
		}
	})
}

// Whatever goes wrong, the last good answer stays, nobody waits longer than the limit, and
// the state says what it was.
func TestNothingIsLostWhenAnExporterFails(t *testing.T) {
	t.Parallel()
	whole := summarytest.Bundle(t, []string{entry("New", "films/b")}, summarytest.File{Name: "view/index.html", Content: strings.Repeat("x", 100_000)})
	for name, c := range map[string]struct {
		do   func(r *rig)
		want string
		took time.Duration
	}{
		"nobody is there": {func(r *rig) { r.exporter.Gone() }, "No summary from the exporter films: nothing answers at this port; check the address, and whether the exporter is running.", 0},
		"an error": {func(r *rig) {
			r.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(500)
				io.WriteString(w, `{"error":"The token is wrong."}`)
			})
		}, "No summary from the exporter films: the exporter answered 500 Internal Server Error: The token is wrong.", 0},
		"it stops in the middle": {func(r *rig) { r.exporter.Sends(whole[:len(whole)-1024]) },
			"No summary from the exporter films: the bundle was refused: it ends in the middle; perhaps the exporter has stopped, or the connection was cut.", 0},
		"it never answers": {func(r *rig) {
			r.exporter.Answer(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
		}, "No answer from the exporter films after 10 minutes.", 10 * time.Minute},
		"it does not go on": {func(r *rig) { r.exporter.Hangs(whole[:len(whole)/2]) },
			"No summary from the exporter films: it was not done after 10 minutes.", 10 * time.Minute},
		"a byte each minute": {func(r *rig) {
			r.exporter.Answer(func(w http.ResponseWriter, r *http.Request) {
				for _, b := range whole {
					w.Write([]byte{b})
					w.(http.Flusher).Flush()
					select {
					case <-time.After(time.Minute):
					case <-r.Context().Done():
						return
					}
				}
			})
		}, "No answer from the exporter films after 10 minutes.", 10 * time.Minute},
		"too much": {func(r *rig) {
			r.set(collection.ExporterChanges{MaxBundle: new(int64(1 << 20))})
			r.exporter.Answer(func(w http.ResponseWriter, r *http.Request) {
				w.Write(whole[:len(whole)-1024])
				for r.Context().Err() == nil { // files that nobody knows
					w.Write(summarytest.Bundle(t, nil, summarytest.File{Name: "later", Content: strings.Repeat("x", 100_000)})[1024:102_400])
				}
			})
		}, "", 0},
		"a redirect": {func(r *rig) {
			r.exporter.Answer(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "http://169.254.169.254/latest?token=secret", http.StatusFound)
			})
		}, `No summary from the exporter films: the exporter answered 302 Found and has moved to "http://169.254.169.254/latest"; use that address.`, 0},
		"another service": {func(r *rig) {
			r.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<html>") })
		}, "No summary from the exporter films: the bundle was refused: it is not a tar stream; it begins with \"<html>\".", 0},
		"another header": {func(r *rig) {
			r.exporter.Sends(bytes.Replace(whole, []byte(`"version":1,`), []byte(`"version":2,`), 1))
		}, "", 0},
		"the disk is nearly full": {func(r *rig) { r.free.Store(2_000_000_100) },
			"", 0},
		"the disk becomes full": {func(r *rig) {
			r.exporter.Answer(func(w http.ResponseWriter, req *http.Request) {
				r.free.Store(1_000_000_000)
				w.Write(whole)
			})
		}, "No summary from the exporter films: the disk with the catalog has only 1.0 GB free, and 2.0 GB have to stay free for the catalog itself.", 0},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.files("films/a", "films/b")
				r.exporter.Sends(summarytest.Bundle(t, []string{`{"title":"Old","path":"films/a","picture":"pictures/1"}`}, summarytest.File{Name: "pictures/1", Content: summarytest.JPEG}))
				r.write()
				before, disk := r.last(), r.disk()
				c.do(r)
				began := time.Now()
				result := r.write()
				if took := time.Since(began); took != c.took {
					t.Errorf("the job has waited %s, want %s", took, c.took)
				}
				if c.want != "" && result.Failure != c.want || result.Failure == "" || !result.Asked || result.Summary == nil || result.Summary.Run != before.Run {
					t.Errorf("the result is %+v, want\n%s", result, c.want)
				}
				r.want("after the failure", "Old")
				now := r.last()
				if now.Failure == nil || now.Failure.Message != result.Failure || now.Failure.Reason != "write" || now.Failure.Took != c.took {
					t.Errorf("the state has the failure %+v", now.Failure)
				}
				if now.Failure = nil; fmt.Sprint(*now) != fmt.Sprint(*before) {
					t.Errorf("the state has changed from\n%+v to\n%+v", *before, *now)
				}
				if got := r.disk(); !slices.Equal(got, disk) || len(got) != 1 {
					t.Errorf("on the disk are %q, want %q", got, disk)
				}
				synctest.Wait()
				if n := r.exporter.Ended(); n != len(r.exporter.Requests()) {
					t.Errorf("%d of %d requests have ended", n, len(r.exporter.Requests()))
				}
				if strings.Contains(result.Failure, "secret") || strings.Contains(r.log.String(), "level=ERROR") {
					t.Errorf("the failure is %s, and the log is\n%s", result.Failure, &r.log)
				}

				// And then it works again.
				r.free.Store(1 << 40)
				r.exporter.Sends(whole)
				if result := r.write(); result.Failure != "" {
					t.Errorf("the next run has failed: %s", result.Failure)
				}
				r.want("the next run", "New")
				if r.last().Failure != nil {
					t.Error("the state still has the failure")
				}
			})
		})
	}
}

// The room is checked while the answer comes, and not only before it.
func TestTheDiskIsWatchedWhileReading(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		const all = 64 << 20
		r.free.Store(2_000_000_000 + all/2)
		sent := 0
		r.exporter.Answer(func(w http.ResponseWriter, req *http.Request) {
			var entries []string
			var files []summarytest.File
			for i := range 8 {
				name := fmt.Sprintf("pictures/%d", i)
				entries = append(entries, fmt.Sprintf(`{"path":"films/%d","picture":%q}`, i, name))
				files = append(files, summarytest.File{Name: name, Content: summarytest.PNG + fmt.Sprint(i) + strings.Repeat("x", 7<<20)})
			}
			for stream := summarytest.Bundle(t, entries, files...); len(stream) > 0; {
				n, err := w.Write(stream[:min(len(stream), 1<<20)])
				if err != nil {
					return
				}
				r.free.Add(int64(-n))
				sent, stream = sent+n, stream[n:]
			}
		})
		if result := r.write(); !strings.Contains(result.Failure, "have to stay free for the catalog itself") {
			t.Errorf("the result is %+v", result)
		}
		synctest.Wait()
		if sent > all*3/4 {
			t.Errorf("%d bytes were read", sent)
		}
	})
}

func TestAJobIsCancelled(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a")
		r.exporter.Hangs(nil)
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Minute, cancel)
		began := time.Now()
		_, err := r.ForWrite(ctx, "films", 1, quiet)
		synctest.Wait()
		if !errors.Is(err, context.Canceled) || time.Since(began) != time.Minute || r.exporter.Ended() != 1 {
			t.Errorf("after %s: %v, and %d requests have ended", time.Since(began), err, r.exporter.Ended())
		}
		if s, err := r.Summary(t.Context(), "films"); err != nil || s.Last != nil || s.Running != nil {
			t.Errorf("a job that was cancelled is a failure of the exporter: %+v, %v", s, err)
		}
	})
}

// Update now cannot start another question while a write owns the current one.
func TestUpdateIsRefusedWhileAWriteAsks(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a")
		entered, release := make(chan struct{}), make(chan struct{})
		r.exporter.Answer(func(w http.ResponseWriter, req *http.Request) {
			close(entered)
			select {
			case <-release:
				w.Write(summarytest.Bundle(t, []string{entry("A", "films/a")}))
			case <-req.Context().Done():
			}
		})
		defer close(release)
		done := make(chan struct{})
		go func() {
			defer close(done)
			result, err := r.ForWrite(t.Context(), "films", 57, quiet)
			if err != nil || result.Failure != "" || result.Summary == nil || result.Summary.Entries != 1 {
				t.Errorf("the write got %+v, %v", result, err)
			}
		}()
		<-entered
		before, err := r.Summary(t.Context(), "films")
		r.must(err)
		if before.Running == nil || before.Running.Reason != summary.ForWrite || before.Running.Job != 57 {
			t.Fatalf("the write is not asking: %+v", before)
		}
		_, err = r.Update(t.Context(), "films")
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict {
			t.Errorf("Update now while the write asks: %v", err)
		}
		after, err := r.Summary(t.Context(), "films")
		r.must(err)
		if after.Running == nil || *after.Running != *before.Running || len(r.exporter.Requests()) != 1 {
			t.Errorf("Update now changed the write's question: %+v, requests %+v", after.Running, r.exporter.Requests())
		}
		// Release the answer before waiting, also on an assertion failure.
		release <- struct{}{}
		<-done
		r.want("after the write's answer", "A")
	})
}

func TestUpdate(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a")
		r.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(time.Minute)
			w.Write(summarytest.Bundle(t, []string{entry("A", "films/a")}))
		})
		began := time.Now()
		s, err := r.Update(t.Context(), "films")
		if err != nil || s.Running == nil || s.Running.Reason != "update" || !s.Running.Since.Equal(began) || s.Running.Limit != 10*time.Minute || time.Since(began) != 0 {
			t.Errorf("after %s: %+v, %v", time.Since(began), s, err)
		}
		_, err = r.Update(t.Context(), "films")
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict {
			t.Errorf("a second one: %v", err)
		}
		// A job that begins now uses the same answer.
		time.Sleep(30 * time.Second)
		result := r.write()
		if time.Since(began) != time.Minute || result.Failure != "" || result.Summary.Entries != 1 || len(r.exporter.Requests()) != 1 {
			t.Errorf("the job has after %s %+v", time.Since(began), result)
		}
		if s, err := r.Summary(t.Context(), "films"); err != nil || s.Running != nil || s.Last.Reason != "update" || s.Last.Took != time.Minute {
			t.Errorf("the state is %+v, %v", s, err)
		}
		r.want("after the update", "A")

		// A job that is cancelled leaves the question of the user alone.
		_, err = r.Update(t.Context(), "films")
		r.must(err)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := r.ForWrite(ctx, "films", 1, quiet); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the job ends with %v", err)
		}
		time.Sleep(2 * time.Minute)
		if len(r.exporter.Requests()) != 2 || r.last().Failure != nil || r.last().Run != 2 {
			t.Errorf("the state is %+v", r.last())
		}
	})
}

// The server stops, and after the next start nothing is left of it.
func TestTheServerStops(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b")
		r.exporter.Says(entry("A", "films/a"))
		r.write()
		r.exporter.Hangs(summarytest.Bundle(t, []string{entry("B", "films/b")}, summarytest.File{Name: "view/index.html", Content: "x"})[:3000])
		_, err := r.Update(t.Context(), "films")
		r.must(err)
		time.Sleep(time.Second)
		began := time.Now()
		r.stop()
		took := time.Since(began)
		synctest.Wait() // the exporter learns a moment later that nobody listens any more
		if ended := r.exporter.Ended(); took != 0 || ended != 2 {
			t.Errorf("the stop took %s, and %d requests have ended", took, ended)
		}
		if _, err := r.Update(t.Context(), "films"); err == nil {
			t.Error("a service that has stopped begins a run")
		}
		r.run()
		r.want("after the start", "A")
		if r.last().Failure != nil || len(r.disk()) != 0 {
			t.Errorf("the state is %+v, and on the disk are %q", r.last(), r.disk())
		}
	})
}

// The process ends without any warning in the middle of a run.
func TestAfterACrash(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b")
		r.exporter.Sends(summarytest.Bundle(t, []string{`{"title":"A","path":"films/a","picture":"pictures/1"}`}, summarytest.File{Name: "pictures/1", Content: summarytest.PNG}))
		r.write()
		before := r.disk()
		r.stop()
		// What a run leaves that was storing its entries, and the folder of a collection that
		// was deleted.
		run, err := r.catalog.NewSummaryRun(t.Context(), r.row)
		r.must(err)
		_, err = run.Add(t.Context(), []catalog.SummaryEntry{{Entry: entryFor("films/b")}})
		r.must(err)
		for _, name := range []string{"films/2/pictures/abcdef", "films/2/entries.jsonl", "deleted/4/view/index.html"} {
			r.must(os.MkdirAll(filepath.Dir(filepath.Join(r.folder, name)), 0o755))
			r.must(os.WriteFile(filepath.Join(r.folder, name), nil, 0o600))
		}
		r.run()
		r.want("after the start", "A")
		if got := r.disk(); !slices.Equal(got, before) {
			t.Errorf("on the disk are %q, want %q", got, before)
		}
		r.must(r.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			last, err := q.GetLastSummaryRun(t.Context(), r.row)
			if last != 1 {
				t.Errorf("there are entries of run %d", last)
			}
			return err
		}))
	})
}

func TestTheSettingsChange(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b", "films/c")
		r.archive("films/a")
		picture := func(name, path string) string {
			return fmt.Sprintf(`{"title":%q,"path":%q,"picture":"pictures/%s"}`, name, path, name)
		}
		good := summarytest.Bundle(t, []string{picture("A", "films/a"), picture("B", "films/b")}, summarytest.File{Name: "pictures/A", Content: summarytest.PNG},
			summarytest.File{Name: "pictures/B", Content: summarytest.JPEG}, summarytest.File{Name: "view/index.html", Content: "x"})
		r.exporter.Sends(good)
		r.write()

		// Another address stops a run, and nothing that it says counts.
		r.exporter.Hangs(summarytest.Bundle(t, []string{entry("C", "films/c")})[:1024])
		_, err := r.Update(t.Context(), "films")
		r.must(err)
		time.Sleep(time.Second)
		r.set(collection.ExporterChanges{Address: new("http://other:1")})
		if s, err := r.Summary(t.Context(), "films"); err != nil || s.Running != nil || s.Last.Failure != nil {
			t.Errorf("after another address: %+v, %v", s, err)
		}
		r.want("another address", "A B")
		// Its name is not known yet.
		r.exporter.Gone()
		if result := r.write(); !strings.HasPrefix(result.Failure, "No summary from the exporter at http://other:1: ") {
			t.Errorf("the failure is %s", result.Failure)
		}

		// Another name of the collection stops nothing.
		r.exporter.Hangs(nil)
		_, err = r.Update(t.Context(), "films")
		r.must(err)
		time.Sleep(time.Second)
		c, err := r.collections.Get(t.Context(), "films")
		r.must(err)
		_, err = r.collections.Update(t.Context(), "films", c.Version, collection.Changes{Name: new("My films")})
		r.must(err)
		r.Settle(t.Context(), "films")
		if s, err := r.Summary(t.Context(), "films"); err != nil || s.Running == nil {
			t.Errorf("after another name: %+v, %v", s, err)
		}

		// Without an exporter, what is on tape stays.
		r.set(collection.ExporterChanges{Remove: true})
		r.want("without an exporter", "A*")
		if got, want := r.disk(), []string{"films/1/pictures/" + catalogtest.Hash(summarytest.PNG).String()[:4]}; !slices.Equal(got, want) {
			t.Errorf("on the disk are %q, want %q", got, want)
		}
		if result := r.write(); result.Asked {
			t.Errorf("without an exporter: %+v", result)
		}
		_, err = r.Update(t.Context(), "films")
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict {
			t.Errorf("an update without an exporter: %v", err)
		}
		r.stop()
		r.run()
		r.want("after a start", "A*")
	})
}

// The answer arrives after the setting was stored, and before anybody has called Settle.
func TestTheSettingsChangeInTheLastMoment(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]collection.ExporterChanges{"another address": {Address: new("http://other:1")}, "none": {Remove: true}} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *rig) {
				r.files("films/a", "films/b")
				r.exporter.Says(entry("A", "films/a"))
				r.write()
				r.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) {
					c, err := r.collections.Get(t.Context(), "films")
					if err == nil {
						_, err = r.collections.Update(t.Context(), "films", c.Version, collection.Changes{Exporter: &change})
					}
					if err != nil {
						t.Error(err)
					}
					w.Write(summarytest.Bundle(t, []string{entry("B", "films/b")}))
				})
				if result := r.write(); result.Failure == "" {
					t.Errorf("the job has a new summary: %+v", result)
				}
				r.want("afterwards", "A")
				if r.last().Failure != nil {
					t.Errorf("the new exporter has failed: %+v", r.last().Failure)
				}
			})
		})
	}
}

// A setting that was stored while the service did not run is followed at the start.
func TestARemovalThatWasInterrupted(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b")
		r.archive("films/a")
		r.exporter.Says(entry("A", "films/a"), entry("B", "films/b"))
		r.write()
		r.stop()
		c, err := r.collections.Get(t.Context(), "films")
		r.must(err)
		_, err = r.collections.Update(t.Context(), "films", c.Version, collection.Changes{Exporter: &collection.ExporterChanges{Remove: true}})
		r.must(err)
		r.run()
		r.want("after the start", "A*")
	})
}

// The entry of a file that only a tape has survives, with its picture.
func TestWhatOnlyATapeHas(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a", "films/b")
		r.archive("films/a")
		r.exporter.Sends(summarytest.Bundle(t, []string{`{"title":"A","path":"films/a","picture":"pictures/1"}`, entry("B", "films/b")}, summarytest.File{Name: "pictures/1", Content: summarytest.PNG}))
		r.write()
		r.files("-films/a", "-films/b", "films/c")
		r.exporter.Says(entry("C", "films/c"))
		for n := 2; n < 4; n++ {
			r.write()
			r.want("without it", "A* C")
			if got, want := r.disk(), []string{fmt.Sprintf("films/%d/pictures/%s", n, catalogtest.Hash(summarytest.PNG).String()[:4])}; !slices.Equal(got, want) {
				t.Errorf("on the disk are %q, want %q", got, want)
			}
		}
		if s := r.last(); s.Kept != 1 || s.Entries != 1 || s.Pictures != 1 {
			t.Errorf("the state is %+v", s)
		}
	})
}

func TestItemsWithoutAnEntry(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/series/1", "films/series/2", "films/one", "films/two", "films/twofold")
		for entries, want := range map[string]int64{
			"films/series": 3, "films/series/1": 4, "films": 0, "films/one films/two": 3, "films/one films/two films/series films/twofold": 0, "": 5,
		} {
			var all []string
			for _, path := range strings.Fields(entries) {
				all = append(all, entry("T", path))
			}
			r.exporter.Says(all...)
			if r.write(); r.last().ItemsWithout != want {
				t.Errorf("with entries for %q, %d items have none, want %d", entries, r.last().ItemsWithout, want)
			}
		}
	})
}

func TestTheQuestionWhoItIs(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		for _, address := range []*string{nil, new("http://another:99")} {
			got, err := r.Test(t.Context(), "films", address)
			if err != nil || !got.OK || got.Exporter != "films" || got.Version != "1.2" || got.Detail != "films, version 1.2, has answered." {
				t.Errorf("%v: %+v, %v", address, got, err)
			}
		}
		r.exporter.Gone()
		got, err := r.Test(t.Context(), "films", nil)
		if err != nil || got.OK || got.Detail != "Nothing answers at this port; check the address, and whether the exporter is running." {
			t.Errorf("without an exporter: %+v, %v", got, err)
		}
		for _, address := range []string{"", "films", "ftp://films", "http://me:secret@films"} {
			_, err := r.Test(t.Context(), "films", &address)
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.BadRequest || strings.Contains(f.Message, "secret") {
				t.Errorf("%q: %v", address, err)
			}
		}
		if len(r.exporter.Requests()) != 0 {
			t.Error("a test asks for a bundle")
		}
	})
}

func TestACollectionIsDeletedWhileItsExporterIsAsked(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		r.files("films/a")
		r.exporter.Says(entry("A", "films/a"))
		r.write()
		r.exporter.Hangs(nil)
		_, err := r.Update(t.Context(), "films")
		r.must(err)
		time.Sleep(time.Second)
		r.must(r.collections.Delete(t.Context(), "films"))
		r.Settle(t.Context(), "films")
		synctest.Wait()
		if _, err := os.Stat(filepath.Join(r.folder, "films")); r.exporter.Ended() != 2 || !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%d requests have ended, and the folder is there: %v", r.exporter.Ended(), err)
		}
	})
}

func entryFor(path string) summary.Entry { return summary.Entry{Path: path, Title: path} }

func quiet(string, time.Duration) {}
