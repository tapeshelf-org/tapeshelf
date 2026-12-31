//go:build scale

package scale

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
)

// checkOlderCopies measures the pages that compare the files of older copies with those of the newer
// tapes. Every second copy whose first one counts becomes an older one, and gets a file that the newer tape
// lacks, as after a recovery of the catalog. The first answer may take some seconds, because it looks at
// every file of these tapes. Until something changes there, every page must be as fast as without them.
func checkOlderCopies(t *testing.T, st *store.Store) {
	t.Helper()
	const first, limit = 10 * time.Second, 100 * time.Millisecond // the second one as in TestCatalogOfFiveMillionFiles
	ctx, log, bus, cat := t.Context(), slog.New(slog.DiscardHandler), events.New(), catalog.New(st)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	rows, err := st.Read().ListTapes(ctx)
	must(err)
	// more gives an older copy another version of its first file.
	versions := 0
	more := func(row gen.Tape) {
		t.Helper()
		page := catalogtest.Read(t, st, func(tx catalog.Tx) (paging.Page[catalog.TapeEntry], error) {
			return tx.TapeEntries(row.ID, "", paging.Request{Limit: 1})
		})
		f := page.Items[0].File
		versions++
		ids, err := cat.RecordWritten(ctx, row.ID, 1, catalogtest.Now, []catalog.Written{{Partition: "b", Block: int64(1<<40 + versions), Size: f.Size, Content: &catalog.WrittenContent{
			File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(fmt.Sprint(f.Path, " on an older copy ", versions)),
		}}})
		must(errors.Join(err, cat.Verified(ctx, ids, catalogtest.Now)))
	}
	firsts, older, last := map[int64]int64{}, 0, 0
	at := catalogtest.Now.Unix()
	for i, row := range rows { // every first copy comes before the second ones
		if row.Condition != "ok" || row.Copy > 1 && firsts[*row.VolumeID] == 0 {
			continue
		}
		set := gen.SetTapeParams{ID: row.ID, Copy: row.Copy, UsedBytes: 9e11, CapacityBytes: 1e12, Place: "home", WrittenAt: &at, FullAt: &at, Condition: "ok", Version: 1}
		if row.Copy == 1 {
			firsts[*row.VolumeID] = row.ID
		} else {
			more(row)
			last = i
			older++
			set.PartOf = new(firsts[*row.VolumeID])
		}
		must(st.WriteTx(ctx, func(q *gen.Queries) error { return q.SetTape(ctx, set) }))
	}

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
	a.UseCatalog(cat, nil)
	folders := storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus})
	a.UseStorage(folders, nil)
	a.UseCollections(collection.New(st, bus, folders))
	pages := accesstest.As(accesstest.Owner, web.Routes(log, a, bus, nil))
	get := func(path string) func() {
		return func() {
			rec := httptest.NewRecorder()
			pages.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d: %.2000s", path, rec.Code, rec.Body)
			}
		}
	}
	exposed := func() library.Exposure {
		e, err := lib.Exposure(ctx)
		must(err)
		return e
	}
	timed := func(what string, limit time.Duration, do func()) {
		t.Helper()
		took := time.Hour
		for try := 0; try < 3 && took > limit; try++ {
			began := time.Now()
			do()
			took = min(took, time.Since(began))
		}
		t.Logf("with %d older copies, %s takes %v (limit %v)", older, what, took.Round(100*time.Microsecond), limit)
		if took > limit {
			t.Errorf("%s takes %v, want %v at most", what, took, limit)
		}
	}
	timed("what only they have, for the first time,", first, func() {
		sums, err := lib.OnOlder(ctx)
		must(err)
		if older < 2 || len(sums) != older {
			t.Errorf("beside %d tapes is something, want %d: %v", len(sums), older, sums)
		}
	})
	timed("the migration page", limit, get("/migration?generation=7"))
	timed("Overview", limit, func() {
		_, err := a.Overview(ctx)
		must(err)
	})
	timed("Tapes", limit, get("/tapes"))
	timed("Places & trips", limit, get("/trips"))

	// A lost tape does not count from then on, and nobody has to look at the others again for that.
	before := exposed()
	_, err = lib.Mark(ctx, fmt.Sprintf("%s%0*d", rows[last].Prefix, rows[last].Digits, rows[last].Number), library.Lost)
	must(err)
	timed("what has every copy in one place, without one of them,", limit, func() {
		if after := exposed(); after.Volumes != before.Volumes || after.Bytes >= before.Bytes || after.Of.Bytes-before.Of.Bytes != after.Bytes-before.Bytes {
			t.Errorf("%+v is at risk, and %+v before", after, before)
		}
	})
	timed("the migration page after that", limit, get("/migration?generation=7"))
}
