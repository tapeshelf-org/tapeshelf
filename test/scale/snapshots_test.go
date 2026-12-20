//go:build scale

package scale

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// A collection with 300,000 files in 2,000 folders, and 40 snapshots with 3,000 changed files
// each. The plan of a restore as of any of them is exact, and takes a few seconds at most.
func TestRestoreAsOf(t *testing.T) {
	const files, folders, snapshots, changed, limit = 300_000, 2000, 40, 3000, 5 * time.Second
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, log, root := t.Context(), slog.New(slog.DiscardHandler), t.TempDir()
	st, bus := storetest.New(t), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	cat, tapes := catalog.New(st), library.New(st, bus, current)
	disk := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	collections := collection.New(st, bus, disk)
	jobs.Register(restoring.Name, restoring.New(restoring.Config{
		Log: log, Store: st, Collections: collections, Catalog: cat, Library: tapes, Drives: registry, Folders: disk, Settings: current.Get, StorageDir: root,
	}))
	id, err := cat.AddCollection(ctx, catalog.Collection{Slug: "docs", Name: "Docs", Kind: "snapshot", LabelName: "Docs", CreatedAt: catalogtest.Now})
	must(err)
	var row int64
	must(tapes.Change(ctx, func(tx *library.Tx) error {
		_, err1 := tx.Reserve(1, library.Target{Collection: "docs", Copy: 1})
		begun, err2 := tx.Begin(1, tape.Tape{Cartridge: "C1", Generation: 5})
		one, err3 := tx.Formatted(1, tape.VolumeInfo{UUID: "u1", Barcode: begun.Barcode}, tape.Usage{Capacity: 1425e9, Free: 1425e9})
		row = one.Row
		return errors.Join(err1, err2, err3)
	}))

	// Every path has the number that it gets in the first scan.
	block := int64(0)
	found := func(i, version int) catalog.Found {
		item := fmt.Sprintf("docs/folder %04d", i%folders)
		f := catalog.Found{Path: fmt.Sprintf("%s/%06d.txt", item, i), Item: item, Size: 1000 + int64(version), ModTime: catalogtest.Now.Add(time.Duration(version) * time.Hour)}
		f.SHA256 = catalogtest.Hash(fmt.Sprint(f.Path, version))
		return f
	}
	taken := make([]time.Time, snapshots)
	for n := range snapshots {
		at := catalogtest.Now.Add(time.Duration(n) * 24 * time.Hour)
		taken[n] = at
		scan, err := cat.StartScan(ctx, at)
		must(err)
		var snapshot int64
		// The first scan finds all, and the others only what has changed.
		first, last := 0, files
		if n > 0 {
			first, last = (n-1)*changed, n*changed
		}
		for ; first < last; first += 10_000 {
			batch := catalog.Batch{Scan: scan, Collection: id}
			for i := first; i < min(first+10_000, last); i++ {
				batch.Found = append(batch.Found, found(i, n))
			}
			_, err := cat.RecordScan(ctx, batch)
			must(err)
		}
		must(st.WriteTx(ctx, func(q *gen.Queries) (err error) {
			snapshot, err = catalog.In(ctx, q).Freeze("docs", 1, at)
			return err
		}))
		first = max(0, (n-1)*changed)
		for ; first < last; first += 10_000 {
			var written []catalog.Written
			for i := first; i < min(first+10_000, last); i++ {
				block++
				f := found(i, n)
				written = append(written, catalog.Written{Partition: "b", Block: block, Size: f.Size, Content: &catalog.WrittenContent{File: int64(i) + 1, Size: f.Size, ModTime: f.ModTime, SHA256: *f.SHA256}})
			}
			entries, err := cat.RecordWritten(ctx, row, 1, at, written)
			must(err)
			must(cat.Verified(ctx, entries, at))
			must(st.WriteTx(ctx, func(q *gen.Queries) error { return catalog.In(ctx, q).WrittenForSnapshot(snapshot, written) }))
		}
		must(st.WriteTx(ctx, func(q *gen.Queries) error {
			tx := catalog.In(ctx, q)
			_, err := tx.PutSnapshotOnTape(snapshot, row, 1, n == 0)
			return errors.Join(err, tx.SnapshotDone(snapshot))
		}))
	}

	within := func(what string, do func()) {
		t.Helper()
		took := time.Hour
		// Something else on this computer can hold one up, but not three in a row.
		for try := 0; try < 3 && took > limit; try++ {
			began := time.Now()
			do()
			took = min(took, time.Since(began))
		}
		t.Logf("%-40s %8v", what, took.Round(time.Millisecond))
		if took > limit {
			t.Errorf("%s takes %v, want %v at most", what, took, limit)
		}
	}
	plan := func(at time.Time, path string) *restoring.Plan {
		t.Helper()
		params, err := json.Marshal(map[string]any{"folders": []map[string]any{{"collection": "docs", "path": root + path}}, "as_of": at, "to": root + "/back"})
		must(err)
		d, err := jobs.DryRun(ctx, job.Spec{Kind: restoring.Name, Params: params})
		must(err)
		return d.Details.(*restoring.Plan)
	}
	for _, n := range []int{0, snapshots / 2, snapshots - 1} {
		within(fmt.Sprintf("the plan for snapshot %d", n+1), func() {
			// Each changed file has as many more bytes as the number of its version.
			bytes := int64(files) * 1000
			for v := 1; v <= n; v++ {
				bytes += int64(changed) * int64(v)
			}
			if p := plan(taken[n], "/docs"); p.Files != files || p.Bytes != bytes || p.OnNoTape+p.LeftOut != 0 {
				t.Errorf("snapshot %d has %d files and %d bytes, want %d and %d", n+1, p.Files, p.Bytes, files, bytes)
			}
		})
		within("the plan for one folder", func() {
			if p := plan(taken[n], "/docs/folder 0003"); p.Files != files/folders {
				t.Errorf("the folder has %d files", p.Files)
			}
		})
	}
	// The page shows all snapshots without looking at the files.
	setuptest.Done(t, st, bus) // so there is a next one
	a := app.New(log, st, registry, jobs, app.Versions{})
	a.UseCollections(collections)
	a.UseLibrary(tapes)
	took := time.Hour
	for range 3 {
		began := time.Now()
		all, err := a.Snapshots(ctx, "docs")
		must(err)
		took = min(took, time.Since(began))
		if len(all.Taken) != snapshots || all.Next == nil {
			t.Fatalf("the page has %d snapshots, and the next one is %+v", len(all.Taken), all.Next)
		}
	}
	t.Logf("%-40s %8v", "the page Snapshots", took.Round(time.Microsecond))
	if took > 100*time.Millisecond {
		t.Errorf("the page takes %v", took)
	}
	// The list that the job makes, page by page. A page must not take longer near the end.
	selection := collection.Selection{Folders: []collection.SelectedFolder{{Collection: "docs", Path: root + "/docs"}}}
	snapshot, err := collections.SnapshotAt(ctx, selection, taken[snapshots/2])
	must(err)
	selection.Snapshot = snapshot.ID
	listed, longest, began := 0, time.Duration(0), time.Now()
	for at := (collection.SelectionCursor{}); !at.Done; {
		page := time.Now()
		some, next, _, err := collections.Chosen(ctx, selection, at, 500)
		must(err)
		listed, at, longest = listed+len(some), next, max(longest, time.Since(page))
	}
	t.Logf("%-40s %8v, a page %v at most", "the list of files", time.Since(began).Round(time.Millisecond), longest.Round(time.Millisecond))
	if listed != files || longest > time.Second {
		t.Errorf("the list has %d files, want %d, and a page took %v", listed, files, longest)
	}
}
