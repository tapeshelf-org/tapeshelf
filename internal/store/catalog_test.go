package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// smallCatalog has the file 1 of 100 bytes in a directory below the root, as
// the item 1, in the pack 1 on the tape 1 and as it is on the tape 2. Both were
// read back.
func smallCatalog(t *testing.T) *Store {
	t.Helper()
	s := mustOpen(t, t.TempDir(), nil)
	err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		ctx := t.Context()
		_, err1 := q.AddCollection(ctx, gen.AddCollectionParams{State: "active", Copies: 1, Settings: "{}", Slug: "a", Name: "A", Kind: "archive", LabelName: "A"})
		err2 := q.AddRootDir(ctx, 1)
		_, err3 := q.AddDir(ctx, gen.AddDirParams{ParentID: new(int64(1)), CollectionID: 1, Name: "d"})
		_, err4 := q.AddItem(ctx, gen.AddItemParams{Dir: 2})
		_, err5 := q.AddScan(ctx, 0)
		_, err6 := q.AddContent(ctx, gen.AddContentParams{CollectionID: 1, Sha256: make([]byte, 32), Size: 100})
		_, err7 := q.AddFile(ctx, gen.AddFileParams{DirID: 2, Name: "f", ItemID: new(int64(1)), Size: 100, ContentID: new(int64(1)), ScanID: 1})
		_, err8 := q.AddPack(ctx, 1)
		err9 := q.AddPackMember(ctx, gen.AddPackMemberParams{PackID: 1, Offset: 512, ContentID: 1, FileID: 1})
		for _, tape := range []int64{7, 8} {
			if err := addTape(ctx, q, tape); err != nil {
				return err
			}
		}
		_, err10 := q.AddTapeFile(ctx, gen.AddTapeFileParams{TapeID: 1, Partition: "b", Size: 1024, PackID: new(int64(1))})
		_, err11 := q.AddTapeFile(ctx, gen.AddTapeFileParams{TapeID: 2, Partition: "b", Size: 100, ContentID: new(int64(1)), FileID: new(int64(1))})
		err12 := q.SetTapeFileVerified(ctx, gen.SetTapeFileVerifiedParams{ID: 1})
		err13 := q.SetTapeFileVerified(ctx, gen.SetTapeFileVerifiedParams{ID: 2})
		return errors.Join(err1, err2, err3, err4, err5, err6, err7, err8, err9, err10, err11, err12, err13)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// addTape adds a tape with a number such as 7 for T007, and with a volume of its own.
func addTape(ctx context.Context, q *gen.Queries, number int64) error {
	v, err1 := q.AddVolume(ctx, gen.AddVolumeParams{CollectionID: 1, Number: number})
	t, err2 := q.ReserveTape(ctx, gen.ReserveTapeParams{Prefix: "T", Number: number, Digits: 3, VolumeID: &v.ID, Copy: 1, JobID: new(int64(1))})
	code := fmt.Sprintf("T%05dL5", number)
	err3 := q.BeginTape(ctx, gen.BeginTapeParams{ID: t.ID, BegunAt: new(int64(1)), Cartridge: code, Generation: 5, Barcode: &code})
	err4 := q.FormatTape(ctx, gen.FormatTapeParams{ID: t.ID, VolumeUuid: &code, FormattedAt: new(int64(1))})
	return errors.Join(err1, err2, err3, err4)
}

// dirs.kept_files follows every change that the rule of CountGoneOnTapes looks at, also those
// that the random steps of internal/catalog do not make, one table after the other.
func TestKeptFilesFollowEveryChange(t *testing.T) {
	s := smallCatalog(t)
	// The file 2 is where the file 1 goes, with the same content, which the tape 2 has under its path.
	mustExec(t, s, `INSERT INTO files (dir_id, name, size, mtime, content_id, scan_id) VALUES (2, 'g', 100, 0, 1, 1);
		INSERT INTO contents (collection_id, sha256, size) VALUES (1, randomblob(32), 100);
		INSERT INTO tape_files (tape_id, partition, start_block, size, content_id, file_id, written_at) VALUES (2, 'b', 5, 100, 1, 2, 1);
		UPDATE tape_files SET verified_at = 1, readable = 1 WHERE id = 3`)
	for _, step := range []struct {
		change string
		want   int64
	}{
		{"UPDATE files SET nas = 1 WHERE id = 1", 1},
		{"UPDATE tape_files SET readable = 0", 0},
		{"UPDATE tape_files SET readable = 1", 1},
		{"UPDATE files SET nas = 2, moved_to = 2 WHERE id = 1", 1},
		// The tape 2 still has it under its path.
		{"UPDATE tape_files SET readable = 0 WHERE id = 1; DELETE FROM tape_files WHERE id = 1; DELETE FROM packs", 1},
		// Now nothing was written under its path, as if it had been moved before.
		{"UPDATE tape_files SET readable = 0 WHERE id = 2; DELETE FROM tape_files WHERE id = 2", 0},
		{"INSERT INTO packs (item_id) VALUES (1); INSERT INTO pack_members SELECT max(id), 0, 1, 1 FROM packs", 1},
		{"UPDATE pack_members SET file_id = 2", 0},
		{"UPDATE pack_members SET file_id = 1", 1},
		{"DELETE FROM packs", 0},
		{"INSERT INTO tape_files (tape_id, partition, start_block, size, content_id, file_id, written_at) VALUES (2, 'b', 6, 100, 1, 1, 1)", 1},
		{"UPDATE tape_files SET file_id = 2 WHERE start_block = 6", 0},
		{"UPDATE tape_files SET file_id = 1 WHERE start_block = 6", 1},
		{"DELETE FROM tape_files WHERE file_id = 1", 0},
		{"INSERT INTO past_versions (file_id, n, size, mtime, content_id) VALUES (1, 0, 100, 0, 2)", 1},
		{"UPDATE past_versions SET file_id = 2", 0},
		{"UPDATE past_versions SET file_id = 1", 1},
		{"DELETE FROM past_versions", 0},
		{"UPDATE files SET nas = 1 WHERE id = 1", 1},
		{"UPDATE files SET content_id = 2 WHERE id = 1", 0},
		{"UPDATE files SET content_id = 1 WHERE id = 1", 1},
		{"DELETE FROM files WHERE id = 1", 0},
		{"INSERT INTO files (dir_id, name, size, mtime, nas, content_id, scan_id) VALUES (2, 'h', 100, 0, 1, 1, 1)", 1},
		{"UPDATE files SET nas = 0 WHERE name = 'h'", 0},
	} {
		mustExec(t, s, step.change)
		if err := s.WriteTx(t.Context(), func(*gen.Queries) error { return nil }); err != nil { // adds the totals
			t.Fatal(err)
		}
		counted, err := gen.New(s.readers).CountGoneOnTapes(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		got := query[string](t, s.readers, "SELECT group_concat(kept_files, ' ') FROM (SELECT kept_files FROM dirs ORDER BY id)")
		rows := query[int64](t, s.readers, "SELECT count(*) FROM kept_files")
		if want := fmt.Sprintf("%d %d", step.want, step.want); got != want || counted != step.want || rows != step.want {
			t.Fatalf("after %s, the folders keep %s, the query counts %d and kept_files has %d rows; want %d", step.change, got, counted, rows, step.want)
		}
	}
}

// What would make the catalog wrong fails, whatever code tries it.
func TestTheCatalogRefuses(t *testing.T) {
	s := smallCatalog(t)
	for name, tt := range map[string]struct{ query, want string }{
		"another name for a file":       {"UPDATE files SET name = 'g'", "keeps its path"},
		"another directory for a file":  {"UPDATE files SET dir_id = 1", "keeps its path"},
		"another name for a directory":  {"UPDATE dirs SET name = 'e' WHERE id = 2", "keeps its path"},
		"a file with a missing item":    {"INSERT INTO files (dir_id, name, item_id, size, mtime, scan_id) VALUES (2, 'g', 9, 1, 1, 1)", "missing item"},
		"a missing item for a file":     {"UPDATE files SET item_id = 9", "missing item"},
		"to lose an item with files":    {"DELETE FROM items", "still has files"},
		"to lose a file on a tape":      {"DELETE FROM files", "a tape has the file"},
		"to lose a content on a tape":   {"DELETE FROM contents", "FOREIGN KEY"},
		"another member for a pack":     {"INSERT INTO pack_members VALUES (1, 9999, 1, 1)", "cannot change"},
		"a copy that was not read back": {"INSERT INTO tape_files (tape_id, partition, start_block, size, pack_id, written_at, readable) VALUES (1, 'b', 1, 1, 1, 1, 1)", "readable = 0"},
		"to lose a readable copy":       {"DELETE FROM tape_files", "readable to 0"},
		"a pack and a content in one":   {"UPDATE tape_files SET pack_id = 1, content_id = 1", "CHECK"},
		"half a hash":                   {"UPDATE contents SET sha256 = x'00'", "CHECK"},
		"a file twice":                  {"INSERT INTO files (dir_id, name, size, mtime, scan_id) VALUES (2, 'f', 1, 1, 1)", "UNIQUE"},
		"a second root":                 {"INSERT INTO dirs (collection_id, name) VALUES (1, '')", "UNIQUE"},
	} {
		if _, err := s.writer.ExecContext(t.Context(), tt.query); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, tt.want)
		}
	}
}

