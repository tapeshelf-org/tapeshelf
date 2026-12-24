package fixture

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// TestFoldersAddUp compares the folders with what the household says about the collections,
// and every folder that is written down with what is in it.
func TestFoldersAddUp(t *testing.T) {
	for _, s := range []Scenario{Everyday, LongChain} {
		a := Open(s)
		for _, c := range a.home.collections {
			folder, err := a.Folder(t.Context(), c.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			want := c.Statistics.Totals
			if folder.ItemCounts != c.Statistics.ItemCounts || folder.Files != want.Files || folder.WaitingFiles != want.WaitingFiles || (folder.Bytes-want.Bytes)/gb != 0 || (folder.WaitingBytes-want.WaitingBytes)/gb != 0 || folder.LaterBytes != want.LaterBytes || folder.Gone != want.Gone {
				t.Errorf("%s has %+v %+v\nwant %+v %+v", c.ID, folder.Totals, folder.ItemCounts, want, c.Statistics.ItemCounts)
			}
			for _, tape := range folder.Tapes {
				original := a.home.original(tape.Tape)
				if got, want := tape.Files, a.home.contents[original].files; got != want {
					t.Errorf("%s has %d files of %s, want %d", tape.Tape.ID, got, c.ID, want)
				}
			}
		}
	}
	for _, s := range Scenarios {
		a := Open(s)
		for _, c := range a.home.collections {
			root, before, _ := a.tree(c.ID)
			var look func(found)
			look = func(f found) {
				sum, next := facts{}, f.before
				for _, one := range f.list() {
					if one.before != next {
						t.Fatalf("%s: %s begins with the number %d, want %d", s, one.path, one.before, next)
					}
					if one.leaf != nil {
						sum, next = sum.plus(one.leaf.facts, 1), next+1
						continue
					}
					sum, next = sum.plus(one.node.facts, 1), next+one.node.all().files
					if len(one.node.inside)+len(one.node.files) > 0 {
						look(one)
					}
				}
				if got, want := sum.all(), f.node.all(); got.files != want.files || got.bytes != want.bytes || sum.gone != f.node.gone {
					t.Errorf("%s: %s has %+v, but in it are %+v", s, f.path, want, got)
				}
			}
			look(found{path: storageDir, before: before, node: &root})
		}
	}
}

func TestFilesAreFoundByTheirNumber(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		for id, folder := range map[string]string{
			retro: "/storage/games/retro/psx/Final Fantasy VII (USA)", photos: "/storage/photos/2019/08", docs: "/storage/projects/mesa-ps4/build", ps5: "/storage/games/ps5",
		} {
			page, err := a.Files(t.Context(), id, collection.FolderFilter{Folder: folder}, paging.Request{Limit: 400})
			if err != nil {
				t.Fatalf("%s: %v", s, err)
			}
			for _, e := range page.Items {
				if e.Folder != nil {
					item, err := a.Item(t.Context(), e.Folder.ListedFolder.Item)
					if err != nil || item.Path != e.Folder.Path {
						t.Errorf("%s: the item %d is %s, want %s: %v", s, e.Folder.ListedFolder.Item, item.Path, e.Folder.Path, err)
					}
					continue
				}
				if f, err := a.File(t.Context(), e.File.ID); err != nil || f.Path != e.File.Path {
					t.Errorf("%s: the file %d is %s, want %s: %v", s, e.File.ID, f.Path, e.File.Path, err)
				}
				if item := e.File.File.Item; item != 0 {
					if got, err := a.Item(t.Context(), item); err != nil || !strings.HasPrefix(e.File.Path, got.Path) {
						t.Errorf("%s: %s is in the item %s: %v", s, e.File.Path, got.Path, err)
					}
				}
			}
		}
	}
}

func TestFilesOfTheMockups(t *testing.T) {
	a := Open(Everyday)
	names := func(status catalog.Filter) string {
		page, err := a.Files(t.Context(), retro, collection.FolderFilter{Folder: "/storage/games/retro/psx", Status: status}, paging.Request{Limit: 7})
		if err != nil {
			t.Fatal(err)
		}
		var all []string
		for _, e := range page.Items {
			all = append(all, e.Folder.Name)
		}
		return strings.Join(all, ", ")
	}
	if got, want := names(catalog.AllFiles), "Ape Escape (USA), Castlevania - Symphony of the Night (USA), Final Fantasy VII (USA), Metal Gear Solid (USA), Tomb Raider (USA), Tomba! (USA), Vagrant Story (USA)"; got != want {
		t.Errorf("psx has %s", got)
	}
	if got := names(catalog.DeletedFiles); got != "Tomba! (USA)" {
		t.Errorf("deleted in psx: %s", got)
	}
	hits, err := a.Search(t.Context(), collection.Search{Text: "dsc_0144", Gone: true}, paging.Request{Limit: 10})
	if err != nil || len(hits.Items) != 3 {
		t.Errorf("found %+v, %v", hits, err)
	}
	if hits, _ = a.Search(t.Context(), collection.Search{Text: "dsc_0144"}, paging.Request{Limit: 10}); len(hits.Items) != 2 {
		t.Errorf("found %d on the NAS", len(hits.Items))
	}
	// Every file of a tape in its order, without a gap and without one twice.
	last, n := int64(-1), 0
	for cursor := ""; n < 3000; {
		page, err := a.TapeFiles(t.Context(), "T007", "", true, paging.Request{Limit: 1000, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Items {
			if e.File.ID <= last || e.Location.Tape.ID != "T007" {
				t.Fatalf("%d comes after %d at %+v", e.File.ID, last, e.Location)
			}
			last = e.File.ID
			n++
		}
		cursor = page.Next
	}
}

// A link from What changed leads to the same file.
func TestDeletedFilesAreInTheirFolders(t *testing.T) {
	a := Open(Everyday)
	for _, kind := range []catalog.ChangeKind{catalog.Gone, catalog.MovedAway} {
		page, err := a.ChangedFiles(t.Context(), collection.ChangeFilter{Kind: kind}, paging.Request{Limit: 100})
		if err != nil || len(page.Items) < 10 {
			t.Fatalf("%d files, %v", len(page.Items), err)
		}
		for _, f := range page.Items {
			if one, err := a.File(t.Context(), f.ID); err != nil || one.Path != f.Path {
				t.Errorf("the file %d is %s (%v), want %s", f.ID, one.Path, err, f.Path)
			}
		}
	}
}
