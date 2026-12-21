package files

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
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