// What would give a tape a wrong number or a wrong place fails, whatever code
// tries it.
func TestTheLibraryRefuses(t *testing.T) {
	s := smallCatalog(t)
	err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		ctx := t.Context()
		_, err1 := q.AddCollection(ctx, gen.AddCollectionParams{State: "active", Copies: 1, Settings: "{}", Slug: "b", Name: "B", Kind: "archive", LabelName: "B"})
		v, err2 := q.AddVolume(ctx, gen.AddVolumeParams{CollectionID: 2, Number: 1})
		// The tape 3 is reserved, 4 belongs to b, 5 is full, 6 is lost, 7 was given up
		// and 8 is damaged.
		// smallCatalog has the numbers T007 and T008.
		_, err3 := q.ReserveTape(ctx, gen.ReserveTapeParams{Prefix: "T", Number: 3, Digits: 3, VolumeID: &v.ID, Copy: 2, JobID: new(int64(9))})
		return errors.Join(err1, err2, err3)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, cartridge, barcode, volume_uuid, formatted_at) VALUES (4, 'T', 4, 3, 3, 1, 1, 'C4', 'T00004L5', 'u4', 1)",
		"INSERT INTO volumes (id, collection_id, number) VALUES (15, 1, 15), (16, 1, 16), (17, 1, 17)",
		"INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, full_at) VALUES (5, 'T', 5, 3, 15, 1, 1, 'T00005L5', 'u5', 1, 1)",
		"INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, condition) VALUES (6, 'T', 6, 3, 16, 1, 1, 'T00006L5', 'u6', 1, 'lost')",
		"INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, condition) VALUES (8, 'T', 11, 3, 17, 1, 1, 'T00011L5', 'u8', 1, 'damaged')",
		"INSERT INTO tapes (id, prefix, number, digits, copy, begun_at, barcode) VALUES (7, 'T', 9, 3, 1, 1, 'T00009L5')",
	} {
		if _, err := s.writer.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	const file = "INSERT INTO tape_files (partition, start_block, size, content_id, file_id, written_at, tape_id) VALUES ('b', 9, 1, 1, 1, 1, "
	const pack = "INSERT INTO tape_files (partition, start_block, size, pack_id, written_at, tape_id) VALUES ('b', 9, 1, 1, 1, "
	const add = "INSERT INTO tapes (prefix, number, digits, volume_id, copy, job_id) VALUES "
	for name, tt := range map[string]struct{ query, want string }{
		"a number twice":                     {add + "('T', 7, 3, 3, 3, 10)", "UNIQUE"},
		"a number twice, with other digits":  {add + "('T', 7, 4, 3, 3, 10)", "UNIQUE"},
		"the number of a failed format":      {add + "('T', 9, 3, 3, 3, 10)", "UNIQUE"},
		"a second number for a job":          {add + "('T', 10, 3, 3, 3, 9)", "UNIQUE"},
		"a copy twice":                       {add + "('T', 10, 3, 3, 1, 10)", "UNIQUE"},
		"a missing volume":                   {add + "('T', 10, 3, 99, 1, 10)", "FOREIGN KEY"},
		"a number that nobody reserved":      {"INSERT INTO tapes (prefix, number, digits, volume_id, copy) VALUES ('T', 10, 3, 3, 3)", "CHECK"},
		"a volume before the tape was begun": {"UPDATE tapes SET volume_uuid = 'x', formatted_at = 1 WHERE id = 3", "CHECK"},
		"to free a used number":              {"DELETE FROM tapes WHERE id = 7", "never used again"},
		"to forget that it is used":          {"UPDATE tapes SET begun_at = NULL, barcode = NULL, job_id = 9 WHERE id = 7", "keeps its number"},
		"to delete a tape":                   {"DELETE FROM tapes WHERE id = 1", "never used again"},
		"another number for a tape":          {"UPDATE tapes SET number = 99 WHERE id = 1", "keeps its number"},
		"another barcode for a tape":         {"UPDATE tapes SET barcode = 'T00099L5' WHERE id = 1", "keeps its number"},
		"another volume for a tape":          {"UPDATE tapes SET volume_id = 3 WHERE id = 1", "keeps its number"},
		"another volume on the cartridge":    {"UPDATE tapes SET volume_uuid = 'x' WHERE id = 1", "keeps its number"},
		"one cartridge for two tapes":        {"INSERT INTO tapes (prefix, number, digits, volume_id, copy, begun_at, cartridge, barcode, volume_uuid, formatted_at) VALUES ('T', 10, 3, 3, 3, 1, 'C4', 'T00010L5', 'u9', 1)", "UNIQUE"},
		"to delete a volume with a tape":     {"DELETE FROM volumes WHERE id = 3", "FOREIGN KEY"},
		"a collection with a tape":           {"DELETE FROM collections WHERE id = 2", "FOREIGN KEY"},
		"a file on no tape":                  {file + "99)", "does not exist"},
		"a file on a reserved tape":          {file + "3)", "does not exist"},
		"a file on a full tape":              {file + "5)", "is full"},
		"a file on a lost tape":              {file + "6)", "does not count"},
		"a file on a damaged tape":           {file + "8)", "does not count"},
		"a file on a tape that failed":       {file + "7)", "does not exist"},
		"a file of another collection":       {file + "4)", "two collections"},
		"a pack of another collection":       {pack + "4)", "two collections"},
		"to move a file to another tape":     {"UPDATE tape_files SET tape_id = 2 WHERE tape_id = 1", "stays there"},
	} {
		if _, err := s.writer.ExecContext(t.Context(), tt.query); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, tt.want)
		}
	}
}

