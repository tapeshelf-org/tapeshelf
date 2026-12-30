package collections

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

type changesApp interface {
	ChangesApp
	sse.App
}

func changesHandler(a changesApp) *ChangesHandler {
	rd, live := parts(a)
	AddScan(live, a, now)
	return NewChanges(rd, live, a, now)
}

func changesPage(t *testing.T, a changesApp, v routes.ChangesView) string {
	t.Helper()
	rec := ask(changesHandler(a).Page, "GET", "/changes", routes.ChangesWith(v), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%+v: status %d", v, rec.Code)
	}
	return dropStream.ReplaceAllString(rec.Body.String(), "")
}

func TestChangesPage(t *testing.T) {
	for name, tt := range map[string]struct {
		scenario fixture.Scenario
		view     routes.ChangesView
	}{
		"changes":       {fixture.Everyday, routes.ChangesView{}}, // the mockup
		"changes-fresh": {fixture.FreshInstall, routes.ChangesView{}},
		"changes-docs":  {fixture.Everyday, routes.ChangesView{Collection: "projects-docs", Path: "/storage/projects"}},
		"changes-none":  {fixture.Everyday, routes.ChangesView{Collection: "ps4"}},
		"changes-wrong": {fixture.Everyday, routes.ChangesView{Collection: "none", Path: "/storage/photos"}},
	} {
		a := &strict{App: fixture.Open(tt.scenario)}
		golden.Check(t, name, templ.Raw(changesPage(t, a, tt.view)))
	}
}

// strict is the sample data that knows its collections, as the real application does.
type strict struct{ *fixture.App }

func (a strict) ChangedFolders(ctx context.Context, f collection.ChangeFilter) (collection.ChangedFolders, error) {
	if f.Collection != "" {
		if _, err := a.Collection(ctx, f.Collection); err != nil {
			return collection.ChangedFolders{}, err
		}
	}
	return a.App.ChangedFolders(ctx, f)
}

func TestChangesFragments(t *testing.T) {
	h := changesHandler(newRecorder())
	c, err := h.numbers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "changes-numbers", c)
	if c, err = h.files(t.Context(), "change=deleted"); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "changes-files", c)
}

// A job that writes several tapes is at the last one that it has.
func TestTheTapeThatAJobIsAt(t *testing.T) {
	c := collection.Collection{ID: "photos"}
	j := job.Job{ID: 7, Kind: collection.WriteJob, Collection: "photos", Tapes: []string{"T001", "T002"}, TapeIndex: 2, TapeCount: 3, State: job.Queued}
	if got, want := (jobspage.Known{Jobs: []job.Job{j}}).GoesOnTape(c), copy.ChangesQueuedFor("T002"); got != want {
		t.Errorf("in the queue: %q, want %q", got, want)
	}
	j.State = job.Running
	d := changesData{
		known: jobspage.Known{All: []collection.Collection{c}, Jobs: []job.Job{j}, Now: now()},
		lists: []paging.Page[collection.ChangedFile]{{Items: []collection.ChangedFile{{Collection: "photos", Path: "/storage/photos/a"}}}},
	}
	if got, want := fmt.Sprintf("%+v", newChangedFiles(d)), copy.ChangesJobOn("Running now", "T002", "7"); !strings.Contains(got, want) {
		t.Errorf("while it writes: %s, want %q", got, want)
	}
}

// The pages of one kind of change follow each other, and the last one leads back.
func TestPagesOfChanges(t *testing.T) {
	a := newRecorder()
	files := func(v routes.ChangesView) ChangedFilesVM {
		t.Helper()
		list, err := a.ChangedFiles(t.Context(), collection.ChangeFilter{Kind: catalog.ChangeKind(v.Change), Collection: v.Collection}, paging.Request{Limit: changesAtOnce, Cursor: v.Cursor})
		if err != nil {
			t.Fatal(err)
		}
		return newChangedFiles(changesData{view: v, known: jobspage.Known{Now: now()}, lists: []paging.Page[collection.ChangedFile]{list}})
	}
	v := routes.ChangesView{Change: "new_or_changed", Collection: "photos"} // 318 files
	first := files(v)
	if first.FirstURL != "" || first.NextURL == "" || first.Shown != "200 files on this page, and there are more" || len(first.More) != 0 {
		t.Errorf("the first page is %+v", first)
	}
	if body := changesPage(t, a, v); !strings.Contains(body, strings.ReplaceAll(first.NextURL, "&", "&amp;")) {
		t.Errorf("the page does not lead to %s", first.NextURL)
	}
	_, cursor, _ := strings.Cut(first.NextURL, "cursor=")
	v.Cursor = strings.ReplaceAll(cursor, "%3D", "=")
	second := files(v)
	if second.NextURL != "" || second.Shown != "118 files" || second.FirstURL != "/changes?change=new_or_changed&collection=photos" {
		t.Errorf("the second page is %+v", second)
	}
}

func TestChangesWithoutTheirData(t *testing.T) {
	a := newRecorder()
	a.broken = errors.New("disk I/O error")
	body := changesPage(t, a, routes.ChangesView{})
	if !strings.Contains(body, `class="error" role="alert"`) || !strings.Contains(body, "By collection") || strings.Contains(body, "I/O") {
		t.Errorf("want a message in place of the files:\n%s", body)
	}
}

