package collection

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

func TestUnassigned(t *testing.T) {
	now := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		// The folders have the files and bytes of everything below, as after a scan.
		stats    string
		sources  string // "-" in front of one without its subfolders
		excluded string
		patterns string // of names
		mounts   string
		want     string // "~" in front of one that is not whole
	}{
		{name: "before the first scan"},
		{name: "nothing is in a collection", stats: "=10/100 a=4/60 a/b=4/60 c=6/40", want: "/storage/a=4/60 /storage/c=6/40"},
		{name: "files directly in the storage folder", stats: "=10/100 a=4/60", want: "/storage/a=4/60 loose=6/40"},
		{name: "only files", stats: "=10/100", want: "loose=10/100"},
		{name: "empty folders", stats: "=0/0 a=0/0"},
		{name: "above a collection", stats: "=10/100 a=10/100 a/b=3/30 a/c=5/50 a/c/d=5/50", sources: "a/b", want: "/storage/a/c=5/50 ~/storage/a=2/20"},
		{name: "everything in a collection", stats: "=10/100 a=10/100 a/b=3/30", sources: "a"},
		{name: "everything in a collection, with a pattern inside", stats: "=10/100 a=10/100 a/b=3/30 a/b/cache=1/10", sources: "a", patterns: "cache/"},
		{name: "without its subfolders", stats: "=10/100 a=10/100 a/b=3/30", sources: "-a", want: "/storage/a/b=3/30"},
		{name: "left out", stats: "=10/100 a=10/100 a/b=3/30", excluded: "a"},
		{name: "left out inside a collection", stats: "=10/100 a=10/100 a/b=3/30", sources: "a", excluded: "a/b"},
		{name: "in a collection inside what is left out", stats: "=10/100 a=10/100 a/b=3/30 a/b/c=1/1", sources: "-a/b", excluded: "a"},
		{name: "a hole in what is left out", stats: "=10/100 a=10/100 a/b=3/30 a/b/c=1/1 a/d=2/2", sources: "a/b", excluded: "a a/b/c"},
		{name: "a hole in a collection", stats: "=10/100 a=10/100 a/b=3/30 a/b/c=1/1", sources: "a -a/b"},
		{name: "a share that was not there", stats: "=11/110 a=2/20 nas=9/90@old", want: "/storage/nas=9/90@old /storage/a=2/20"},
		{name: "a mount that nobody has listed", stats: "=2/20 a=2/20", mounts: "a/cloud c", sources: "c/own", want: "/storage/a=2/20 /storage/a/cloud=? ~/storage/c=?"},
		{name: "a folder that a pattern leaves out", stats: "=10/100 node_modules=4/40 a=6/60", patterns: "node_modules/", want: "/storage/a=6/60"},
		{name: "a pattern inside a folder of nobody", stats: "=10/100 a=10/100 a/node_modules=4/40", patterns: "node_modules/", want: "/storage/a=10/100"},
		{name: "a pattern above a collection", stats: "=10/100 cache=10/100 cache/b=3/30 cache/c=5/50", sources: "cache/b", patterns: "cache/"},
		{name: "mounts that belong to somebody", stats: "=2/20 a=2/20", mounts: "b/cloud c", sources: "b", excluded: "c", want: "/storage/a=2/20"},
	} {
		s := &state{storage: "/storage"}
		for _, path := range strings.Fields(c.sources) {
			bare := strings.TrimPrefix(path, "-")
			s.sources = append(s.sources, catalog.Source{Path: bare, IncludeSubfolders: bare == path})
		}
		s.excluded = strings.Fields(c.excluded)
		for _, p := range strings.Fields(c.patterns) {
			s.patterns = append(s.patterns, patternOf(p))
		}
		var stats []catalog.FolderStats
		for _, one := range strings.Fields(c.stats) {
			one, old := strings.CutSuffix(one, "@old")
			path, amount, _ := strings.Cut(one, "=")
			f := catalog.FolderStats{Path: path, ScannedAt: now}
			if old {
				f.ScannedAt = now.AddDate(0, 0, -1)
			}
			if _, err := fmt.Sscanf(amount, "%d/%d", &f.Files, &f.Bytes); err != nil {
				t.Fatal(err)
			}
			stats = append(stats, f)
		}
		places := []storage.Place{{Path: ""}}
		for _, path := range strings.Fields(c.mounts) {
			places = append(places, storage.Place{Path: path, Kind: storage.Cloud})
		}
		got, err := s.unassigned(stats, places)
		if err != nil {
			t.Fatal(err)
		}
		if text := describe(got, now); text != c.want {
			t.Errorf("%s:\n%s, want\n%s", c.name, text, c.want)
		}
	}
}