// A check adds files of a damaged tape if the catalog may lack some of them. They do not count, also not after
// they were read back.
func TestFilesOfADamagedTape(t *testing.T) {
	s := smallCatalog(t)
	mustExec(t, s, `UPDATE tapes SET condition = 'damaged' WHERE id = 1;
		INSERT INTO recovery_tapes (volume_uuid, state, since) SELECT volume_uuid, 'damaged', 1 FROM tapes WHERE id <= 2;
		UPDATE tapes SET condition = 'lost' WHERE id = 2`)
	add := func(tape, block int64) (id int64, err error) {
		return id, s.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
			id, err = q.AddTapeFile(t.Context(), gen.AddTapeFileParams{TapeID: tape, Partition: "b", StartBlock: block, Size: 100, ContentID: new(int64(1)), FileID: new(int64(1))})
			if err != nil {
				return err
			}
			return q.SetTapeFileVerified(t.Context(), gen.SetTapeFileVerifiedParams{ID: id, At: new(int64(5))})
		})
	}
	id, err := add(1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if got := query[string](t, s.readers, fmt.Sprintf("SELECT readable || ' ' || verified_at FROM tape_files WHERE id = %d", id)); got != "0 5" {
		t.Errorf("the file is %q, want one that was read back and does not count", got)
	}
	if _, err := add(2, 50); err == nil || !strings.Contains(err.Error(), "does not count") {
		t.Errorf("a file on a lost tape: %v", err)
	}
}

