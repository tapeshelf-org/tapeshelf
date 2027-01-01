// Package catalogtest fills a catalog with files as a household has them, for
// tests and measurements. The same arguments always give the same files.
package catalogtest

import (
	"crypto/sha256"
	"fmt"
	"iter"
	"math/rand/v2"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

var (
	titles = strings.Fields("Final Fantasy Castlevania Symphony Night Metal Gear Solid Vagrant Story Ape Escape Tomba Legend Dragon Quest Mega Man Street Fighter Alpha Silent Hill Gran Turismo Crash Spyro Chrono Cross Suikoden Wild Arms Parasite Eve Tekken Ridge Racer Wipeout Rayman Klonoa Soul Reaver")
	parts  = strings.Fields("index utils client server config handler parser lexer model view store cache router types schema query buffer stream writer reader test main helper format layout render state event queue worker")
	exts   = strings.Fields(".go .ts .d.ts .js .json .c .h .py .md .css .html .yaml .map .txt")
	papers = strings.Fields("umowa najmu faktura rachunek polisa ubezpieczenie deklaracja podatkowa wyciąg bankowy gwarancja paszport zaświadczenie skan list notatka protokół")
)

// Files returns n files with their items, folder by folder: 45 % games with
// long names, 25 % photos with a small file next to each, 22 % source code in
// deep folders, and 8 % documents. Every content is different. The hash is nil,
// as after the first scan; use Hash. They have everything that a user can keep about them;
// see Seen and Type.
func Files(n int) iter.Seq[catalog.Found] {
	return func(yield func(catalog.Found) bool) {
		r := rand.New(rand.NewPCG(1, 2))
		pick := func(from []string) string { return from[r.IntN(len(from))] }
		made, stopped := 0, false
		add := func(item, folder, name string, size int64) {
			if made == n || stopped {
				return
			}
			made++
			stopped = !yield(catalog.Found{
				Path: folder + "/" + name, Item: item, Size: size,
				ModTime: time.Unix(1_400_000_000+int64(r.IntN(380_000_000)), int64(r.IntN(1e9))),
				Seen:    seen(made, item),
			})
		}
		until := func(percent int) bool { return made < n*percent/100 && !stopped }

		for i := 0; until(45); i++ {
			title := fmt.Sprintf("%s %s %s %d (USA)", pick(titles), pick(titles), pick(titles), i)
			item := "games/retro/" + pick([]string{"nes", "snes", "gba", "psx", "n64"}) + "/" + title
			for track := 1 + r.IntN(8); track > 0; track-- {
				add(item, item, fmt.Sprintf("%s (Track %02d).bin", title, track), 1<<20+r.Int64N(700<<20))
			}
			add(item, item, title+".cue", 100+r.Int64N(4000))
			for shot := r.IntN(60); shot > 0; shot-- {
				add(item, item+"/media/screenshots", fmt.Sprintf("%s-%04d.png", strings.ToLower(pick(titles)), shot), 2000+r.Int64N(400_000))
			}
		}
		for i := 0; until(70); i++ {
			item := fmt.Sprintf("photos/%d/%02d-%s", 1990+i/12, 1+i%12, strings.ToLower(pick(titles)))
			for photo := 50 + r.IntN(300); photo > 0; photo-- {
				add(item, item, fmt.Sprintf("DSC_%04d.NEF", photo), 20<<20+r.Int64N(30<<20))
				add(item, item, fmt.Sprintf("DSC_%04d.xmp", photo), 8000+r.Int64N(8000))
			}
		}
		for i := 0; until(92); i++ {
			item := fmt.Sprintf("projects/%s-%s-%d", pick(parts), pick(parts), i)
			for module := 10 + r.IntN(80); module > 0; module-- {
				folder := item
				for depth := r.IntN(6); depth > 0; depth-- {
					folder += "/" + pick(parts)
				}
				folder += fmt.Sprintf("/%s%d", pick(parts), module)
				for file := 1 + r.IntN(16); file > 0; file-- {
					add(item, folder, fmt.Sprintf("%s_%s%d%s", pick(parts), pick(parts), file, pick(exts)), 50+r.Int64N(30_000))
				}
			}
		}
		for i := 0; until(100); i++ {
			item := fmt.Sprintf("docs/%d/%s-%d", 1990+i%30, pick(papers), i)
			for paper := 5 + r.IntN(50); paper > 0; paper-- {
				add(item, item, fmt.Sprintf("%s-%s-%s-%d.pdf", pick(papers), pick(papers), pick(papers), paper), 20_000+r.Int64N(3_000_000))
			}
		}
	}
}

// seen returns an owner and extended attributes as a household has them: two people and the
// programs of the NAS own the files, and one file in 50 has attributes, mostly its own ones.
func seen(n int, item string) catalog.Seen {
	owner := filemeta.Owner{UID: 1000, GID: 100, Mode: 0o644}
	switch top, _, _ := strings.Cut(item, "/"); {
	case top == "photos" && len(item)%2 == 0:
		owner = filemeta.Owner{UID: 1001, GID: 100, Mode: 0o664}
	case top == "projects" && n%10 == 0:
		owner.Mode = 0o755
	case top == "docs":
		owner.Mode = 0o600
	case top == "games" && n%3 == 0:
		owner = filemeta.Owner{UID: 568, GID: 568, Mode: 0o770}
	}
	var a filemeta.Attributes
	switch n % 100 {
	case 0:
		a.List = []filemeta.Attribute{{Name: "user.xdg.origin.url", Value: fmt.Appendf(nil, "https://example.com/files/%d/download", n)}}
	case 50:
		a.List = []filemeta.Attribute{{Name: "user.xdg.tags", Value: []byte("to sort")}}
	}
	return catalog.Seen{Owner: &owner, Attributes: &a}
}

// Type returns the MIME type that a file of Files could have.
func Type(path string) string {
	switch ext := strings.ToLower(filepath.Ext(path)); ext {
	case ".png":
		return "image/png"
	case ".nef":
		return "image/tiff"
	case ".pdf":
		return "application/pdf"
	case ".bin":
		return "application/octet-stream"
	case ".html":
		return "text/html"
	case ".xmp":
		return "text/xml"
	}
	return "text/plain"
}

// Hash returns a hash that is different for every path.
func Hash(path string) *catalog.SHA256 {
	hash := catalog.SHA256(sha256.Sum256([]byte(path)))
	return &hash
}

// Now is the time of everything that Fill records.
var Now = time.Date(2026, 12, 18, 21, 5, 0, 0, time.UTC)

// Catalog is what Fill made.
type Catalog struct {
	Collection int64
	Scan       int64
	// Tapes have every file. The last one is a copy of the others.
	Tapes []int64
	// Scanning and Writing are how long RecordScan and RecordWritten took, and
	// LongestScan is the slowest batch.
	Scanning, Writing, Verifying, LongestScan time.Duration
}

const (
	batch    = 2000 // files in a transaction
	packed   = 1 << 20
	packSize = 1 << 30
)

// Fill scans n files into a new collection, writes all of them to tapes, with
// those below 1 MB in packs, reads them back, and copies the tapes to another
// one. Each tape has a tenth of the files, at least 5000.
func Fill(t testing.TB, st *store.Store, n int) Catalog {
	t.Helper()
	ctx, c := t.Context(), catalog.New(st)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	var result Catalog
	var err error
	result.Collection, err = c.AddCollection(ctx, catalog.Collection{Slug: "all", Name: "All", Kind: "archive", LabelName: "All", CreatedAt: Now})
	must(err)
	result.Scan, err = c.StartScan(ctx, Now)
	must(err)
	for found := range slices.Chunk(slices.Collect(Files(n)), batch) {
		started := time.Now()
		_, err := c.RecordScan(ctx, catalog.Batch{Scan: result.Scan, Collection: result.Collection, Found: found})
		must(err)
		result.LongestScan = max(result.LongestScan, time.Since(started))
		result.Scanning += time.Since(started)
	}
	must(c.FinishScan(ctx, result.Scan, Now, nil))

	w := newWriter(t, st, result.Collection, max(n/10, 5000), func(f catalog.File) catalog.SHA256 { return *Hash(f.Path) })
	w.writeWaiting()
	result.Tapes, result.Writing, result.Verifying = w.tapes, w.writing, w.verifying

	last := Tape(t, st, result.Collection)
	var copies []catalog.Written
	for _, tape := range w.tapes {
		copies = append(copies, w.copies[tape]...)
	}
	for part := range slices.Chunk(copies, batch) {
		ids, err := c.RecordWritten(ctx, last, 2, Now, part)
		must(err)
		must(c.Verified(ctx, ids, Now))
	}
	result.Tapes = append(result.Tapes, last)
	return result
}

// Tape adds a formatted tape with a new volume to a collection and returns its
// number in the catalog. In a new store, the tapes are 1, 2, 3 and so on. A test
// that cares what a tape is uses the package library.
func Tape(t testing.TB, st *store.Store, collection int64) int64 {
	t.Helper()
	return addTape(t, st, collection, 1, nil)
}

// ChainTape is Tape for a copy of a collection of snapshots. The tape goes on with the chain that
// begins with the tape first, or begins a new one for 0.
func ChainTape(t testing.TB, st *store.Store, collection, copy, first int64) int64 {
	t.Helper()
	if first == 0 {
		return addTape(t, st, collection, copy, nil)
	}
	return addTape(t, st, collection, copy, &first)
}

func addTape(t testing.TB, st *store.Store, collection, copy int64, chain *int64) int64 {
	t.Helper()
	ctx := t.Context()
	var tape gen.Tape
	err := st.WriteTx(ctx, func(q *gen.Queries) error {
		tapes, err := q.ListTapes(ctx)
		if err != nil {
			return err
		}
		n := int64(len(tapes) + 1)
		volume, err := q.AddVolume(ctx, gen.AddVolumeParams{CollectionID: collection, Number: n})
		if err != nil {
			return err
		}
		tape, err = q.ReserveTape(ctx, gen.ReserveTapeParams{Prefix: "T", Number: n, Digits: 3, VolumeID: &volume.ID, Copy: copy, JobID: new(int64(1))})
		if err != nil {
			return err
		}
		at := Now.Unix()
		err = q.BeginTape(ctx, gen.BeginTapeParams{ID: tape.ID, BegunAt: &at, Generation: 5, Barcode: new(fmt.Sprintf("T%05dL5", n))})
		if err != nil {
			return err
		}
		return q.FormatTape(ctx, gen.FormatTapeParams{ID: tape.ID, VolumeUuid: new(fmt.Sprint("volume ", n)), FormattedAt: &at, Chain: chain})
	})
	if err != nil {
		t.Fatal(err)
	}
	return tape.ID
}

// WrittenAt records when a job wrote to a tape from Tape the last time.
func WrittenAt(t testing.TB, st *store.Store, tape int64, at time.Time) {
	t.Helper()
	err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetTape(t.Context(), gen.SetTapeParams{ID: tape, Copy: 1, WrittenAt: new(at.Unix()), Condition: "ok", Version: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Pack returns what a job writes for an item: large files as they are, and the
// small ones in packs, with the hashes from Hash and without places on the tape.
func Pack(item int64, files []catalog.File) []catalog.Written {
	return pack(item, files, func(f catalog.File) catalog.SHA256 { return *Hash(f.Path) })
}

func pack(item int64, files []catalog.File, hash func(catalog.File) catalog.SHA256) []catalog.Written {
	var large, packs []catalog.Written
	for _, f := range files {
		content := catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: hash(f), Type: Type(f.Path)}
		if f.Size >= packed {
			large = append(large, catalog.Written{Size: f.Size, Name: catalog.NameOnTape(f.Path, f.Path), Content: &content})
			continue
		}
		if len(packs) == 0 || packs[len(packs)-1].Size > packSize {
			name := fmt.Sprintf("_packs/item-%d-%04d.tar", item, len(packs)+1)
			packs = append(packs, catalog.Written{Name: catalog.NameOnTape(name, ""), Pack: &catalog.WrittenPack{Item: item}})
		}
		last := &packs[len(packs)-1]
		// A header of 512 bytes, then the content in whole blocks.
		last.Pack.Members = append(last.Pack.Members, catalog.PackMember{WrittenContent: content, Offset: last.Size + 512})
		last.Size += 512 + (f.Size+511)/512*512
	}
	return append(large, packs...)
}

// All returns all entries of a list that comes in pages.
func All[T any](t testing.TB, limit int, list func(paging.Request) (paging.Page[T], error)) []T {
	t.Helper()
	var all []T
	request := paging.Request{Limit: limit}
	for {
		page, err := list(request)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page.Items...)
		if page.Next == "" {
			return all
		}
		request.Cursor = page.Next
	}
}

// Read returns what do returns in a transaction that reads.
func Read[T any](t testing.TB, st *store.Store, do func(catalog.Tx) (T, error)) (result T) {
	t.Helper()
	ctx := t.Context()
	if err := st.ReadTx(ctx, func(q *gen.Queries) (err error) {
		result, err = do(catalog.In(ctx, q))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return result
}

// File returns a file with all its versions.
func File(t testing.TB, st *store.Store, id int64) catalog.File {
	t.Helper()
	return Read(t, st, func(tx catalog.Tx) (catalog.File, error) { return tx.FileByID(id) })
}

// TapeEntries returns everything that was written to a tape, in the order of its place there.
func TapeEntries(t testing.TB, st *store.Store, tape int64) []catalog.TapeEntry {
	t.Helper()
	return All(t, 1000, func(p paging.Request) (paging.Page[catalog.TapeEntry], error) {
		return Read(t, st, func(tx catalog.Tx) (paging.Page[catalog.TapeEntry], error) { return tx.TapeEntries(tape, "", p) }), nil
	})
}

// WaitingItems returns the numbers of the items of a collection with files that wait for a tape.
func WaitingItems(t testing.TB, st *store.Store, collection int64) (ids []int64) {
	t.Helper()
	const limit = 1000
	for after := int64(0); ; after = ids[len(ids)-1] {
		items := Read(t, st, func(tx catalog.Tx) ([]catalog.ItemToPlan, error) { return tx.ItemsToPlan(collection, after, limit) })
		for _, i := range items {
			ids = append(ids, i.ID)
		}
		if len(items) < limit {
			return ids
		}
	}
}

// Scan is a scan at this moment that finds what b says.
func Scan(t testing.TB, c *catalog.Catalog, b catalog.Batch) {
	t.Helper()
	var err error
	b.Scan, err = c.StartScan(t.Context(), time.Now())
	must(t, err)
	_, err = c.RecordScan(t.Context(), b)
	must(t, err)
	must(t, c.FinishScan(t.Context(), b.Scan, time.Now(), nil))
}

// Found is a file with this content for Scan. Its item is the folder.
func Found(name string, content []byte) catalog.Found {
	return catalog.Found{Path: name, Item: path.Dir(name), Size: int64(len(content)), ModTime: Now, SHA256: new(catalog.SHA256(sha256.Sum256(content)))}
}

// FileAt returns the file of a collection with this path.
func FileAt(t testing.TB, c *catalog.Catalog, collection int64, name string) catalog.File {
	t.Helper()
	folder, err := c.Folder(t.Context(), collection, path.Dir(name))
	must(t, err)
	for _, f := range All(t, 100, func(p paging.Request) (paging.Page[catalog.File], error) { return c.Files(t.Context(), folder.ID, p) }) {
		if f.Path == name {
			return f
		}
	}
	t.Fatalf("the catalog does not have %s", name)
	return catalog.File{}
}
