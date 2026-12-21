package catalogtest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Household is what FillHousehold made.
type Household struct {
	// Collections has the numbers of games, photos, projects and docs, by slug.
	Collections map[string]int64
	// Tapes has the first copies of each collection, in the order in which they were
	// written. The last one of each, except of docs, has what the second scan found.
	Tapes map[string][]int64
	// Copies are the second copies of the first tapes of games and photos, by the tape that
	// they copy.
	Copies map[int64]int64
	// Scans are the first one, which found everything, and the one a day later.
	Scans [2]int64
	// Files is how many the first scan found. The second one changed, deleted and moved
	// some of them, and added others.
	Files, Changed, Gone, Moved, Added int
	// Scanning is how long recording the first scan took, and Changing, Deleting and Moving
	// that of the second one, for each kind of change: each kind has batches of its own.
	// LongestScan is the slowest batch of both, and LastTenth the time of the last tenth of
	// the first scan, when the catalog is largest. Writing, Verifying and Copying are how
	// long RecordWritten and Verified took for the first copies and for the second ones, and
	// LongestWrite the slowest call of RecordWritten, without the second copies.
	Scanning, Changing, Deleting, Moving, LongestScan, LastTenth time.Duration
	Writing, Verifying, Copying, LongestWrite                    time.Duration
}

// Later is the time of the second scan of FillHousehold, and of the tapes after it.
var Later = Now.Add(24 * time.Hour)

// households are the collections of FillHousehold: the top folder of the paths of Files, and
// the kind. Copies says whether the tapes get a second copy.
var households = []struct {
	slug, kind string
	copies     bool
}{
	{"games", "archive", true},
	{"photos", "photos", true},
	{"projects", "archive", false},
	{"docs", "archive", false},
}

