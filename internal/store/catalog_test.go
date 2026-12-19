package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// smallCatalog has the file 1 of 100 bytes in a directory below the root, as
// the item 1, in the pack 1 on the tape 7 and as it is on the tape 8. Both were
// read back.
func smallCatalog(t *testing.T) *Store {
	t.Helper()
	s := mustOpen(t, t.TempDir(), nil)
	err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		ctx := t.Context()
		_, err1 := q.AddCollection(ctx, gen.AddCollectionParams{State: "active", Copies: 1, Settings: "{}", Slug: "a", Name: "A", Kind: "archive", LabelName: "A"})
		err2 := q.AddRootDir(ctx, 1)
		_, err3 := q.AddDir(ctx, gen.AddDirParams{ParentID: new(int64(1)), CollectionID: 1, Name: "d"})
		_, err4 := q.AddItem(ctx, gen.AddItemParams{CollectionID: 1, DirID: 2})
		_, err5 := q.AddScan(ctx, 0)
		_, err6 := q.AddContent(ctx, gen.AddContentParams{CollectionID: 1, Sha256: make([]byte, 32), Size: 100})
		_, err7 := q.AddFile(ctx, gen.AddFileParams{DirID: 2, Name: "f", ItemID: new(int64(1)), Size: 100, ContentID: new(int64(1)), ScanID: 1})
		_, err8 := q.AddPack(ctx, 1)
		err9 := q.AddPackMember(ctx, gen.AddPackMemberParams{PackID: 1, Offset: 512, ContentID: 1, FileID: 1})
		_, err10 := q.AddTapeFile(ctx, gen.AddTapeFileParams{TapeID: 7, Partition: "b", Size: 1024, PackID: new(int64(1))})
		_, err11 := q.AddTapeFile(ctx, gen.AddTapeFileParams{TapeID: 8, Partition: "b", Size: 100, ContentID: new(int64(1)), FileID: new(int64(1))})
		err12 := q.SetTapeFileVerified(ctx, gen.SetTapeFileVerifiedParams{ID: 1})
		err13 := q.SetTapeFileVerified(ctx, gen.SetTapeFileVerifiedParams{ID: 2})
		return errors.Join(err1, err2, err3, err4, err5, err6, err7, err8, err9, err10, err11, err12, err13)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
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
		"a copy that was not read back": {"INSERT INTO tape_files (tape_id, partition, start_block, size, pack_id, written_at, readable) VALUES (9, 'b', 1, 1, 1, 1, 1)", "readable = 0"},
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

func TestPreparedStatements(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	err := inTx(t.Context(), s.writer, func(tx *sql.Tx) error {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := prepare(tx, true)
		for i := range 3 {
			if _, err := p.ExecContext(ctx, "INSERT INTO scans (started_at) VALUES (?)", i); err != nil {
				return err
			}
			var n int
			if err := p.QueryRowContext(ctx, "SELECT count(*) FROM scans").Scan(&n); err != nil || n != i+1 {
				t.Errorf("%d rows, %v, want %d", n, err, i+1)
			}
			rows, err := p.QueryContext(ctx, "SELECT id FROM scans WHERE started_at = ?", i)
			if err != nil {
				return err
			}
			if !rows.Next() {
				t.Errorf("row %d is missing", i)
			}
			if err := rows.Close(); err != nil {
				return err
			}
			// A query that cannot be compiled says so each time.
			if err := p.QueryRowContext(ctx, "SELECT x FROM scans").Scan(&n); err == nil || !strings.Contains(err.Error(), "no such column") {
				t.Errorf("time %d: %v", i, err)
			}
		}
		cancel()
		if _, err := p.ExecContext(ctx, "INSERT INTO scans (started_at) VALUES (?)", 9); !errors.Is(err, context.Canceled) {
			t.Errorf("after cancelling: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}