// What the other tests here do with the folders of a shelf.

func (s *shelf) must(err error) {
	if err != nil {
		s.t.Helper()
		s.t.Fatal(err)
	}
}

func (s *shelf) write(files ...string) {
	s.t.Helper()
	for _, f := range files {
		name := filepath.Join(s.root, f)
		s.must(os.MkdirAll(filepath.Dir(name), 0o755))
		s.must(os.WriteFile(name, []byte(f), 0o600))
	}
}

// scan waits for a whole scan.
func (s *shelf) scan() {
	s.t.Helper()
	done := s.bus.Subscribe()
	defer done.Close()
	_, err := s.StartScan(s.t.Context(), scan.Options{})
	s.must(err)
	for m := range done.C {
		if _, ok := m.Event.(events.ScanDone); ok {
			return
		}
	}
	s.t.Fatal("the scan has not ended")
}

// tape gives the only collection a tape with all files that wait, as if a job had written
// them now.
func (s *shelf) tape(id string) {
	s.t.Helper()
	ctx, files := s.t.Context(), catalog.New(s.store)
	tape := catalogtest.Tape(s.t, s.store, 1) // the first collection has the number 1
	waiting := catalogtest.All(s.t, 100, func(p paging.Request) (paging.Page[collection.ChangedFile], error) {
		return s.ChangedFiles(ctx, collection.ChangeFilter{Kind: catalog.NewOrChanged, Collection: id}, p)
	})
	var written []catalog.Written
	for i, f := range waiting {
		content, err := os.ReadFile(f.Path)
		s.must(err)
		written = append(written, catalog.Written{Partition: "b", Block: int64(i + 1), Size: f.Size, Content: &catalog.WrittenContent{
			File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256(content),
		}})
	}
	ids, err := files.RecordWritten(ctx, tape, 1, time.Now(), written)
	s.must(err)
	s.must(files.Verified(ctx, ids, time.Now()))
	catalogtest.WrittenAt(s.t, s.store, tape, time.Now())
}

// TestChangesWithTheRealApplication goes through what happens to files of a NAS: they are
// new, then on tape, and then some are changed, moved and deleted.
func TestChangesWithTheRealApplication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // what counts is which scan ended in an earlier second than a tape
		s := newShelf(t, "games", "other")
		page := func(v routes.ChangesView, wants ...string) {
			t.Helper()
			body := changesPage(t, s, v)
			for _, want := range wants {
				if !strings.Contains(body, want) {
					t.Errorf("%+v: %q is not in\n%s", v, want, body)
				}
			}
		}
		page(routes.ChangesView{}, "There is no collection yet", "no scan has gone to its end yet", "The scans have found nothing")

		name, kind := "Games", collection.Archive
		_, err := s.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: s.root + "/games", IncludeSubfolders: true}})
		s.must(err)
		for i := range 12 {
			s.write(fmt.Sprintf("games/ps5/many/%02d", i))
		}
		s.write("games/ps4/moves", "games/ps4/changes", "games/ps4/goes", "games/ps4/stays", "other/x")
		s.scan()
		page(routes.ChangesView{},
			"16 files", `<a href="/changes?collection=games">Games</a>`, "waits for 50 GB", "New · 12 files", s.root+"/games/ps5/many/",
			"New · 4 files", "not yet · waits for 50 GB", "nothing since the last tapes", "1 folder")

		time.Sleep(time.Minute)
		s.tape("games")
		time.Sleep(time.Minute)
		page(routes.ChangesView{}, "everything is on tape", "nothing since the last tapes", "The scans have found nothing")

		s.must(os.Rename(s.root+"/games/ps4/moves", s.root+"/games/ps5/moved"))
		s.must(os.Remove(s.root + "/games/ps4/goes"))
		s.must(os.WriteFile(s.root+"/games/ps4/changes", []byte("something longer"), 0o600))
		s.scan()
		page(routes.ChangesView{},
			"still on tape, restore any time", "Changed · v2", "v1 on T001 · ", "Moved", "now "+s.root+"/games/ps5/moved · already on T001 · catalog only",
			"Deleted from NAS", "still on T001", routes.Restore())
		page(routes.ChangesView{Change: "deleted"}, s.root+"/games/ps4/goes", "1 file<")
		page(routes.ChangesView{Collection: "games", Path: s.root + "/games/ps4"}, "One folder up", "changes")
		page(routes.ChangesView{Path: s.root + "/games/ps5/many"}, "Nothing has changed here since the last tape.")

		// What somebody has typed wrong stays in the filter, with the reason.
		page(routes.ChangesView{Path: "/elsewhere"}, `value="/elsewhere"`, "must be a folder in "+s.root)
		page(routes.ChangesView{Collection: "none"}, "There is no collection none.")
		page(routes.ChangesView{Change: "none"}, `role="alert"`)
		page(routes.ChangesView{Change: "deleted", Cursor: "none"}, `role="alert"`)
	})
}