func TestWriteTxAddsTheTotals(t *testing.T) {
	s := smallCatalog(t)
	// check compares the totals of the root, the directory and the item.
	check := func(when, want string) {
		t.Helper()
		const totals = "files || ' ' || bytes || ' ' || waiting_files || ' ' || waiting_bytes || ' ' || gone_files"
		for _, from := range []string{"dirs WHERE id = 1", "dirs WHERE id = 2", "items"} {
			if got := query[string](t, s.readers, "SELECT "+totals+" FROM "+from); got != want {
				t.Errorf("%s, %s: %s, want %s", when, from, got, want)
			}
		}
		if n := query[int](t, s.readers, "SELECT count(*) FROM total_changes"); n != 0 {
			t.Errorf("%s: %d changes are left", when, n)
		}
	}
	set := func(readable ...int64) func(*gen.Queries) error {
		return func(q *gen.Queries) error {
			for i, value := range readable {
				if err := q.SetTapeFileReadable(t.Context(), gen.SetTapeFileReadableParams{Readable: value, ID: int64(i + 1)}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	check("at first", "1 100 0 0 0")
	if err := s.WriteTx(t.Context(), set(0)); err != nil {
		t.Fatal(err)
	}
	check("one copy less", "1 100 0 0 0")
	if err := s.WriteTx(t.Context(), set(0, 0)); err != nil {
		t.Fatal(err)
	}
	check("no copy", "1 100 1 100 0")

	stop := errors.New("stop")
	err := s.WriteTx(t.Context(), func(q *gen.Queries) error { return errors.Join(set(1, 1)(q), stop) })
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	check("after a rollback", "1 100 1 100 0")
}