// FillHousehold makes the catalog of a household with the n files of Files, in four
// collections, one for each top folder: games, photos (a Photos collection), projects and docs.
// It writes all of them to tapes, a tenth of all files on each, at least 5000, as Fill does, and
// gives the tapes of games and photos a second copy. A day later a second scan finds that some
// items have changed (every 40th: half of the files have another content, and two are new),
// were deleted (every 60th) or renamed (every 80th: the folder of the item has another name),
// and what that leaves to do is written to one more tape for each collection except docs, where
// it waits. So the catalog has past versions, files that wait, files that are gone, and files
// whose content a tape has under another path. Hashes are those of Hash for the first version,
// and differ for each later one.
func FillHousehold(t testing.TB, st *store.Store, n int) Household {
	t.Helper()
	ctx, c := t.Context(), catalog.New(st)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	h := Household{Collections: map[string]int64{}, Tapes: map[string][]int64{}, Copies: map[int64]int64{}}
	for _, kind := range households {
		name := strings.ToUpper(kind.slug[:1]) + kind.slug[1:]
		id, err := c.AddCollection(ctx, catalog.Collection{Slug: kind.slug, Name: name, Kind: kind.kind, LabelName: name, CreatedAt: Now})
		must(err)
		h.Collections[kind.slug] = id
	}
	collectionOf := func(path string) int64 {
		top, _, _ := strings.Cut(path, "/")
		return h.Collections[top]
	}
	record := func(b catalog.Batch, took *time.Duration) {
		t.Helper()
		started := time.Now()
		_, err := c.RecordScan(ctx, b)
		must(err)
		h.LongestScan = max(h.LongestScan, time.Since(started))
		*took += time.Since(started)
	}

	var err error
	h.Scans[0], err = c.StartScan(ctx, Now)
	must(err)
	for found := range slices.Chunk(slices.Collect(Files(n)), batch) {
		// Files has them folder by folder, so a part has one or two collections.
		for len(found) > 0 {
			collection := collectionOf(found[0].Path)
			same := slices.IndexFunc(found, func(f catalog.Found) bool { return collectionOf(f.Path) != collection })
			if same < 0 {
				same = len(found)
			}
			took := h.Scanning
			record(catalog.Batch{Scan: h.Scans[0], Collection: collection, Found: found[:same]}, &h.Scanning)
			if h.Files >= n-n/10 {
				h.LastTenth += h.Scanning - took
			}
			h.Files += same
			found = found[same:]
		}
	}
	must(c.FinishScan(ctx, h.Scans[0], Now, nil))

	// Every version after the first one has its own content.
	hash := func(f catalog.File) catalog.SHA256 {
		if f.N == 1 {
			return *Hash(f.Path)
		}
		return *Hash(fmt.Sprintf("%s\x00%d", f.Path, f.N))
	}
	writers := map[string]*writer{}
	items := map[string][]catalog.Item{}
	for _, kind := range households {
		w := newWriter(t, st, h.Collections[kind.slug], max(n/10, 5000), hash)
		items[kind.slug] = w.writeWaiting()
		writers[kind.slug] = w
		if !kind.copies {
			continue
		}
		started := time.Now()
		for _, tape := range w.tapes {
			h.Copies[tape] = copyTape(t, st, tape, w.copies[tape])
		}
		h.Copying += time.Since(started)
	}

	h.Scans[1], err = c.StartScan(ctx, Later)
	must(err)
	for _, kind := range households {
		collection := h.Collections[kind.slug]
		var changed, moved []catalog.Found
		var gone []int64
		for i, item := range items[kind.slug] {
			if i%40 != 7 && i%60 != 13 && i%80 != 29 {
				continue
			}
			files := All(t, 1000, func(page paging.Request) (paging.Page[catalog.File], error) {
				return c.ItemFiles(ctx, item.ID, page)
			})
			for j, f := range files {
				switch {
				case i%40 == 7 && j%2 == 0:
					// Small files stay small, so that they stay in packs.
					changed = append(changed, catalog.Found{Path: f.Path, Item: item.Path, Size: f.Size/2 + 1, ModTime: Later.Add(-time.Duration(j) * time.Minute), Seen: seen(j, item.Path)})
				case i%60 == 13:
					gone = append(gone, f.ID)
				case i%80 == 29:
					to := item.Path + " (2)" + strings.TrimPrefix(f.Path, item.Path)
					moved = append(moved, catalog.Found{Path: to, Item: item.Path + " (2)", Size: f.Size, ModTime: f.ModTime, SHA256: f.SHA256, Type: Type(to), MovedFrom: f.ID, Seen: seen(j, item.Path)})
				}
			}
			if i%40 == 7 {
				for k := range 2 {
					changed = append(changed, catalog.Found{Path: fmt.Sprintf("%s/new-%d.txt", item.Path, k), Item: item.Path, Size: 1000 + int64(k), ModTime: Later, Seen: seen(k, item.Path)})
					h.Added++
				}
			}
		}
		h.Changed += len(changed)
		for part := range slices.Chunk(changed, batch) {
			record(catalog.Batch{Scan: h.Scans[1], Collection: collection, Found: part}, &h.Changing)
		}
		h.Gone += len(gone)
		for part := range slices.Chunk(gone, batch) {
			record(catalog.Batch{Scan: h.Scans[1], Collection: collection, Gone: part}, &h.Deleting)
		}
		h.Moved += len(moved)
		for part := range slices.Chunk(moved, batch) {
			record(catalog.Batch{Scan: h.Scans[1], Collection: collection, Found: part}, &h.Moving)
		}
	}
	h.Changed -= h.Added
	must(c.FinishScan(ctx, h.Scans[1], Later, nil))

	for _, kind := range households {
		w := writers[kind.slug]
		h.Tapes[kind.slug] = w.tapes
		if kind.slug == "docs" {
			continue
		}
		w.at, w.perTape = Later, 0 // one more tape for all of it
		w.writeWaiting()
		h.Tapes[kind.slug] = w.tapes
		h.Writing, h.Verifying, h.LongestWrite = h.Writing+w.writing, h.Verifying+w.verifying, max(h.LongestWrite, w.longest)
	}
	return h
}

// writer writes what waits in a collection to tapes, as a job does, and reads it back.
type writer struct {
	t          testing.TB
	st         *store.Store
	collection int64
	// perTape is how many files a tape gets before the next one begins. With 0, the next
	// writeWaiting begins one more tape.
	perTape int
	hash    func(catalog.File) catalog.SHA256
	at      time.Time

	tapes []int64
	// copies has what a copy of each tape has, in the same order.
	copies             map[int64][]catalog.Written
	files              int // written so far
	block              int64
	writing, verifying time.Duration
	longest            time.Duration // of RecordWritten
}

