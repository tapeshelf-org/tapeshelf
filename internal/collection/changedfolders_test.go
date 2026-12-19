package collection_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

func TestChangedFolders(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "docs", "work")
	l.create("Games", collection.Archive, "games")
	l.create("Docs", collection.Snapshot, "docs", "work")
	l.find("games", "games/ps5/a", 60, "games/ps5/dlc/b", 5, "games/ps4/c", 30, "games/top", 1)
	l.find("docs", "docs/2026/d", 70, "work/e", 2)

	list := func(filter collection.ChangeFilter) string {
		t.Helper()
		if filter.Folder != "" {
			filter.Folder = strings.TrimSuffix(l.path(filter.Folder), "/")
		}
		got, err := l.ChangedFolders(t.Context(), filter)
		l.must(err)
		var all []string
		for _, f := range got.Folders {
			all = append(all, fmt.Sprintf("%s %s=%d/%d", f.Collection, strings.TrimPrefix(f.Path, l.storage+"/"), f.Files, f.Bytes/gb))
		}
		return strings.Join(all, ", ")
	}
	for _, tt := range []struct {
		filter collection.ChangeFilter
		want   string
	}{
		// Without a folder they are those of the collections, the largest first.
		{collection.ChangeFilter{}, "games games=4/96, docs docs=1/70, docs work=1/2"},
		{collection.ChangeFilter{Collection: "docs"}, "docs docs=1/70, docs work=1/2"},
		{collection.ChangeFilter{Folder: "games"}, "games games/ps5=2/65, games games/ps4=1/30"},
		{collection.ChangeFilter{Folder: "games/ps5"}, "games games/ps5/dlc=1/5"},
		{collection.ChangeFilter{Folder: "games/ps4"}, ""}, // only files
		{collection.ChangeFilter{Folder: "games", Collection: "docs"}, ""},
	} {
		if got := list(tt.filter); got != tt.want {
			t.Errorf("%+v: %s, want %s", tt.filter, got, tt.want)
		}
	}
	// The whole storage is like no folder at all.
	if all, err := l.ChangedFolders(t.Context(), collection.ChangeFilter{Folder: l.storage}); err != nil || len(all.Folders) != 3 {
		t.Errorf("in the whole storage: %+v, %v", all, err)
	}

	_, err := l.ChangedFolders(t.Context(), collection.ChangeFilter{Collection: "none"})
	wantFault(t, err, fault.NotFound, "no collection none")
	_, err = l.ChangedFolders(t.Context(), collection.ChangeFilter{Folder: "/elsewhere"})
	wantFault(t, err, fault.BadRequest, l.storage)
}

// A folder with a thousand folders does not make a page of a thousand lines.
func TestOnlyTheLargestChangedFolders(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "all")
	l.create("All", collection.Archive, "all")
	var files []any
	for i := range 1003 { // more than are read at once
		files = append(files, fmt.Sprintf("all/%04d/f", i), i+1)
	}
	l.find("all", files...)
	got, err := l.ChangedFolders(t.Context(), collection.ChangeFilter{Folder: l.path("all")})
	if err != nil || len(got.Folders) != 50 || got.More != 953 || got.Folders[0].Path != l.path("all/1002") || got.Folders[49].Bytes != 954*gb {
		t.Errorf("%d folders and %d more, %v", len(got.Folders), got.More, err)
	}
}

// The kind stays as it is from the first tape on.
func TestHasTape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games")
	if c := l.create("Games", collection.Archive, "games"); c.HasTape() {
		t.Error("a new collection has a tape")
	}
	l.addTape("games", 5, 100)
	if !l.get("games").HasTape() {
		t.Error("the collection has no tape after one was formatted")
	}
}
