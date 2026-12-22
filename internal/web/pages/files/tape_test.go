package files

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// A folder on a tape counts its items only where the tape is the only volume with its files,
// because the catalog knows only how many items are on some tape.
func TestItemsOnTape(t *testing.T) {
	t.Parallel()
	tape := library.Tape{ID: "T007", Volume: 1, Condition: library.OK}
	copy2 := library.Tape{ID: "T107", Volume: 1, Copy: 2, Condition: library.OK}
	other := library.Tape{ID: "T011", Volume: 2, Condition: library.OK}
	folder := func(items, waiting, later int64, item int64, on ...library.Tape) collection.FolderEntry {
		f := collection.FolderEntry{}
		f.Items, f.WaitingItems, f.LaterItems, f.ListedFolder.Item = items, waiting, later, item
		for _, one := range on {
			f.Tapes = append(f.Tapes, collection.OnTapes{Tape: one, Amount: catalog.Amount{Files: 10, Bytes: 100}})
		}
		return f
	}
	lost := other
	lost.Condition = library.Lost
	for _, tt := range []struct {
		name string
		f    collection.FolderEntry
		want string
	}{
		{"all of it", folder(312, 0, 0, 0, tape), "312 items"},
		{"and a copy", folder(312, 0, 0, 0, tape, copy2), "312 items"},
		{"some wait", folder(604, 120, 0, 0, tape), "484 of 604 items"},
		{"some are kept for later", folder(604, 0, 4, 0, tape), "600 of 604 items"},
		{"on two volumes", folder(604, 0, 0, 0, tape, other), ""},
		{"the other is lost", folder(604, 0, 0, 0, tape, lost), "604 items"},
		{"an item", folder(1, 0, 0, 7, tape), ""},
		{"a snapshot", folder(0, 0, 0, 0, tape), ""},
	} {
		if got := itemsOnTape(tt.f, tape); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Only folders have no place on the tape, so the column is there only with a file.
func TestWhereOnTapeOnlyWithFiles(t *testing.T) {
	t.Parallel()
	tape := library.Tape{ID: "T007", Volume: 1, Condition: library.OK}
	folder := collection.OnTapeEntry{Entry: collection.Entry{Folder: &collection.FolderEntry{Path: "/s/a"}}}
	f := collection.File{Path: "/s/a/x", Collection: "c"}
	f.ID, f.Size = 1, 100
	file := collection.OnTapeEntry{Entry: collection.Entry{File: &f}, Version: 1, Location: &collection.Location{Location: catalog.Location{Partition: "b", Block: 1234, Size: 100}}}
	d := tapeListData{tape: tape, shown: "/s", collection: collection.Collection{ID: "c"}}
	d.page.Items = []collection.OnTapeEntry{folder}
	if vm := newTapeList(d); vm.Where {
		t.Error("a list of folders has the column Where on tape")
	}
	d.page.Items = append(d.page.Items, file)
	if vm := newTapeList(d); !vm.Where || vm.Rows[1].Where != "block 1,234" {
		t.Errorf("a list with a file has %v, %+v", vm.Where, vm.Rows[1])
	}
}

// The size of the own folder is there as soon as the catalog has it, and never as 0 bytes before.
func TestSizeOfTheOwnFolder(t *testing.T) {
	t.Parallel()
	d := tapeListData{tape: library.Tape{ID: "T007"}, shown: "/"}
	if vm := newTapeList(d); !vm.Own || vm.OwnSize != "" {
		t.Errorf("a size that nobody knows is %q", vm.OwnSize)
	}
	d.tape.OwnBytes = new(int64(51e6))
	if vm := newTapeList(d); vm.OwnSize != "51 MB" {
		t.Errorf("51 MB are %q", vm.OwnSize)
	}
}

func TestTapePanel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	checked := now.AddDate(0, 0, -6)
	tape := library.Tape{ID: "T007", Name: "Retro Games Vol. 1", Collection: "retro-games", Volume: 1, Condition: library.OK, CheckedAt: &checked}
	d := panelData{tape: tape, collection: collection.Collection{ID: "retro-games", Name: "Retro Games", Copies: 1}}
	facts := func(vm TapePanelVM) map[string]FactVM {
		all := map[string]FactVM{}
		for _, f := range vm.Facts {
			all[f.Label] = f
		}
		return all
	}
	vm := newTapePanel(d, now)
	if in := facts(vm)[copy.FilesCollection]; in.Text != "Retro Games" || in.After != "Vol. 1" || in.Href == "" {
		t.Errorf("the collection is %+v", in)
	}
	if got := facts(vm)[copy.TapeFilesChecked].Text; got != "Dec 12, all files OK" {
		t.Errorf("a tape that passed its check says %q", got)
	}
	d.tape.Suspect = true
	if got := facts(newTapePanel(d, now))[copy.TapeFilesChecked].Text; got != "Dec 12" {
		t.Errorf("a suspect tape says %q", got)
	}
	// A check that has failed after the last one that passed, as on the page Tapes.
	failed := now.AddDate(0, 0, -2)
	d.tape.CheckFailedAt = &failed
	if got := facts(newTapePanel(d, now))[copy.TapeFilesChecked].Text; got != "Dec 12 · failed on Dec 16" {
		t.Errorf("a tape whose check has failed says %q", got)
	}
	d.tape.CheckedAt = nil
	if got := facts(newTapePanel(d, now))[copy.TapeFilesChecked].Text; got != "not since it was written · failed on Dec 16" {
		t.Errorf("a tape whose only check has failed says %q", got)
	}
}
