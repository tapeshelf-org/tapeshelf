package store

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// A collection of snapshots can have millions of files, and other collections many more.
func TestSnapshotQueryPlans(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	queries := generated(t, "snapshots")
	if len(queries) < 10 {
		t.Fatalf("there are only %d queries", len(queries))
	}
	for name, text := range queries {
		for _, step := range plan(t, s, text) {
			// There is no index for the folders of a collection, because only these queries would use
			// it, a few times for each snapshot. Some of the others have one row for each snapshot,
			// collection or tape. The rest are no tables: the folders found so far, their first
			// one, the few tapes that have one file, the sums of folders, and a part of the files of one.
			known := []string{"SCAN d", "SCAN snapshot_skips", "SCAN snapshot_copies", "SCAN snapshot_holds", "SCAN snapshot_tapes", "SCAN tapes", "SCAN tree", "SCAN CONSTANT ROW", "SCAN has", "SCAN up", "SCAN f"}
			if strings.Contains(step, "SCAN") && !strings.HasPrefix(step, "SCAN snapshots") && !slices.Contains(known, step) {
				t.Errorf("%s: %s", name, step)
			}
			// All files of the tape again for each file of the snapshot. With 300,000 files, that
			// never came to an end.
			if strings.Contains(step, "tape_files_by_position") {
				t.Errorf("%s: %s", name, step)
			}
		}
	}
}

// What the lists of a snapshot need, because a folder can have very many files.
func TestPlansOfTheListsOfASnapshot(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	queries := generated(t, "snapshots")
	for name, want := range map[string][]string{
		"ListDirsAsOf":          {"dirs_by_name (parent_id=? AND name>?)", "s USING PRIMARY KEY (dir_id=? AND snapshot_id<?)"},
		"GetDirAsOf":            {"s USING PRIMARY KEY (dir_id=? AND snapshot_id<?)"},
		"ListDifferencesIn":     {"files_by_name (dir_id=? AND name>?)", "c USING PRIMARY KEY (file_id=? AND snapshot_id=?)"},
		"GetFileNameAhead":      {"files_by_name (dir_id=? AND name>?)"},
		"ListDifferencesBelow":  {"snapshot_changes_by_snapshot (snapshot_id=? AND file_id>?)", "SEARCH f USING INTEGER PRIMARY KEY (rowid=?)"},
		"ListDifferencesInTree": {"files_by_name (dir_id=?)", "c USING PRIMARY KEY (file_id=? AND snapshot_id=?)"},
		"ListDifferencesOf":     {"SEARCH f USING INTEGER PRIMARY KEY (rowid=?)", "c USING PRIMARY KEY (file_id=? AND snapshot_id=?)"},
		"SumSnapshotFolders":    {"snapshot_changes_by_snapshot (snapshot_id=?)"},
	} {
		steps := strings.Join(plan(t, s, queries[name]), "\n")
		for _, part := range want {
			if !strings.Contains(steps, part) {
				t.Errorf("%s does not use %s:\n%s", name, part, steps)
			}
		}
		// A list by name that is sorted reads everything first.
		if strings.HasPrefix(name, "ListDifferencesIn") && strings.Contains(steps, "TEMP B-TREE") {
			t.Errorf("%s sorts:\n%s", name, steps)
		}
	}
}

// The snapshots from before there were sums of their folders get them, as a new one does.
func TestOldSnapshotsGetTheSumsOfTheirFolders(t *testing.T) {
	const first = "_add_snapshot_folders.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	name := slices.IndexFunc(slices.Sorted(maps.Keys(before)), func(name string) bool { return strings.HasSuffix(name, first) })
	if name < 0 {
		t.Fatalf("there is no migration %s", first)
	}
	from := slices.Sorted(maps.Keys(before))[name]
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= from })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	// Three complete snapshots, and one that its job is working on. The file c was left out of the
	// first one, d is deleted, and e is left out of the third.
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'snapshot', 'C', 0);
		INSERT INTO volumes (id, collection_id, number) VALUES (1, 1, 1);
		INSERT INTO scans (id, started_at) VALUES (1, 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'a'), (3, 2, 1, 'b'), (4, 1, 1, 'same');
		INSERT INTO files (id, dir_id, name, size, mtime, n, nas, scan_id) VALUES (1, 2, 'a', 1, 0, 1, 0, 1), (2, 3, 'b', 1, 0, 1, 0, 1),
			(3, 3, 'c', 1, 0, 1, 0, 1), (4, 2, 'd', 1, 0, 1, 1, 1), (5, 4, 'e', 1, 0, 1, 0, 1);
		INSERT INTO snapshots (id, collection_id, job_id, taken_at, volume_id) VALUES (1, 1, NULL, 10, 1), (2, 1, NULL, 20, 1), (3, 1, NULL, 30, 1), (4, 1, 9, 40, NULL);
		INSERT INTO snapshot_changes (file_id, snapshot_id, state, size, mtime) VALUES (1, 1, 0, 100, 0), (2, 1, 0, 200, 0), (3, 1, 2, 300, 0), (4, 1, 0, 400, 0), (5, 1, 0, 500, 0),
			(1, 2, 0, 110, 0), (3, 2, 0, 310, 0), (4, 2, 1, 400, 0), (4, 3, 0, 420, 0), (5, 3, 2, 500, 0), (1, 4, 1, 110, 0)`)
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	got := query[string](t, s.readers, `SELECT group_concat(concat_ws(' ', snapshot_id, dir_id, files, bytes, new, new_bytes, changed, changed_bytes, was_bytes, deleted, deleted_bytes, left_out), '; ')
		FROM (SELECT * FROM snapshot_folders ORDER BY snapshot_id, dir_id)`)
	want := strings.Join([]string{
		"1 1 4 1200 4 1200 0 0 0 0 0 1", "1 2 3 700 3 700 0 0 0 0 0 1", "1 3 1 200 1 200 0 0 0 0 0 1", "1 4 1 500 1 500 0 0 0 0 0 0",
		"2 1 0 -80 0 0 2 420 100 1 400 0", "2 2 0 -80 0 0 2 420 100 1 400 0", "2 3 1 310 0 0 1 310 0 0 0 0",
		"3 1 0 -80 1 420 0 0 0 0 0 1", "3 2 1 420 1 420 0 0 0 0 0 0", "3 4 -1 -500 0 0 0 0 0 0 0 1",
	}, "; ")
	if got != want {
		t.Errorf("the sums are\n%s\nwant\n%s", strings.ReplaceAll(got, "; ", "\n"), strings.ReplaceAll(want, "; ", "\n"))
	}
	rows := 0
	for id := int64(1); id <= 3; id++ {
		sums, err := gen.New(s.readers).SumSnapshotFolders(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range sums {
			rows++
			if n := query[int](t, s.readers, "SELECT count(*) FROM snapshot_folders WHERE "+strings.Join([]string{
				equal("snapshot_id", id), equal("dir_id", r.DirID), equal("files", r.Files), equal("bytes", r.Bytes), equal("new", r.New), equal("new_bytes", r.NewBytes),
				equal("changed", r.Changed), equal("changed_bytes", r.ChangedBytes), equal("was_bytes", r.WasBytes), equal("deleted", r.Deleted),
				equal("deleted_bytes", r.DeletedBytes), equal("left_out", r.LeftOut),
			}, " AND ")); n != 1 {
				t.Errorf("a new snapshot would get other sums: %d, %+v", id, r)
			}
		}
	}
	if rows != 10 {
		t.Errorf("a new snapshot would get %d rows", rows)
	}
}

func equal(column string, value int64) string { return column + " = " + strconv.FormatInt(value, 10) }
