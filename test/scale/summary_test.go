//go:build scale

package scale

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
)

// An exporter describes 50,000 of the 200,000 items of a collection with a million files, and
// then it does so again with other words. Nobody who writes waits long for it, and the catalog
// on a tape grows by no more than the plan of a tape allows for.
func TestSummaryOfManyItems(t *testing.T) {
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	const files, perItem, entries, atOnce = 1_000_000, 5, 50_000, 10_000
	ctx, log, st, bus, root, data := t.Context(), slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New(), t.TempDir(), t.TempDir()
	must(os.MkdirAll(filepath.Join(root, "media"), 0o755))
	collections, cat := collection.New(st, bus, storage.New(storage.Config{Root: root, Log: log, Bus: bus})), catalog.New(st)
	exporter := summarytest.Start(t)
	name, kind, address := "Media", collection.Archive, "http://films:8080"
	_, err := collections.Create(ctx, collection.Changes{Name: &name, Kind: &kind, Exporter: &collection.ExporterChanges{Address: &address}},
		[]collection.NewFolder{{Path: root + "/media", IncludeSubfolders: true}})
	must(err)
	item := func(i int) string { return fmt.Sprintf("media/%03d/%06d", i%200, i) }
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	for first := 0; first < files; first += atOnce {
		batch := catalog.Batch{Scan: scan, Collection: 1}
		for i := first; i < first+atOnce; i++ {
			batch.Found = append(batch.Found, catalog.Found{Path: fmt.Sprintf("%s/%d.bin", item(i/perItem), i%perItem), Item: item(i / perItem), Size: 1_000_000, ModTime: catalogtest.Now})
		}
		_, err := cat.RecordScan(ctx, batch)
		must(err)
	}
	must(cat.FinishScan(ctx, scan, catalogtest.Now, []int64{1}))

	service := describing.New(describing.Config{
		Log: log, Collections: collections, Catalog: cat, Bus: bus, Folder: filepath.Join(data, "summaries"), Dial: exporter.Dial,
		Free: func(string) (int64, error) { return 1e12, nil }, Size: st.Size,
	})
	running, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); service.Run(running) }()
	defer func() { stop(); <-ended }()

	// copied returns the size of the copy of the catalog for a tape, and how much of it is
	// written there.
	copied := func() (size, compressed int64) {
		path := filepath.Join(data, "copy.db")
		must(st.CopyForTape(ctx, path))
		file, err := os.Open(path)
		must(err)
		defer file.Close()
		var written counter
		to, err := zstd.NewWriter(&written)
		must(err)
		size, err = io.Copy(to, file)
		must(err)
		must(to.Close())
		must(os.Remove(path))
		return size, int64(written)
	}
	size, compressed := copied()
	for _, run := range []string{"first", "second"} {
		lines := make([]string, entries)
		for i := range lines {
			// The words differ, as those of real descriptions do, and there are 1,000 bytes of them.
			var words string
			for n := 0; len(words) < 1000; n++ {
				words += fmt.Sprintf("%x ", uint64(i*1000+n+len(run))*0x9e3779b97f4a7c15)
			}
			lines[i] = fmt.Sprintf(`{"path":%q,"title":"Title %d","year":1990,"group":"Group %d","edition":"Europe","description":%q,"facts":{"Studio":"Number %d"}}`, item(i*4), i, i/3, words, i%977)
		}
		exporter.Says(lines...)
		waits := watch(context.WithoutCancel(ctx), st)
		started := time.Now()
		result, err := service.ForWrite(ctx, "media", 0, func(string, time.Duration) {})
		took, wait := time.Since(started), waits()
		must(err)
		if result.Failure != "" || result.Summary.Entries != entries || result.Summary.Things != (entries+2)/3 || result.Summary.ItemsWithout != files/perItem-entries {
			t.Fatalf("the %s run: %q, %+v", run, result.Failure, result.Summary)
		}
		t.Logf("the %s run took %v, and another writer waited for %v at most", run, took, wait)
		if took > time.Minute || wait > time.Second {
			t.Errorf("the %s run takes too long", run)
		}
	}
	var texts int64
	must(st.ReadTx(ctx, func(q *gen.Queries) (err error) { texts, err = catalog.In(ctx, q).SummaryTexts(); return err }))
	larger, more := copied()
	t.Logf("the copy of the catalog for a tape has grown from %d to %d MB, and compressed from %d to %d MB. The plan counts %d MB for it",
		size/1e6, larger/1e6, compressed/1e6, more/1e6, texts/1e6)
	if more-compressed > texts {
		t.Errorf("the copy on a tape grows by %d bytes, and the plan counts %d", more-compressed, texts)
	}

	// A fifth of the files is on eight tapes. The last tape has only files that nobody describes.
	const tapes, onEach = 8, 25_000
	last, err := cat.Summary(ctx, 1)
	must(err)
	var rows []int64
	for range tapes + 1 {
		rows = append(rows, catalogtest.Tape(t, st, 1))
	}
	write := func(tape int64, numbers []int) {
		for some := range slices.Chunk(numbers, 5000) {
			var written []catalog.Written
			must(st.ReadTx(ctx, func(q *gen.Queries) error {
				for _, i := range some {
					path := fmt.Sprintf("%s/%d.bin", item(i/perItem), i%perItem)
					f, err := catalog.In(ctx, q).FileAt(1, path)
					if err != nil {
						return err
					}
					written = append(written, catalog.Written{Partition: "b", Block: int64(i), Size: f.Size,
						Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Hash(path)}})
				}
				return nil
			}))
			ids, err := cat.RecordWritten(ctx, tape, 1, catalogtest.Now, written)
			must(err)
			must(cat.Verified(ctx, ids, catalogtest.Now))
		}
	}
	for n := range tapes {
		numbers := make([]int, onEach)
		for i := range numbers {
			numbers[i] = n*onEach + i
		}
		write(rows[n], numbers)
	}
	write(rows[tapes], []int{files - 1, files - 2, files - 3})

	// A job goes through the entries three times for the summary of its tape, and the page of one
	// tape does so too. Most time goes into those of which the tape has nothing.
	timed := func(what string, atMost time.Duration, do func() error) {
		t.Helper()
		started := time.Now()
		err := do()
		took := time.Since(started)
		must(err)
		t.Logf("%s took %v", what, took)
		if took > atMost {
			t.Errorf("%s takes too long", what)
		}
	}
	const onOne = onEach / perItem / 4
	timed("finding the entries of one tape", time.Minute, func() error {
		found, err := cat.SummaryEntriesOnTape(ctx, 1, last.Run, rows[2], "", entries)
		if len(found) != onOne {
			t.Errorf("a tape has %d entries, want %d", len(found), onOne)
		}
		return err
	})
	timed("counting the entries of all tapes", time.Minute, func() error {
		counts, err := cat.CountSummaryEntries(ctx, 1, last.Run)
		for n, row := range rows {
			if want := int64(onOne); n < tapes && counts[row] != want || n == tapes && counts[row] != 0 {
				t.Errorf("the tape %d has %d entries", n, counts[row])
			}
		}
		return err
	})
	// What a page with a link asks must never be felt.
	timed("asking whether a tape has an entry", 200*time.Millisecond, func() error {
		has, err := cat.HasSummaryEntry(ctx, 1, last.Run, rows[tapes-1])
		if !has {
			t.Error("the quick answer does not find an entry")
		}
		return err
	})
	timed("asking a tape without an entry", 200*time.Millisecond, func() error {
		has, err := cat.HasSummaryEntry(ctx, 1, last.Run, rows[tapes])
		if has {
			t.Error("a tape without an entry has one")
		}
		return err
	})
	timed("asking whether the counts still hold", 200*time.Millisecond, func() error {
		_, err := cat.SummaryState(ctx, 1)
		return err
	})
}

// counter counts what is written to it.
type counter int64

func (c *counter) Write(p []byte) (int, error) { *c += counter(len(p)); return len(p), nil }
