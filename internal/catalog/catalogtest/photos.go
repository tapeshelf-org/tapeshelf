package catalogtest

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// FoundPhoto is a file of a library of photos.
type FoundPhoto struct {
	catalog.Found
	// Taken is zero for a file that is no photo.
	Taken time.Time
}

// Photos returns a library with n photos and videos, folder by folder, from 2001 to 2026:
// half of them in folders for an event, a quarter in a folder for each day, and a quarter
// as a telephone leaves them, in folders with photos of many months. The photos of cameras
// have a small file next to each. The times of most files are not those of the photos,
// because somebody has copied them.
func Photos(n int) iter.Seq[FoundPhoto] {
	return func(yield func(FoundPhoto) bool) {
		r := rand.New(rand.NewPCG(3, 4))
		begin, made := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC), 0
		days := int(Now.Sub(begin).Hours()/24) - 30
		add := func(item, folder, name string, size int64, taken time.Time) bool {
			modified := taken
			if made%4 != 0 {
				modified = taken.AddDate(0, 0, r.IntN(20))
			}
			made++
			return yield(FoundPhoto{catalog.Found{Path: folder + "/" + name, Item: item, Size: size, ModTime: modified, SHA256: Hash(folder + "/" + name)}, taken})
		}
		sidecar := func(item, folder, name string, taken time.Time) bool {
			path := folder + "/" + name
			return yield(FoundPhoto{Found: catalog.Found{Path: path, Item: item, Size: 9000, ModTime: taken, SHA256: Hash(path)}})
		}
		for i := 0; made < n/2; i++ {
			first := begin.AddDate(0, 0, r.IntN(days))
			item := fmt.Sprintf("photos/%d/%s %s %d", first.Year(), first.Format("01"), strings.ToLower(titles[r.IntN(len(titles))]), i)
			for photo := range min(20+r.IntN(400), n/2-made) {
				taken := first.Add(time.Duration(photo) * 7 * time.Minute)
				name := fmt.Sprintf("DSC_%04d", (made+photo)%10_000)
				if photo%12 == 5 {
					if !add(item, item, name+".MOV", 80<<20+r.Int64N(400<<20), taken) {
						return
					}
				} else if !add(item, item, name+".NEF", 20<<20+r.Int64N(30<<20), taken) || !sidecar(item, item, name+".xmp", taken) {
					return
				}
			}
		}
		for day := 0; made < n*3/4; day++ {
			at := begin.AddDate(0, 0, day*5%days)
			item := at.Format("photos/days/2006/01")
			for photo := range min(5+r.IntN(40), n*3/4-made) {
				if !add(item, fmt.Sprintf("%s/%02d-%d", item, at.Day(), day), fmt.Sprintf("IMG_%s_%04d.JPG", at.Format("20060102"), photo), 3<<20+r.Int64N(4<<20), at.Add(time.Duration(photo)*time.Minute)) {
					return
				}
			}
		}
		for photo := 0; made < n; photo++ {
			item := fmt.Sprintf("photos/phones/%s %d", []string{"Anna", "Łukasz", "Zoë"}[photo*3/(n/4+3)], photo/20_000)
			if !add(item, item, fmt.Sprintf("IMG_%06d.HEIC", photo), 1<<20+r.Int64N(3<<20), begin.Add(time.Duration(photo)*time.Duration(days)*24*time.Hour/time.Duration(n/4+1))) {
				return
			}
		}
	}
}

// PhotoLibrary is what FillPhotos made.
type PhotoLibrary struct {
	Collection int64
	Slug       string
	// Tapes have the first copy of most photos, and Copy the second one of some.
	Tapes []int64
	Copy  int64
	// Recording is how long the files took, Details what was read of the photos, and
	// Writing the tapes.
	Recording, Details, Writing time.Duration
}