func newWriter(t testing.TB, st *store.Store, collection int64, perTape int, hash func(catalog.File) catalog.SHA256) *writer {
	return &writer{t: t, st: st, collection: collection, perTape: perTape, hash: hash, at: Now, copies: map[int64][]catalog.Written{}}
}

// writeWaiting writes the files of the items that wait, which no tape has, and returns these
// items.
func (w *writer) writeWaiting() []catalog.Item {
	t := w.t
	t.Helper()
	ctx, c := t.Context(), catalog.New(w.st)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	if w.perTape == 0 {
		w.tapes = append(w.tapes, Tape(t, w.st, w.collection))
	}
	var onTape []catalog.Written
	waiting := 0
	flush := func() {
		if len(onTape) == 0 {
			return
		}
		if w.perTape > 0 && w.files > w.perTape*len(w.tapes) {
			w.tapes = append(w.tapes, Tape(t, w.st, w.collection))
		}
		tape := w.tapes[len(w.tapes)-1]
		started := time.Now()
		ids, err := c.RecordWritten(ctx, tape, 1, w.at, onTape)
		must(err)
		w.writing += time.Since(started)
		w.longest = max(w.longest, time.Since(started))
		started = time.Now()
		must(c.Verified(ctx, ids, w.at))
		w.verifying += time.Since(started)
		for i, id := range ids {
			w.copies[tape] = append(w.copies[tape], catalog.Written{Partition: "b", Block: onTape[i].Block, CopyOf: id})
		}
		onTape = nil
	}
	items := All(t, 1000, func(page paging.Request) (paging.Page[catalog.Item], error) {
		return c.WaitingItems(ctx, w.collection, page)
	})
	for _, item := range items {
		content := slices.DeleteFunc(All(t, 1000, func(page paging.Request) (paging.Page[catalog.File], error) {
			return c.ItemFiles(ctx, item.ID, page)
		}), func(f catalog.File) bool { return len(f.Locations) > 0 })
		entries := pack(item.ID, content, w.hash)
		for i := range entries {
			entries[i].Partition, entries[i].Block = "b", w.block
			w.block += 1 + entries[i].Size/(512<<10)
		}
		onTape = append(onTape, entries...)
		w.files += len(content)
		if waiting += len(content); waiting >= batch {
			flush()
			waiting = 0
		}
	}
	flush()
	return items
}

// copyTape writes the second copy of a tape from Tape, with the same places, and returns its
// number in the catalog. Its number for people is that of the first copy plus 100.
func copyTape(t testing.TB, st *store.Store, of int64, copies []catalog.Written) int64 {
	t.Helper()
	ctx := t.Context()
	var tape gen.Tape
	err := st.WriteTx(ctx, func(q *gen.Queries) error {
		tapes, err := q.ListTapes(ctx)
		if err != nil {
			return err
		}
		first := tapes[slices.IndexFunc(tapes, func(t gen.Tape) bool { return t.ID == of })]
		n := first.Number + 100
		tape, err = q.ReserveTape(ctx, gen.ReserveTapeParams{Prefix: "T", Number: n, Digits: 3, VolumeID: first.VolumeID, Copy: 2, JobID: new(int64(2))})
		if err != nil {
			return err
		}
		at := Now.Unix()
		err = q.BeginTape(ctx, gen.BeginTapeParams{ID: tape.ID, BegunAt: &at, Generation: 5, Barcode: new(fmt.Sprintf("T%05dL5", n))})
		if err != nil {
			return err
		}
		return q.FormatTape(ctx, gen.FormatTapeParams{ID: tape.ID, VolumeUuid: new(fmt.Sprint("volume ", n)), FormattedAt: &at})
	})
	if err != nil {
		t.Fatal(err)
	}
	c := catalog.New(st)
	for part := range slices.Chunk(copies, batch) {
		ids, err := c.RecordWritten(ctx, tape.ID, 2, Now, part)
		if err == nil {
			err = c.Verified(ctx, ids, Now)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return tape.ID
}
