//go:build scale

package scale

import (
	"errors"
	"flag"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// household can make the catalog smaller, to try something: go test -tags scale -run
// TestCatalogOfFiveMillionFiles ./test/scale -args -files 100000
var household = flag.Int("files", 5_000_000, "the number of files in TestCatalogOfFiveMillionFiles")

// The catalog of a household with five million files, the size that it is made for
// (docs/performance.md has the results). Whoever browses or searches it must not wait, so no
// request may take longer than 100 ms. The copy for a tape is made in 5 minutes at most, and
// the catalog takes 400 bytes for each file at most.
// Not parallel: measures query latency and throughput on this computer.
func TestCatalogOfFiveMillionFiles(t *testing.T) {
	const limit, exportLimit, bytesPerFile = 100 * time.Millisecond, 5 * time.Minute, 400
	files := *household
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, dir, root := t.Context(), t.TempDir(), t.TempDir()
	st, err := store.Open(ctx, dir)
	must(err)
	defer func() { st.Close() }()
	started := time.Now()
	h := catalogtest.FillHousehold(t, st, files)
	t.Logf("filling the catalog took %v", time.Since(started).Round(time.Second))
	t.Logf("first scan: %v, %.0f files/s, the last tenth %.0f files/s; longest transaction %v", h.Scanning.Round(time.Second),
		float64(h.Files)/h.Scanning.Seconds(), float64(h.Files/10)/h.LastTenth.Seconds(), h.LongestScan.Round(time.Millisecond))
	t.Logf("written %v (%.0f files/s, longest transaction %v), verified %v, second copies %v", h.Writing.Round(time.Second),
		float64(h.Files)/h.Writing.Seconds(), h.LongestWrite.Round(time.Millisecond), h.Verifying.Round(time.Second), h.Copying.Round(time.Second))
	t.Logf("second scan: %d changed and %d new files in %v (%.0f/s), %d deleted in %v (%.0f/s), %d renamed in %v (%.0f/s)",
		h.Changed, h.Added, h.Changing.Round(time.Millisecond), float64(h.Changed+h.Added)/h.Changing.Seconds(),
		h.Gone, h.Deleting.Round(time.Millisecond), float64(h.Gone)/h.Deleting.Seconds(),
		h.Moved, h.Moving.Round(time.Millisecond), float64(h.Moved)/h.Moving.Seconds())

	// timed runs a request. One that takes too long runs twice more, because something else on
	// this computer can hold one up, but not three in a row. It returns the shortest time.
	var slow []string
	timed := func(what string, request func() error) time.Duration {
		t.Helper()
		took := time.Hour
		for try := 0; try < 3 && took > limit; try++ {
			began := time.Now()
			must(request())
			took = min(took, time.Since(began))
		}
		if took > limit {
			slow = append(slow, fmt.Sprintf("%s takes %v", what, took))
		}
		return took
	}
	// ask goes through a list until it has found something, as somebody who presses "Show
	// next". Every request counts by itself.
	ask := func(what string, pages int, request func(catalog.Tx, paging.Request) (found int, next string, err error)) {
		t.Helper()
		var longest time.Duration
		page, requests, found := paging.Request{Limit: 100}, 0, 0
		for ; requests < pages; requests++ {
			n, next := 0, page
			longest = max(longest, timed(what, func() error {
				return st.ReadTx(ctx, func(q *gen.Queries) (err error) {
					n, next.Cursor, err = request(catalog.In(ctx, q), page)
					return err
				})
			}))
			page = next
			if found += n; page.Cursor == "" {
				requests++
				break
			}
		}
		t.Logf("%-55s %6d found, %3d requests, %v at most", what, found, requests, longest.Round(10*time.Microsecond))
	}

	// Folders with what is in them and the counts of each, as the page Files shows them.
	list := func(what string, collection int64, folder string, listing catalog.Listing, pages int) {
		t.Helper()
		ask(what, pages, func(tx catalog.Tx, page paging.Request) (int, string, error) {
			found, err := tx.List(collection, folder, listing, page)
			return len(found.Items), found.Next, err
		})
	}
	games, photos, projects, docs := h.Collections["games"], h.Collections["photos"], h.Collections["projects"], h.Collections["docs"]
	list("the folders of games/retro/psx", games, "games/retro/psx", catalog.Listing{}, 20)
	list("the folders of games/retro/psx on the first tape", games, "games/retro/psx", catalog.Listing{Tape: h.Tapes["games"][0]}, 20)
	list("what is deleted in games/retro", games, "games/retro", catalog.Listing{Filter: catalog.DeletedFiles}, 20)
	list("what is only on tape in projects", projects, "projects", catalog.Listing{Filter: catalog.OnlyOnTape}, 20)
	list("the folders of photos", photos, "photos", catalog.Listing{OnlyFolders: true}, 20)
	list("the folders of docs/2001", docs, "docs/2001", catalog.Listing{}, 20)

	// Where is this file: the first version of every 5,000th file, and a hash that is not there.
	var lookups []time.Duration
	for i, f := range enumerate(catalogtest.Files(files)) {
		if i%5000 != 1234 {
			continue
		}
		collection := h.Collections[strings.SplitN(f.Path, "/", 2)[0]]
		hash := catalogtest.Hash(f.Path)
		lookups = append(lookups, timed("where is "+f.Path, func() error {
			found, err := catalog.New(st).FindSHA256(ctx, collection, *hash, paging.Request{Limit: 100})
			if err == nil && len(found.Items) == 0 {
				err = fmt.Errorf("%s is not found by its hash", f.Path)
			}
			return err
		}))
	}
	nothing := catalogtest.Hash("there is nothing like this")
	lookups = append(lookups, timed("where is something that no file has", func() error {
		_, err := catalog.New(st).FindSHA256(ctx, games, *nothing, paging.Request{Limit: 100})
		return err
	}))
	slices.Sort(lookups)
	t.Logf("%-55s %6d hashes, %v at most, %v in the middle", "where is this SHA-256", len(lookups), lookups[len(lookups)-1].Round(10*time.Microsecond), lookups[len(lookups)/2].Round(10*time.Microsecond))

	// The files of a tape in the order of their places there, page by page and all of them.
	for _, tape := range []int64{h.Tapes["games"][0], h.Copies[h.Tapes["photos"][0]], h.Tapes["projects"][len(h.Tapes["projects"])-1]} {
		ask(fmt.Sprintf("tape %d in the order of its places", tape), 20, func(tx catalog.Tx, page paging.Request) (int, string, error) {
			found, err := tx.TapeEntries(tape, "", page)
			return len(found.Items), found.Next, err
		})
	}
	tape, paths := h.Tapes["games"][0], 0
	started = time.Now()
	must(catalog.New(st).TapePaths(ctx, tape, func(catalog.TapePath) error { paths++; return nil }))
	t.Logf("all %d paths of tape %d, for its manifest, took %v", paths, tape, time.Since(started).Round(time.Millisecond))

	search := func(text string, collection int64, pages int) {
		t.Helper()
		ask("search for "+text, pages, func(tx catalog.Tx, page paging.Request) (int, string, error) {
			found, err := tx.Search(catalog.Search{Text: text, Collection: collection, Gone: true}, page)
			return len(found.Items), found.Next, err
		})
	}
	for _, text := range []string{
		"castlevania",                  // in many names
		"games",                        // in every path of a half
		"photos/2019/07 0144",          // one folder that does not exist, or a few files
		"DSC_0144.nef",                 // one in each folder
		"Zaświadczenie paszport umowa", // in any order, with accents
		"suikoden vagrant klonoa 12",
		"zaswiadczenie-zaswiadczenie-zaswiadczenie-44.pdf",
		"there is nothing like this",
		"(2) screenshots", "new-1.txt", // renamed and new
		"ra", "ra in", "zq", "qu", "q", "x", "5", "ń", "~", "写真",
		"d.ts 16 stream", "nef pdf", "e i a",
	} {
		search(text, 0, 20)
	}
	search("castlevania", games, 20)
	search("utils", docs, 20) // in no path of the collection

	// The pages Files, Find and restore and What changed, with what they add to the catalog.
	log, bus := slog.New(slog.DiscardHandler), events.New()
	collections := collection.New(st, bus, storage.New(storage.Config{Root: root, Log: log, Bus: bus}))
	entries := func(what, slug, folder string, status catalog.Filter) {
		t.Helper()
		ask(what, 20, func(_ catalog.Tx, page paging.Request) (int, string, error) {
			found, err := collections.Files(ctx, slug, collection.FolderFilter{Folder: root + "/" + folder, Status: status}, page)
			return len(found.Items), found.Next, err
		})
	}
	entries("Files: games/retro/psx", "games", "games/retro/psx", catalog.AllFiles)
	entries("Files: what is deleted in games/retro", "games", "games/retro", catalog.DeletedFiles)
	entries("Files: what is only on tape in photos", "photos", "photos", catalog.OnlyOnTape)
	ask("Find and restore: castlevania 12", 20, func(_ catalog.Tx, page paging.Request) (int, string, error) {
		found, err := collections.Search(ctx, collection.Search{Text: "castlevania 12", Gone: true}, page)
		return len(found.Items), found.Next, err
	})
	ask("Find and restore: dsc_01 in photos/2010", 20, func(_ catalog.Tx, page paging.Request) (int, string, error) {
		found, err := collections.Search(ctx, collection.Search{Text: "dsc_01", Collection: "photos", Folder: root + "/photos/2010"}, page)
		return len(found.Items), found.Next, err
	})
	// 100 entries: files of every collection, items and folders.
	var selection collection.Selection
	for i := range 80 {
		selection.Files = append(selection.Files, collection.SelectedFile{ID: int64(1 + i*(files/80))})
	}
	for i := range 10 {
		selection.Items = append(selection.Items, int64(1+i*50))
	}
	for _, folder := range []string{"games/retro/psx", "games/retro/nes", "photos/2010", "photos/2011", "projects", "docs/2001", "docs/2002", "docs/2003", "docs/2004", "games/retro/n64"} {
		slug, _, _ := strings.Cut(folder, "/")
		selection.Folders = append(selection.Folders, collection.SelectedFolder{Collection: slug, Path: root + "/" + folder})
	}
	var selected collection.Selected
	took := timed("100 selected entries", func() (err error) {
		selected, err = collections.Selected(ctx, selection, nil)
		return err
	})
	t.Logf("%-55s %6d files on %d tapes, %v", "Find and restore: 100 selected entries", selected.Files, len(selected.Tapes), took.Round(10*time.Microsecond))
	took = timed("What changed", func() error {
		_, err := collections.Changes(ctx)
		return err
	})
	t.Logf("%-55s %v", "What changed: the sums", took.Round(10*time.Microsecond))
	for _, kind := range catalog.ChangeKinds {
		for _, folder := range []string{"", root + "/games/retro/psx"} {
			ask(fmt.Sprintf("What changed: %s in %q", kind, strings.TrimPrefix(folder, root)), 20, func(_ catalog.Tx, page paging.Request) (int, string, error) {
				found, err := collections.ChangedFiles(ctx, collection.ChangeFilter{Kind: kind, Folder: folder}, page)
				return len(found.Items), found.Next, err
			})
		}
	}
	if len(slow) > 0 {
		t.Errorf("%d requests take longer than %v:\n%s", len(slow), limit, strings.Join(slow, "\n"))
	}

	// The copy of the catalog for a tape, while somebody else writes.
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + dir})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: dir, Settings: current.Get})
	must(err)
	exported, err := os.Create(filepath.Join(t.TempDir(), "catalog.db.zst"))
	must(err)
	waits := watch(ctx, st)
	started = time.Now()
	must(backups.Export(ctx, exported))
	took, wait := time.Since(started), waits()
	info, err := exported.Stat()
	must(errors.Join(err, exported.Close(), os.Remove(exported.Name())))
	t.Logf("the copy for a tape took %v and has %.0f MB, and another writer waited for %v at most", took.Round(100*time.Millisecond), float64(info.Size())/1e6, wait.Round(time.Millisecond))
	if took > exportLimit || wait > time.Second {
		t.Errorf("the copy for a tape takes %v, and another writer waits for %v; want %v and a second at most", took, wait, exportLimit)
	}

	// The size, with the search index.
	must(st.Close())
	var total, index int64
	for name, size := range storetest.Sizes(t, dir) {
		if total += size; strings.HasPrefix(name, "search_") {
			index += size
		}
	}
	t.Logf("%.0f MB, %.1f bytes for each file, of which the search has %.1f", float64(total)/1e6, float64(total)/float64(files), float64(index)/float64(files))
	if total > int64(bytesPerFile*files) {
		t.Errorf("the catalog has %.1f bytes for each file, want %d at most", float64(total)/float64(files), bytesPerFile)
	}
	if index > int64(15*files) {
		t.Errorf("the index for the search has %d bytes", index)
	}

	// An older catalog without the index can be searched too, and gets one.
	storetest.WithoutSearchIndex(t, dir)
	st, err = store.Open(ctx, dir)
	must(err)
	search("castlevania", 0, 20)
	waits = watch(ctx, st)
	started = time.Now()
	must(catalog.New(st).IndexFiles(ctx))
	took, wait = time.Since(started), waits()
	t.Logf("making the whole index took %v, and another writer waited for %v at most", took.Round(time.Millisecond), wait.Round(time.Millisecond))
	if wait > time.Second {
		t.Error("that is too long")
	}
	search("there is nothing like this", 0, 1)

	// An older catalog gets the sums of what tapes have under another path. The migration
	// comes to the same sums as the triggers.
	must(st.Close())
	const sums = "SELECT dir_id, tape_id, files, bytes FROM dir_moved_tapes ORDER BY 1, 2"
	before := storetest.Query(t, dir, sums)
	storetest.WithoutMovedTapes(t, dir)
	started = time.Now()
	st, err = store.Open(ctx, dir)
	must(err)
	t.Logf("the migration add_moved_tapes took %v, for %d sums", time.Since(started).Round(time.Millisecond), len(before))
	must(st.Close())
	if after := storetest.Query(t, dir, sums); !slices.Equal(before, after) {
		t.Errorf("after the migration, dir_moved_tapes has %d rows, and %d before", len(after), len(before))
	}

	// Reuse the large catalog, after the checks that need its original state. Building a
	// second one would spend most of the scale tier's remaining budget on the same setup.
	t.Run("GoneOnTapes", func(t *testing.T) {
		checkGoneOnTapes(t, storetest.Open(t, dir), dir, h)
	})

	t.Run("LeftUnreadable", func(t *testing.T) { checkLeftUnreadable(t, storetest.Open(t, dir), h) })

	t.Run("OlderCopies", func(t *testing.T) { checkOlderCopies(t, storetest.Open(t, dir)) })

	// An older catalog gets the files that a move keeps, with half of all files gone. The
	// migration comes to the same sums as the triggers.
	const kept = "SELECT id, kept_files FROM dirs WHERE kept_files <> 0 ORDER BY 1"
	before = storetest.Query(t, dir, kept)
	storetest.WithoutKeptFiles(t, dir)
	started = time.Now()
	st, err = store.Open(ctx, dir)
	must(err)
	t.Logf("the migration add_kept_files took %v, for %d folders", time.Since(started).Round(time.Millisecond), len(before))
	must(st.Close())
	if after := storetest.Query(t, dir, kept); !slices.Equal(before, after) {
		t.Errorf("after the migration, %d folders have files that a move keeps, and %d before", len(after), len(before))
	}
}

// enumerate numbers what a sequence yields.
func enumerate[T any](seq iter.Seq[T]) iter.Seq2[int, T] {
	return func(yield func(int, T) bool) {
		i := 0
		for v := range seq {
			if !yield(i, v) {
				return
			}
			i++
		}
	}
}