// FillPhotos makes a collection with n photos in a new store. Four of five were read by
// the service that makes previews. Tapes have all but the last tenth, and the half of
// those is gone from the NAS.
func FillPhotos(t testing.TB, st *store.Store, n int) PhotoLibrary {
	t.Helper()
	ctx, c := t.Context(), catalog.New(st)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	result := PhotoLibrary{Slug: "photos"}
	var err error
	result.Collection, err = c.AddCollection(ctx, catalog.Collection{Slug: result.Slug, Name: "Photos", Kind: "photos", LabelName: "Photos", CreatedAt: Now, Settings: "{}"})
	must(err)
	_, err = c.AddSource(ctx, result.Collection, "photos", true)
	must(err)
	scan, err := c.StartScan(ctx, Now)
	must(err)
	all := slices.Collect(Photos(n))
	taken := make(map[string]time.Time, n)
	started := time.Now()
	for part := range slices.Chunk(all, batch) {
		found := make([]catalog.Found, len(part))
		for i, f := range part {
			found[i] = f.Found
			if !f.Taken.IsZero() {
				taken[f.Path] = f.Taken
			}
		}
		_, err := c.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: result.Collection, Found: found})
		must(err)
	}
	result.Recording = time.Since(started)

	items := All(t, 1000, func(page paging.Request) (paging.Page[catalog.Item], error) {
		return c.WaitingItems(ctx, result.Collection, page)
	})
	perTape := max(n/5, 1000)
	var block int64
	for written, i := 0, 0; i < len(items); i++ {
		files := All(t, 1000, func(page paging.Request) (paging.Page[catalog.File], error) {
			return c.ItemFiles(ctx, items[i].ID, page)
		})
		started := time.Now()
		for part := range slices.Chunk(files, batch) {
			must(st.WriteTx(ctx, func(q *gen.Queries) error {
				content := make([]int64, len(part))
				for i, f := range part {
					found, err := q.FindContent(ctx, gen.FindContentParams{Sha256: f.SHA256[:], CollectionID: result.Collection})
					if err != nil {
						return err
					}
					content[i] = found.ID
				}
				return details(catalog.In(ctx, q), result.Collection, part, content, taken)
			}))
		}
		result.Details += time.Since(started)
		if i >= len(items)*9/10 {
			continue
		}
		if written >= perTape*len(result.Tapes) {
			result.Tapes = append(result.Tapes, Tape(t, st, result.Collection))
		}
		started = time.Now()
		entries := Pack(items[i].ID, files)
		for e := range entries {
			entries[e].Partition, entries[e].Block = "b", block
			block++
		}
		ids, err := c.RecordWritten(ctx, result.Tapes[len(result.Tapes)-1], 1, Now, entries)
		must(err)
		must(c.Verified(ctx, ids, Now))
		if len(result.Tapes) == 1 { // the first tape has a copy
			if result.Copy == 0 {
				result.Copy = Tape(t, st, result.Collection)
			}
			copies := make([]catalog.Written, len(ids))
			for i, id := range ids {
				copies[i] = catalog.Written{Partition: "b", Block: entries[i].Block, CopyOf: id}
			}
			ids, err := c.RecordWritten(ctx, result.Copy, 2, Now, copies)
			must(err)
			must(c.Verified(ctx, ids, Now))
		}
		result.Writing += time.Since(started)
		written += len(files)
		if i%2 == 0 {
			gone := make([]int64, len(files))
			for i, f := range files {
				gone[i] = f.ID
			}
			_, err := c.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: result.Collection, Gone: gone})
			must(err)
		}
	}
	must(c.FinishScan(ctx, scan, Now, nil))
	return result
}

func details(tx catalog.Tx, collection int64, files []catalog.File, contents []int64, taken map[string]time.Time) (err error) {
	for i, f := range files {
		at, photo := taken[f.Path]
		if !photo || f.ID%5 == 0 {
			continue
		}
		d := catalog.PhotoDetails{Version: 1, Taken: at, Camera: "NIKON D750"}
		if strings.HasSuffix(f.Path, ".MOV") {
			d.Duration = time.Duration(f.ID%90+1) * time.Second
		}
		err = errors.Join(err, tx.SetPhotoDetails(collection, contents[i], d))
	}
	return err
}

// ReadPhotos runs do in a transaction that reads.
func ReadPhotos(ctx context.Context, t testing.TB, st *store.Store, do func(catalog.Tx) error) {
	t.Helper()
	if err := st.ReadTx(ctx, func(q *gen.Queries) error { return do(catalog.In(ctx, q)) }); err != nil {
		t.Fatal(err)
	}
}

// MonthsOf returns all months of a collection, from all pages. With a text, the same month
// and tape can be there several times.
func MonthsOf(t testing.TB, st *store.Store, collection int64, f catalog.PhotoFilter) []catalog.PhotoMonth {
	t.Helper()
	var all []catalog.PhotoMonth
	for cursor := ""; ; {
		var page paging.Page[catalog.PhotoMonth]
		ReadPhotos(t.Context(), t, st, func(tx catalog.Tx) (err error) {
			page, err = tx.PhotoMonths(collection, f, cursor)
			return err
		})
		all = append(all, page.Items...)
		if cursor = page.Next; cursor == "" {
			return all
		}
	}
}

// PhotosOf returns all photos of a collection that fit, in pages with a limit.
func PhotosOf(t testing.TB, st *store.Store, collection int64, f catalog.PhotoFilter, limit int) []catalog.Photo {
	t.Helper()
	return All(t, limit, func(p paging.Request) (page paging.Page[catalog.Photo], err error) {
		ReadPhotos(t.Context(), t, st, func(tx catalog.Tx) (err error) {
			page, err = tx.Photos(collection, f, p)
			return err
		})
		return page, nil
	})
}
