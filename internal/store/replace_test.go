package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// setting reads one through the queries of the application, whose statements are prepared
// and kept.
func setting(t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.Read().ListSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, r := range rows {
		all += r.Key + "=" + r.Value + " "
	}
	return all
}

func store(t *testing.T, s *Store, key, value string) {
	t.Helper()
	if err := s.WriteTx(t.Context(), func(q *gen.Queries) error { return set(t.Context(), q, key, value) }); err != nil {
		t.Fatal(err)
	}
}

// candidate returns the path of a closed database.
func candidate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	s := mustOpen(t, dir, nil)
	store(t, s, "new", "1")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, FileName)
}

func TestReplace(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir, nil)
	store(t, s, "old", "1")
	if got := setting(t, s); got != "old=1 " {
		t.Fatalf("before: %q", got)
	}
	from := candidate(t)
	if err := s.Replace(t.Context(), from); err != nil {
		t.Fatal(err)
	}
	if got := setting(t, s); got != "new=1 " {
		t.Errorf("after: %q", got)
	}
	store(t, s, "later", "1") // the same connections go on
	if got := setting(t, s); got != "later=1 new=1 " {
		t.Errorf("after the next write: %q", got)
	}
	if got := query[string](t, s.readers, "PRAGMA journal_mode"); got != "wal" {
		t.Errorf("the journal mode is %q", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := setting(t, mustOpen(t, dir, nil)); got != "later=1 new=1 " {
		t.Errorf("after opening it again: %q", got)
	}
}

// A power cut while the new content is written leaves a part of it in the log. Whatever part
// that is, the database has the old content until all of it is there.
func TestReplaceSurvivesAPowerCut(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir, nil)
	store(t, s, "old", "1")
	if _, err := s.writer.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	// A reader keeps the log from being emptied.
	err = s.ReadTx(t.Context(), func(q *gen.Queries) error {
		if _, err := q.ListSettings(t.Context()); err != nil {
			return err
		}
		if err := s.Replace(t.Context(), candidate(t)); err != nil {
			return err
		}
		rows, err := q.ListSettings(t.Context())
		if err == nil && (len(rows) != 1 || rows[0].Key != "old") {
			t.Errorf("a reader that has begun before sees %v", rows)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, FileName+"-wal"))
	if err != nil {
		t.Fatal(err)
	}
	if len(log) < 100*4096 {
		t.Fatalf("the log has only %d bytes", len(log))
	}
	for _, cut := range []int{0, 10_000, len(log) / 2, len(log) - 1, len(log)} {
		dir := t.TempDir()
		err := errors.Join(os.WriteFile(filepath.Join(dir, FileName), before, 0o600), os.WriteFile(filepath.Join(dir, FileName+"-wal"), log[:cut], 0o600))
		if err != nil {
			t.Fatal(err)
		}
		want := "old=1 "
		if cut == len(log) {
			want = "new=1 "
		}
		after := mustOpen(t, dir, nil)
		if got := setting(t, after); got != want {
			t.Errorf("after %d of %d bytes: %q, want %q", cut, len(log), got, want)
		}
		if got := query[string](t, after.readers, "PRAGMA integrity_check"); got != "ok" {
			t.Errorf("after %d of %d bytes: %s", cut, len(log), got)
		}
	}
}

func TestReplaceFailsWithoutAChange(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	store(t, s, "old", "1")
	nonsense := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(nonsense, []byte("this is not a database, whatever its name says, and it is long enough to have a header of one"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{nonsense, nonsense + "-missing"} {
		if err := s.Replace(t.Context(), path); err == nil {
			t.Errorf("%s: there is no error", path)
		}
		store(t, s, "old", "2")
		if got := setting(t, s); got != "old=2 " {
			t.Errorf("%s: %q", path, got)
		}
	}
}

func TestOpenCopy(t *testing.T) {
	s := smallCatalog(t)
	copied := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		if err := s.CopyForTape(t.Context(), filepath.Join(dir, FileName)); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	change := func(t *testing.T, dir, statement string) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(dir, FileName))
		if err == nil {
			_, err = db.Exec(statement)
		}
		if err := errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
	}
	for name, test := range map[string]struct {
		make func(t *testing.T) string
		want error
	}{
		"as it was written": {copied, nil},
		"damaged": {func(t *testing.T) string {
			dir := copied(t)
			f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.WriteAt(make([]byte, 50_000), 100_000)
			if err := errors.Join(err, f.Close()); err != nil {
				t.Fatal(err)
			}
			return dir
		}, ErrDamaged},
		"cut off": {func(t *testing.T) string {
			dir := copied(t)
			if err := os.Truncate(filepath.Join(dir, FileName), 100_000); err != nil {
				t.Fatal(err)
			}
			return dir
		}, ErrDamaged},
		"no database": {func(t *testing.T) string {
			dir := t.TempDir()
			f, err := os.Create(filepath.Join(dir, FileName))
			if err == nil {
				_, err = io.WriteString(f, fmt.Sprintf("%4096s", "nonsense"))
			}
			if err := errors.Join(err, f.Close()); err != nil {
				t.Fatal(err)
			}
			return dir
		}, ErrDamaged},
		"newer": {func(t *testing.T) string {
			dir := copied(t)
			change(t, dir, "INSERT INTO schema_migrations VALUES ('209901010000_later', 'x', 1)")
			return dir
		}, ErrNewerDatabase},
		"with a trigger": {func(t *testing.T) string {
			dir := copied(t)
			change(t, dir, "CREATE TRIGGER bad AFTER INSERT ON jobs BEGIN DELETE FROM files; END")
			return dir
		}, ErrForeign},
		"without an index": {func(t *testing.T) string {
			dir := copied(t)
			change(t, dir, "DROP INDEX tapes_by_job")
			return dir
		}, ErrForeign},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := OpenCopy(t.Context(), test.make(t))
			if !errors.Is(err, test.want) {
				t.Errorf("the error is %v, want %v", err, test.want)
			}
			if got != nil {
				if err := got.Close(); err != nil {
					t.Error(err)
				}
			}
		})
	}

	t.Run("with a token", func(t *testing.T) {
		dir := copied(t)
		change(t, dir, "INSERT INTO tokens VALUES ('tok_1', 'theirs', 'admin', x'00', 1, 1)")
		got, err := OpenCopy(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		if n := query[int](t, got.readers, "SELECT count(*) FROM tokens"); n != 0 {
			t.Errorf("the copy brings %d tokens", n)
		}
	})
}
