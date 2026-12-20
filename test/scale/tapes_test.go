//go:build scale

package scale

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/copying"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
)

// The pages about tapes with 200 tapes and half a million files. Their fragments load again after
// every event, so they must not look at the files: two million took as long.
func TestPagesOfManyTapes(t *testing.T) {
	const files, tapes, limit = 500_000, 200, 250 * time.Millisecond
	ctx, log, st, bus := t.Context(), slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	made := catalogtest.Fill(t, st, files)
	for range tapes - len(made.Tapes) {
		catalogtest.Tape(t, st, made.Collection)
	}
	// All of them are full, so nearly every volume lacks its second copy.
	must(st.WriteTx(ctx, func(q *gen.Queries) error {
		for tape := range int64(tapes) {
			at := new(catalogtest.Now.Unix())
			if err := q.SetTape(ctx, gen.SetTapeParams{ID: tape + 1, Copy: 1, UsedBytes: 9e11, CapacityBytes: 1e12, Place: "home", WrittenAt: at, FullAt: at, Condition: "ok", Version: 1}); err != nil {
				return err
			}
		}
		return nil
	}))
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry}), app.Versions{})
	lib := library.New(st, bus, current)
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseSettings(current)
	a.UseLibrary(lib)
	a.UseCatalog(catalog.New(st), nil)
	folders := storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus})
	a.UseStorage(folders, nil)
	a.UseCollections(collection.New(st, bus, folders))
	a.UseCopies(copying.New(relay.Config{Log: log, Store: st, Catalog: catalog.New(st), Library: lib, Drives: registry, Free: func(string) (int64, error) { return 1e15, nil }}))
	_, err = lib.AddPlace(ctx, library.PlaceChanges{Name: new("Family house")})
	must(err)
	c, err := a.Collection(ctx, "all")
	must(err)
	_, err = a.UpdateCollection(ctx, "all", c.Version, collection.Changes{Copies: new(2)})
	must(err)

	routes := web.Routes(log, a, bus, nil)
	pages := accesstest.As(accesstest.Owner, routes)
	for path, says := range map[string]string{
		"/tapes":              "1/2",
		"/tapes?tape=T001":    "files, with sha256",
		"/frag/tapes-list":    ">T200<",
		"/frag/trips-next":    "trips-next",
		"/tapes/T001/copy":    "tapes-copy-plan-T001",
		"/frag/trips-history": "trips-history",
	} {
		var first, quickest time.Duration
		for try := range 5 {
			began := time.Now()
			rec := httptest.NewRecorder()
			pages.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			took := time.Since(began)
			if try == 0 {
				first, quickest = took, took
			}
			quickest = min(quickest, took)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), says) {
				t.Fatalf("%s: %d without %q: %.2000s", path, rec.Code, says, rec.Body)
			}
		}
		t.Logf("%-22s %v, and %v at best when it is asked again", path, first.Round(100*time.Microsecond), quickest.Round(100*time.Microsecond))
		if quickest > limit {
			t.Errorf("%s takes %v, want %v at most", path, quickest, limit)
		}
	}
	began := time.Now()
	all, err := a.TapeContents(ctx)
	must(err)
	t.Logf("TapeContents takes %v", time.Since(began).Round(100*time.Microsecond))
	if len(all) != tapes || all["T001"].Files < files/20 {
		t.Errorf("%d tapes, and T001 has %+v", len(all), all["T001"])
	}

	// The page about the loss of a tape looks for every file on it, here for all of them. It loads
	// after the page, so it may take longer than the others.
	last := fmt.Sprintf("T%03d", len(made.Tapes))
	lost := func(when, says string, limit time.Duration) {
		t.Helper()
		began, rec := time.Now(), httptest.NewRecorder()
		pages.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/frag/recovery-lost-"+last, nil))
		took := time.Since(began)
		t.Logf("what the loss of %s means takes %v, %s", last, took.Round(time.Millisecond), when)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), says) {
			t.Fatalf("%s: %d without %q: %.2000s", when, rec.Code, says, rec.Body)
		}
		if took > limit {
			t.Errorf("%s, it takes %v, want %v at most", when, took, limit)
		}
	}
	lost("with everything on the NAS", "On your NAS: 500,000 files.", 2*time.Second)
	scan, err := catalog.New(st).StartScan(ctx, catalogtest.Now)
	must(err)
	for first := int64(1); first <= files; first += 10_000 {
		var gone []int64
		for id := first; id < first+10_000; id++ {
			gone = append(gone, id)
		}
		_, err := catalog.New(st).RecordScan(ctx, catalog.Batch{Scan: scan, Collection: made.Collection, Gone: gone})
		must(err)
	}
	lost("with everything on other tapes", "On another tape: 500,000 files.", 10*time.Second)
	for tape := range made.Tapes[1:] {
		_, err := a.MarkTape(ctx, fmt.Sprintf("T%03d", tape+1), library.Destroyed, 0)
		must(err)
	}
	lost("with everything nowhere else", "Nothing else has what is on "+last, 15*time.Second)
}
