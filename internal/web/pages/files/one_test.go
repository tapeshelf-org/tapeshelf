package files

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// The details of a file show the owner as numbers with the mode, and the whole sha256 (the
// decision of the owner of 2026-12-21): the container does not know the names of the users of
// the NAS, and the whole hash can be compared with what sha256sum says.
func TestTheDetailsOfAFile(t *testing.T) {
	t.Parallel()
	var sum catalog.SHA256
	for i := range sum {
		sum[i] = byte(i * 7)
	}
	now := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	f := collection.File{Path: "/storage/games/one.iso"}
	f.Size, f.ModTime, f.SHA256 = 1000, now.Add(-time.Hour), &sum
	f.Owner = &filemeta.Owner{UID: 1000, GID: 100, Mode: 0o644}
	vm := newOne(oneData{file: f, collection: collection.Collection{Kind: collection.Archive}}, now)

	facts := map[string]FactVM{}
	for _, fact := range vm.Facts {
		facts[fact.Label] = fact
	}
	if owner := facts[copy.FilesOwner]; owner.Text != "1000:100 0644" || !owner.Code {
		t.Errorf("the owner is %+v, want the numbers and the mode", owner)
	}
	if hash := facts[copy.FilesHash]; hash.Text != sum.String() || len(hash.Text) != 64 || strings.Contains(hash.Text, "…") || !hash.Code {
		t.Errorf("the sha256 is %+v, want all of %s", hash, sum)
	}
}

// The panel On tape says where the tape is, what pack has the file, and which version it is;
// On the NAS says when a scan saw the folder.
func TestWhereAFileIs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 21, 24, 0, 0, time.UTC)
	written, scanned := time.Date(2026, 3, 3, 10, 0, 0, 0, time.UTC), now.Add(-19*time.Minute)
	tape := library.Tape{ID: "T007", Name: "Retro Games Vol. 1", Place: "home", Condition: library.OK}
	l := collection.Location{Tape: tape, Location: catalog.Location{
		Partition: "b", Block: 785_296, Pack: 9, Offset: 18_432, PackSize: 1_000_000_000, Size: 1200, Job: 31, WrittenAt: written, Readable: true,
	}}
	f := collection.File{Path: "/storage/games/retro/psx/a.cue", Collection: "retro-games", TapeStatus: catalog.OnTape}
	f.N, f.Size, f.NAS = 1, 1200, catalog.Present
	f.Versions = []collection.FileVersion{{Version: f.Version, Locations: []collection.Location{l}}}
	f.Versions[0].N, f.Versions[0].Size = 1, 1200
	c := collection.Collection{ID: "retro-games", Copies: 1, Kind: collection.Archive, Folders: []collection.Folder{
		{Path: "/storage/games"}, {Path: "/storage/games/retro", ScannedAt: &scanned},
	}}
	places := []library.Place{{ID: "home", Name: "Home"}}
	vm := newOne(oneData{file: f, collection: c, places: places}, now)
	if len(vm.Where) != 1 {
		t.Fatalf("on tape: %+v", vm.Where)
	}
	w := vm.Where[0]
	for got, want := range map[string]string{
		w.Text:    "Retro Games Vol. 1 · at Home",
		w.Hint:    "inside a pack of 1.0 GB, at byte 18,432. A restore reads only these 1.2 KB.",
		w.Details: "Version 1 of 1 · block 785,296 · written Mar 3, job #31",
		vm.OnNAS:  "same content · seen Dec 18, 21:05",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	c.Folders[1].ScannedAt = nil
	if vm := newOne(oneData{file: f, collection: c, places: places}, now); vm.OnNAS != "same content" {
		t.Errorf("before a scan, the NAS has %q", vm.OnNAS)
	}
}

// Every list of the tapes of a file or a folder has copy 1 first, then copy 2 and 3, each by its
// volume, whatever order they were written in: copy 1 of a volume that was rebuilt or moved is
// newer than its copy 2. A tape that does not count any more comes last ("Looking at the
// catalog" in docs/product.md).
func TestCopyOneComesFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 21, 24, 0, 0, time.UTC)
	tape := func(id string, volume, n int) library.Tape {
		return library.Tape{ID: id, Collection: "games", Volume: volume, Copy: n, Condition: library.OK}
	}
	// As the catalog has them: in the order in which they were written. T004 was copy 1 of
	// volume 1 until T008 took its place.
	replaced := tape("T004", 1, 1)
	replaced.Condition = library.Replaced
	written := []library.Tape{replaced, tape("T105", 2, 2), tape("T104", 1, 2), tape("T006", 2, 1), tape("T008", 1, 1)}
	want := []string{"T008", "T006", "T104", "T105"}

	f := collection.File{Path: "/storage/games/a.iso", Collection: "games", TapeStatus: catalog.OnTape}
	f.N, f.Size, f.NAS = 2, 1200, catalog.Present
	for n := range int64(2) { // an earlier one too, so that the panel lists the versions
		v := collection.FileVersion{Version: f.Version}
		v.N, v.Size = n+1, 1200
		for i, t := range written {
			v.Locations = append(v.Locations, collection.Location{Tape: t, Location: catalog.Location{Size: 1200, Readable: t.Condition == library.OK, WrittenAt: now.AddDate(0, i, -400)}})
		}
		f.Versions = append(f.Versions, v)
	}
	if row := newRow(collection.Entry{File: &f}, routes.FilesView{}, "games"); !slices.Equal(row.Tapes, want) {
		t.Errorf("the row of the file has %v, want %v", row.Tapes, want)
	}

	vm := newOne(oneData{file: f, collection: collection.Collection{ID: "games", Kind: collection.Archive}}, now)
	var where []string
	for _, w := range vm.Where {
		where = append(where, w.Tape)
	}
	if want := append(want, "T004"); !slices.Equal(where, want) { // what does not count comes last
		t.Errorf("the panel On tape has %v, want %v", where, want)
	}
	if on := copy.FilesOn(strings.Join(want, ", ")); len(vm.Versions) != 2 || vm.Versions[0].Where != on || vm.Versions[1].Where != on {
		t.Errorf("the versions say %+v, want %q", vm.Versions, on)
	}

	folder := collection.FolderEntry{Path: "/storage/games/b"}
	folder.Name, folder.Files, folder.Bytes = "b", 2, 2400
	for _, t := range written {
		folder.Tapes = append(folder.Tapes, collection.OnTapes{Tape: t, Amount: catalog.Amount{Files: 2, Bytes: 2400}})
	}
	if row := newRow(collection.Entry{Folder: &folder}, routes.FilesView{}, "games"); !slices.Equal(row.Tapes, want) {
		t.Errorf("the row of the folder has %v, want %v", row.Tapes, want)
	}
}
