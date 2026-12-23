package store

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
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

// A catalog from before chains could have several tapes keeps everything. Each tape for snapshots is a
// chain of its own then, and each snapshot needs only the tape that has it.
func TestOldSnapshotsNeedTheirOwnTape(t *testing.T) {
	const added = "_add_chains_of_tapes.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	names := slices.Sorted(maps.Keys(before))
	at := slices.IndexFunc(names, func(name string) bool { return strings.HasSuffix(name, added) })
	if at < 0 {
		t.Fatalf("there is no migration %s", added)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= names[at] })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	// The snapshots 1 to 3 are complete, and the job 9 is about to finish number 4 and works on 5 of
	// another collection. T1 and T2 are the chains of copy 1 and T3 is copy 2, which lacks the file
	// b of the first snapshot and has the others, c in a pack. T4 has been formatted and
	// has no snapshot. T5 is reserved, and T6 has games. T7 is
	// copy 3, which has only the file a of the first snapshot, and is lost. The numbers of the tapes in the catalog are
	// from 11 on, so that nothing fits by chance.
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, created_at, settings) VALUES (1, 'docs', 'Docs', 'snapshot', 'Docs', 0, '{"snapshot":{"every_months":6}}'),
			(2, 'games', 'Games', 'archive', 'Games', 0, '{}'), (3, 'code', 'Code', 'snapshot', 'Code', 0, '{}');
		INSERT INTO volumes (id, collection_id, number) VALUES (1, 1, 1), (2, 1, 2), (3, 2, 1), (4, 3, 1), (5, 3, 2);
		INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, condition) VALUES
			(11, 'T', 1, 3, 1, 1, 0, 'T00001L5', 'u1', 0, 'lost'), (12, 'T', 2, 3, 2, 1, 0, 'T00002L5', 'u2', 0, 'ok'), (13, 'T', 3, 3, 1, 2, 0, 'T00003L5', 'u3', 0, 'ok'),
			(14, 'T', 4, 3, 4, 1, 0, 'T00004L5', 'u4', 0, 'ok'), (16, 'T', 6, 3, 3, 1, 0, 'T00006L5', 'u6', 0, 'ok'), (17, 'T', 7, 3, 1, 3, 0, 'T00007L5', 'u7', 0, 'ok');
		INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, job_id) VALUES (15, 'T', 5, 3, 5, 1, 9);
		INSERT INTO scans (id, started_at) VALUES (1, 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'd'), (3, NULL, 2, ''), (4, NULL, 3, '');
		INSERT INTO items (id, collection_id, dir_id, name) VALUES (1, 1, 2, '');
		INSERT INTO contents (id, collection_id, sha256, size) VALUES (1, 1, zeroblob(32), 100), (2, 1, randomblob(32), 20), (3, 1, randomblob(32), 3);
		INSERT INTO files (id, dir_id, item_id, name, size, mtime, n, nas, scan_id, content_id) VALUES (1, 2, 1, 'a', 100, 0, 1, 0, 1, 1), (2, 2, 1, 'b', 20, 0, 1, 0, 1, 2), (3, 2, 1, 'c', 3, 0, 1, 0, 1, 3);
		INSERT INTO packs (id, item_id) VALUES (1, 1);
		INSERT INTO pack_members (pack_id, offset, content_id, file_id) VALUES (1, 512, 3, 3);
		INSERT INTO tape_files (tape_id, partition, start_block, size, content_id, file_id, written_at) VALUES (13, 'b', 5, 100, 1, 1, 1), (17, 'b', 5, 100, 1, 1, 1);
		INSERT INTO tape_files (tape_id, partition, start_block, size, pack_id, written_at) VALUES (13, 'b', 6, 1000, 1, 1);
		UPDATE tape_files SET verified_at = 1, readable = 1;
		UPDATE tapes SET condition = 'lost' WHERE id = 17;
		UPDATE tape_files SET readable = 0 WHERE tape_id = 17;
		INSERT INTO snapshots (id, collection_id, job_id, taken_at, volume_id, full, files) VALUES (1, 1, NULL, 10, 1, 1, 3), (2, 1, NULL, 20, 1, 0, 2), (3, 1, NULL, 30, 2, 1, 0), (4, 1, 9, 40, 2, 0, 1), (5, 3, 9, 50, NULL, 0, 0);
		INSERT INTO snapshot_changes (file_id, snapshot_id, state, content_id, size, mtime) VALUES (1, 1, 0, 1, 100, 0), (2, 1, 0, 2, 20, 0), (3, 1, 0, 3, 3, 0),
			(2, 2, 1, NULL, 20, 0), (1, 3, 1, NULL, 100, 0), (3, 3, 1, NULL, 3, 0), (3, 4, 0, 3, 3, 0);
		INSERT INTO snapshot_folders (dir_id, snapshot_id, files, bytes, new, new_bytes, changed, changed_bytes, was_bytes, deleted, deleted_bytes, left_out)
			SELECT d.id, s.id, f.files, f.bytes, 0, 0, 0, 0, 0, 0, 0, 0 FROM (SELECT 1 AS id UNION SELECT 2) d, snapshots s
			JOIN (SELECT 1 AS id, 3 AS files, 123 AS bytes UNION SELECT 2, -1, -20 UNION SELECT 3, -2, -103 UNION SELECT 4, 1, 3) f ON f.id = s.id;
		INSERT INTO snapshot_copies (snapshot_id, tape_id, job_id, full, bytes, lacks) VALUES (1, 13, NULL, 1, 103, 1), (2, 13, NULL, 0, 3, 0), (1, 17, NULL, 1, 100, 2)`)
	rows := func(s *Store) (all []string) {
		for _, table := range []string{"collections", "volumes", "files", "contents", "tape_files", "snapshots", "snapshot_changes", "snapshot_folders", "snapshot_copies"} {
			all = append(all, table+" "+query[string](t, s.readers, "SELECT CAST(count(*) AS TEXT) FROM "+table))
		}
		return append(all, query[string](t, s.readers, "SELECT group_concat(concat_ws(' ', id, number, volume_id, copy, condition, volume_uuid, job_id, settings), ', ') FROM tapes, (SELECT settings FROM collections WHERE id = 1)"),
			query[string](t, s.readers, "SELECT group_concat(concat_ws(' ', id, collection_id, job_id, taken_at, volume_id, full, files), ', ') FROM snapshots"))
	}
	had := rows(s)
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	if has := rows(s); !slices.Equal(has, had) {
		t.Errorf("the catalog has\n%s\nand had\n%s", strings.Join(has, "\n"), strings.Join(had, "\n"))
	}
	if got, want := query[string](t, s.readers, "SELECT group_concat(id || ' in ' || ifnull(chain, 'none'), ', ') FROM (SELECT * FROM tapes ORDER BY id)"),
		"11 in 11, 12 in 12, 13 in 13, 14 in 14, 15 in none, 16 in none, 17 in 17"; got != want {
		t.Errorf("the tapes are %s, want %s", got, want)
	}
	needs := query[string](t, s.readers, "SELECT group_concat(concat_ws(' ', snapshot_id, tape_id, needs, files, bytes), ', ') FROM (SELECT * FROM snapshot_needs ORDER BY tape_id, snapshot_id)")
	if want := "1 11 11 3 123, 2 11 11 2 103, 3 12 12 0 0, 4 12 12 1 3, 1 13 13 2 103, 2 13 13 2 103, 1 17 17 1 100"; needs != want {
		t.Errorf("the snapshots need %s, want %s", needs, want)
	}
	// With a snapshot, its rows go.
	mustExec(t, s, "DELETE FROM snapshots WHERE id = 1")
	if n := query[int](t, s.readers, "SELECT count(*) FROM snapshot_needs"); n != 4 {
		t.Errorf("without a snapshot, there are %d rows, want 4", n)
	}
}

func equal(column string, value int64) string { return column + " = " + strconv.FormatInt(value, 10) }