func describe(u Unassigned, now time.Time) string {
	var all []string
	for _, f := range u.Folders {
		text := f.Path + "=?"
		if f.Amount != nil {
			text = fmt.Sprintf("%s=%d/%d", f.Path, f.Amount.Files, f.Amount.Bytes)
		}
		if f.ScannedAt != nil && !f.ScannedAt.Equal(now) {
			text += "@old"
		}
		if !f.Whole {
			text = "~" + text
		}
		all = append(all, text)
	}
	if u.Loose.Files > 0 {
		all = append(all, fmt.Sprintf("loose=%d/%d", u.Loose.Files, u.Loose.Bytes))
	}
	return strings.Join(all, " ")
}

// Three levels down, the sums of the folders inside are only known from collections.
func TestUnassignedFarDown(t *testing.T) {
	st := storetest.New(t)
	ctx, c := t.Context(), catalog.New(st)
	id, err := c.AddCollection(ctx, catalog.Collection{Slug: "x", Name: "x", Kind: "archive", LabelName: "x"})
	if err != nil {
		t.Fatal(err)
	}
	scan, err := c.StartScan(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: id, Found: []catalog.Found{{Path: "a/b/c/own/f", Size: 30}, {Path: "a/b/d/f", Size: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	err = st.ReadTx(ctx, func(q *gen.Queries) error {
		s := &state{storage: "/storage", ctx: ctx, q: q, tx: catalog.In(ctx, q)}
		s.sources = []catalog.Source{{Collection: id, Path: "a/b/c/own", IncludeSubfolders: true}, {Collection: id, Path: "a/b/d"}}
		if s.rows, err = s.tx.Collections(); err != nil {
			return err
		}
		stats := []catalog.FolderStats{{Path: ""}, {Path: "a"}, {Path: "a/b"}, {Path: "a/b/c"}, {Path: "a/b/d"}}
		for i := range stats {
			stats[i].Amount = catalog.Amount{Files: 5, Bytes: 100}
		}
		stats[3].Amount, stats[4].Amount = catalog.Amount{Files: 3, Bytes: 70}, catalog.Amount{Files: 2, Bytes: 30}
		got, err := s.unassigned(stats, nil)
		if text, want := describe(got, time.Time{}), "~/storage/a/b/c=2/40 ~/storage/a/b/d=1/20"; text != want {
			t.Errorf("%s, want %s", text, want)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A collection or an exclusion can have tens of thousands of folders in it, and nothing in them
// can be free. So none of them is a question to the catalog.
func TestUnassignedAsksNothingAboutFoldersOfOneOwner(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // from now on, every question to the catalog is an error
	s := &state{storage: "/storage", ctx: ctx, tx: catalog.In(ctx, storetest.New(t).Read()), rows: []catalog.Collection{{ID: 1}}}
	s.sources = []catalog.Source{{Collection: 1, Path: "music", IncludeSubfolders: true}}
	s.excluded = []string{"old"}
	var stats []catalog.FolderStats
	for _, path := range strings.Fields("- free free/a free/a/b music music/artist music/artist/album old old/a old/a/b") {
		stats = append(stats, catalog.FolderStats{Path: strings.TrimPrefix(path, "-"), Amount: catalog.Amount{Files: 1, Bytes: 1}})
	}
	stats[0].Files, stats[0].Bytes = 3, 3
	got, err := s.unassigned(stats, nil)
	if err != nil {
		t.Fatalf("it asks the catalog: %v", err)
	}
	if text, want := describe(got, time.Time{}), "/storage/free=1/1"; text != want {
		t.Errorf("%s, want %s", text, want)
	}
}

func TestOnlyTheLargestFolders(t *testing.T) {
	stats := []catalog.FolderStats{{}}
	for i := range maxUnassigned + 5 {
		stats = append(stats, catalog.FolderStats{Path: fmt.Sprint("f", i), Amount: catalog.Amount{Files: 1, Bytes: int64(i)}})
		stats[0].Files, stats[0].Bytes = stats[0].Files+1, stats[0].Bytes+int64(i)
	}
	got, err := (&state{storage: "/storage"}).unassigned(stats, nil)
	if err != nil || len(got.Folders) != maxUnassigned || got.More != 5 || got.Files != maxUnassigned+5 || got.Folders[0].Path != "/storage/f104" {
		t.Errorf("%d folders and %d more with %+v, first %+v, %v", len(got.Folders), got.More, got.Amount, got.Folders[0], err)
	}
	if slices.ContainsFunc(got.Folders, func(f UnassignedFolder) bool { return f.Path == "/storage/f4" }) {
		t.Error("a small folder is in the list")
	}
}
