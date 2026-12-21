//go:build scale

package scale

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// checkOverview asks for what the first page shows, as every open tab does once in a second
// while a job runs. Collection 1, "media", has a million items that wait.
func checkOverview(t *testing.T, st *store.Store, bus *events.Bus, collections *collection.Collections) {
	t.Helper()
	ctx, log := t.Context(), slog.New(slog.DiscardHandler)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	sim, err := simulator.Open(t.TempDir())
	must(err)
	registry, err := drives.Open(ctx, log, st, bus, sim.Find)
	must(err)
	runs, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); registry.Run(runs) }()
	defer func() { stop(); <-ended }()
	for deadline := time.Now().Add(20 * time.Second); len(registry.List()) == 0 || registry.List()[0].Generation == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("there is no drive")
		}
	}
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain}), app.Versions{})
	tapes, cat := library.New(st, bus, current), catalog.New(st)
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseCollections(collections)
	a.UseLibrary(tapes)

	// ask does everything that the fragments of the page do for one event.
	ask := func() (o app.Overview, took time.Duration) {
		t.Helper()
		started := time.Now()
		o, err1 := a.Overview(ctx)
		_, err2 := a.Collections(ctx)
		_, err3 := a.NotQueued(ctx)
		_, err4 := a.Jobs(ctx, []job.State{job.Queued, job.Waiting, job.Running, job.Paused}, paging.Request{Limit: paging.MaxLimit})
		must(errors.Join(err1, err2, err3, err4))
		return o, time.Since(started)
	}
	// often asks again and again while something else happens, and returns the longest and the
	// sum of all times.
	often := func(times int, change func(i int)) (o app.Overview, longest, sum time.Duration) {
		t.Helper()
		for i := range times {
			change(i)
			var took time.Duration
			o, took = ask()
			longest, sum = max(longest, took), sum+took
		}
		return o, longest, sum
	}

	before, took := ask()
	_, quick, _ := often(20, func(int) {})
	t.Logf("Overview takes %v, and %v at most when it is asked again", took, quick)
	if before.ForWaiting == 0 || took > 10*time.Second || quick > 50*time.Millisecond {
		t.Errorf("it takes %d tapes to write what waits", before.ForWaiting)
	}

	// A job writes, so the tape has more and more files that were not read back.
	var one library.Tape
	must(tapes.Change(ctx, func(tx *library.Tx) error {
		_, err1 := tx.Reserve(1, library.Target{Collection: "media", Copy: 1})
		begun, err2 := tx.Begin(1, tape.Tape{Cartridge: "C1", Generation: 5})
		made, err3 := tx.Formatted(1, tape.VolumeInfo{UUID: "u1", Barcode: begun.Barcode}, tape.Usage{Capacity: 1425e9, Free: 1425e9})
		one = made
		return errors.Join(err1, err2, err3)
	}))
	must(st.WriteTx(ctx, func(q *gen.Queries) error {
		id, err := q.AddJob(ctx, gen.AddJobParams{Kind: collection.WriteJob, Title: "Media", Collection: "media", Tapes: fmt.Sprintf("[%q]", one.ID), Params: "{}", State: "queued", Access: "write"})
		return errors.Join(err, q.UpdateJob(ctx, gen.UpdateJobParams{ID: id, State: "running", StartedAt: new(catalogtest.Now.Unix())}))
	}))
	folder, err := cat.Folder(ctx, 1, "media")
	must(err)
	_, _ = ask() // the plan for the tapes after this one
	const batches, inBatch = 40, 5000
	next := paging.Request{Limit: paging.MaxLimit}
	during, longest, _ := often(batches, func(i int) {
		var entries []catalog.Written
		for len(entries) < inBatch {
			page, err := cat.Files(ctx, folder.ID, next)
			must(err)
			for _, f := range page.Items {
				entries = append(entries, catalog.Written{Partition: "b", Block: int64(i*inBatch + len(entries) + 1), Size: f.Size, Content: &catalog.WrittenContent{
					File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(f.Path),
				}})
			}
			next.Cursor = page.Next
		}
		_, err := cat.RecordWritten(ctx, one.Row, 1, catalogtest.Now, entries)
		must(err)
	})
	t.Logf("while a job writes %d files, it takes %v at most", batches*inBatch, longest)
	// Nothing on the tape counts before it was read back, so it is one that was begun.
	if longest > 100*time.Millisecond || during.Volumes != before.Volumes || during.Begun != before.Begun+1 || during.ForWaiting > before.ForWaiting {
		t.Errorf("%d volumes, %d begun, and %d tapes for what waits", during.Volumes, during.Begun, during.ForWaiting)
	}

	// A scan finds new files meanwhile.
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	_, longest, sum := often(batches, func(i int) {
		path := fmt.Sprintf("media/new%d.mkv", i)
		_, err := cat.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: 1, Found: []catalog.Found{{Path: path, Item: path, Size: 1e9, ModTime: catalogtest.Now}}})
		must(err)
	})
	t.Logf("during a scan, it takes %v at most, and %v for %d times", longest, sum, batches)
	if longest > 10*time.Second || sum > 2*longest+batches*100*time.Millisecond {
		t.Error("the plan is made again for every file that the scan finds")
	}
}
