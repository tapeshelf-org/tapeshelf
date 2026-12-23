package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"modernc.org/sqlite"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// testMigrations returns the real migrations and the given ones. The names of
// the test migrations start with 9, so they come last.
func testMigrations(t *testing.T, extra map[string]string) fs.FS {
	t.Helper()
	files := fstest.MapFS{}
	entries, err := embedded.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		content, err := embedded.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = &fstest.MapFile{Data: content}
	}
	for name, content := range extra {
		files[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return files
}

// template returns the content of an empty database with the real migrations.
// Applying them takes most of a second with the race detector. storetest has the
// same for other packages, but it imports this one.
var template = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "tapeshelf-store")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	s, err := Open(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	// After this, the database is one file without a log.
	if err := s.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, FileName))
})

// mustOpen opens the store in dir with the real migrations and the given ones. If
// there is none, it gets the real ones from the template. A test about migrations
// that run in a new database calls Open or open.
func mustOpen(t *testing.T, dir string, extra map[string]string) *Store {
	t.Helper()
	name := filepath.Join(dir, FileName)
	if _, err := os.Stat(name); errors.Is(err, fs.ErrNotExist) {
		content, err := template()
		if err != nil {
			t.Fatalf("create the template database: %v", err)
		}
		if err := os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := open(t.Context(), dir, testMigrations(t, extra))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// mustFail opens the store in dir and returns the error.
func mustFail(t *testing.T, dir string, extra map[string]string) error {
	t.Helper()
	s, err := open(t.Context(), dir, testMigrations(t, extra))
	if err == nil {
		s.Close()
		t.Fatal("open succeeded, want an error")
	}
	return err
}

func mustClose(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func mustExec(t *testing.T, s *Store, query string) {
	t.Helper()
	if _, err := s.writer.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

// query returns the single value that a query selects.
func query[T any](t *testing.T, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, q string) T {
	t.Helper()
	var v T
	if err := db.QueryRowContext(t.Context(), q).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func appliedNames(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.Read().ListMigrations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
	}
	return names
}

func TestOpenCreatesAndMigratesADatabaseInWALMode(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	if mode := query[string](t, s.readers, "PRAGMA journal_mode"); mode != "wal" {
		t.Errorf("journal mode = %q, want wal", mode)
	}
	real, err := loadMigrations(testMigrations(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := appliedNames(t, s); len(got) == 0 || len(got) != len(real) {
		t.Errorf("applied migrations = %v, want all %d", got, len(real))
	}
	if err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "k", Value: "v"})
	}); err != nil {
		t.Errorf("write a setting: %v", err)
	}

	mustClose(t, s)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != "catalog.db" {
		t.Errorf("files after Close = %v, want only catalog.db", files)
	}
}

func TestOpenTwiceChangesNothing(t *testing.T) {
	dir := t.TempDir()
	mustClose(t, mustOpen(t, dir, nil))
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	mustClose(t, mustOpen(t, dir, nil))
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, after) {
		t.Error("the second Open changed the database file")
	}
}

// Every new connection reads the whole schema, which takes most of the time of Open.
func TestOpenNeedsOneConnectionIfNothingIsMissing(t *testing.T) {
	dir := t.TempDir()
	mustClose(t, mustOpen(t, dir, nil))
	mustOpenPreviews(t, dir).Close()
	opened := 0
	sqlite.RegisterConnectionHook(func(_ sqlite.ExecQuerierContext, dsn string) error {
		if strings.Contains(dsn, dir) {
			opened++
		}
		return nil
	})
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if opened != 1 {
		t.Errorf("Open made %d connections, want 1", opened)
	}
	opened = 0
	mustOpenPreviews(t, dir)
	if opened != 1 {
		t.Errorf("OpenPreviews made %d connections, want 1", opened)
	}
}

func TestOpenRefusesANewerDatabaseAndLeavesItUsable(t *testing.T) {
	newer := map[string]string{"900001010000_new.sql": "CREATE TABLE new (a INTEGER) STRICT;"}
	dir := t.TempDir()
	s := mustOpen(t, dir, newer)
	mustExec(t, s, "INSERT INTO new VALUES (7)")
	mustClose(t, s)

	err := mustFail(t, dir, nil)
	if !errors.Is(err, ErrNewerDatabase) || !strings.Contains(err.Error(), "900001010000_new") {
		t.Errorf("error = %v, want ErrNewerDatabase that names the migration", err)
	}

	s = mustOpen(t, dir, newer)
	if got := query[int](t, s.readers, "SELECT a FROM new"); got != 7 {
		t.Errorf("row after the refusal = %d, want 7", got)
	}
}

// Two branches add migrations, and the one with the earlier time is merged last.
func TestAMigrationThatArrivesLateIsApplied(t *testing.T) {
	const early, late = "900001010000_early.sql", "900002020000_late.sql"
	migrations := map[string]string{late: "CREATE TABLE late (a INTEGER) STRICT;"}
	dir := t.TempDir()
	s := mustOpen(t, dir, migrations)
	mustExec(t, s, "INSERT INTO late VALUES (7)")
	mustClose(t, s)

	migrations[early] = "CREATE TABLE early (a INTEGER) STRICT;"
	s = mustOpen(t, dir, migrations)
	if got := query[int](t, s.readers, "SELECT a FROM late"); got != 7 {
		t.Errorf("row of the later migration = %d, want 7", got)
	}
	if got := query[int](t, s.readers, "SELECT count(*) FROM early"); got != 0 {
		t.Errorf("rows of the earlier migration = %d, want 0", got)
	}

	// A new database gets the same migrations.
	fresh, err := open(t.Context(), t.TempDir(), testMigrations(t, migrations))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if got, want := appliedNames(t, s), appliedNames(t, fresh); !slices.Equal(got, want) {
		t.Errorf("applied = %v, want %v as in a new database", got, want)
	}
}

func TestAFailedMigrationChangesNothing(t *testing.T) {
	existing := map[string]string{"900001010000_probe.sql": "CREATE TABLE probe (a INTEGER PRIMARY KEY) STRICT; INSERT INTO probe VALUES (7);"}
	for name, broken := range map[string]string{
		"SQL error":           "UPDATE probe SET a = 8; CREATE TABLE half (a INTEGER); SELECT no_such_function();",
		"missing row":         "CREATE TABLE half (a INTEGER REFERENCES probe (a)) STRICT; INSERT INTO half VALUES (99);",
		"misspelt column":     `UPDATE probe SET a = 8; DELETE FROM probe WHERE "aa" = 'aa';`,
		"constraint violated": "UPDATE probe SET a = 8; CREATE TABLE half (a INTEGER NOT NULL); INSERT INTO half VALUES (NULL);",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mustClose(t, mustOpen(t, dir, existing))

			// The one before the broken migration is undone too. Otherwise the old
			// version would refuse the database as newer.
			upgrade := maps.Clone(existing)
			upgrade["900002020000_good.sql"] = "CREATE TABLE good (a INTEGER) STRICT;"
			upgrade["900003030000_broken.sql"] = broken
			err := mustFail(t, dir, upgrade)
			want := "900003030000_broken"
			if name == "missing row" {
				want = "rows in half that refer to missing rows in probe" // found at the end
			}
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want %q in it", err, want)
			}

			s := mustOpen(t, dir, existing)
			if got := query[int](t, s.readers, "SELECT a FROM probe"); got != 7 {
				t.Errorf("row = %d, want 7 as before the upgrade", got)
			}
			if got := query[int](t, s.readers, "SELECT count(*) FROM sqlite_schema WHERE name IN ('good', 'half')"); got != 0 {
				t.Errorf("%d tables of the failed upgrade are left", got)
			}
		})
	}
}

func TestOpenRefusesAChangedMigration(t *testing.T) {
	const name = "900001010000_probe.sql"
	dir := t.TempDir()
	mustClose(t, mustOpen(t, dir, map[string]string{name: "CREATE TABLE probe (a INTEGER) STRICT;"}))
	err := mustFail(t, dir, map[string]string{name: "CREATE TABLE probe (a INTEGER, b INTEGER) STRICT;"})
	if !strings.Contains(err.Error(), "900001010000_probe was changed") {
		t.Errorf("error = %v, want one that names the changed migration", err)
	}
}

func TestAMigrationCanRebuildATableThatOthersReferTo(t *testing.T) {
	migrations := map[string]string{"900001010000_tables.sql": `
		CREATE TABLE parent (id INTEGER PRIMARY KEY) STRICT;
		CREATE TABLE child (parent INTEGER NOT NULL REFERENCES parent (id) ON DELETE CASCADE) STRICT;
		INSERT INTO parent VALUES (1);
		INSERT INTO child VALUES (1);`}
	dir := t.TempDir()
	mustClose(t, mustOpen(t, dir, migrations))

	migrations["900002020000_rebuild.sql"] = `
		CREATE TABLE new_parent (id INTEGER PRIMARY KEY, name TEXT NOT NULL) STRICT;
		INSERT INTO new_parent (id, name) SELECT id, 'x' FROM parent;
		DROP TABLE parent;
		ALTER TABLE new_parent RENAME TO parent;`
	s := mustOpen(t, dir, migrations)
	if got := query[int](t, s.readers, "SELECT count(*) FROM child"); got != 1 {
		t.Errorf("rows in child = %d, want 1", got)
	}
	if _, err := s.writer.ExecContext(t.Context(), "INSERT INTO child VALUES (2)"); err == nil {
		t.Error("child no longer refers to parent")
	}
}

// Collections from before they had a colour get those of a new instance in turn.
func TestOldCollectionsGetColours(t *testing.T) {
	const first = "202612191235_add_collection_color.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	for id := 2; id < 32; id += 3 { // those between were deleted
		mustExec(t, s, fmt.Sprintf("INSERT INTO collections (id, slug, name, kind, label_name, version, created_at) VALUES (%d, 'c%[1]d', 'C', 'archive', 'C', 7, 0)", id))
	}
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	colours := func() string {
		return query[string](t, s.readers, "SELECT group_concat(color || version, ' ') FROM (SELECT color, version FROM collections ORDER BY id)")
	}
	// internal/label has a test that the palette has these names.
	const want = "magenta7 blue7 orange7 violet7 green7 teal7 red7 gray7 magenta7 blue7"
	if got := colours(); got != want {
		t.Errorf("the colours are %s, want %s", got, want)
	}
	mustExec(t, s, "DELETE FROM collections WHERE id = 2")
	mustClose(t, s)
	s = mustOpen(t, dir, nil)
	if got := colours(); got != strings.TrimPrefix(want, "magenta7 ") {
		t.Errorf("after a collection was deleted, the colours are %s", got)
	}
}

// Until there was a list of places, a tape could have any id, or none.
func TestTheTapesOfOldCatalogsGetPlaces(t *testing.T) {
	const first = "202612191329_add_places.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s, "INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0)")
	for i, place := range []string{"", "home", "family-house", "shed", "family-house"} {
		mustExec(t, s, fmt.Sprintf("INSERT INTO volumes (id, collection_id, number) VALUES (%d, 1, %[1]d)", i+1))
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, place)
			VALUES (%d, 'T', %[1]d, 3, %[1]d, 1, 0, 'T0000%[1]dL5', 'u%[1]d', 0, '%s')`, i+1, place))
	}
	// A job has this number, and there is no tape yet.
	mustExec(t, s, "INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, job_id) VALUES (6, 'T', 6, 3, 1, 2, 1)")
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	if got, want := query[string](t, s.readers, "SELECT group_concat(place, ' ') FROM (SELECT place FROM tapes ORDER BY id)"),
		"home home family-house shed family-house "; got != want {
		t.Errorf("the tapes are at %q, want %q", got, want)
	}
	if got, want := query[string](t, s.readers, "SELECT group_concat(slug || '=' || name || has_drive, ', ') FROM (SELECT * FROM places ORDER BY id)"),
		"home=Home1, family-house=Family house0, shed=Shed0"; got != want {
		t.Errorf("the places are %q, want %q", got, want)
	}
	for _, refused := range []string{
		"DELETE FROM places WHERE slug = 'shed'", "DELETE FROM places WHERE slug = 'home'", "UPDATE places SET has_drive = 1",
	} {
		if _, err := s.writer.ExecContext(t.Context(), refused); err == nil {
			t.Errorf("the database accepts %s", refused)
		}
	}
}

// What a catalog says about its replaced tapes is not enough to tell a damaged one from a lost one. Only one that
// certainly was not marked as damaged counts again if somebody keeps it.
func TestOldCatalogsAreCarefulAboutReplacedTapes(t *testing.T) {
	const first = "202612231200_add_damaged_before.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s, "INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0)")
	want := ""
	for i, one := range []struct {
		condition     string
		suspect, note bool
		damaged       bool
	}{
		{"replaced", true, true, true},   // a move, and it was damaged or had failed its check
		{"replaced", false, true, false}, // a move
		{"replaced", false, false, true}, // a rebuild, and it was damaged or lost
		{"replaced", true, false, true},
		{"ok", true, false, false},
		{"damaged", true, true, false},
		{"retired", true, true, false},
	} {
		mustExec(t, s, fmt.Sprintf("INSERT INTO volumes (id, collection_id, number) VALUES (%d, 1, %[1]d)", i+1))
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, condition, suspect_at)
			VALUES (%d, 'T', %[1]d, 3, %[1]d, 1, 0, 'T0000%[1]dL5', 'u%[1]d', 0, '%s', iif(%t, 5, NULL))`, i+1, one.condition, one.suspect))
		if one.note {
			mustExec(t, s, fmt.Sprintf("INSERT INTO tape_marks (tape_id, state, at) VALUES (%d, 'done', 0)", i+1))
		}
		want += map[bool]string{true: "1", false: "0"}[one.damaged]
	}
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	if got := query[string](t, s.readers, "SELECT group_concat(was_damaged, '') FROM (SELECT was_damaged FROM tapes ORDER BY id)"); got != want {
		t.Errorf("the tapes were damaged: %s, want %s", got, want)
	}
}

// The files that were gone before gone_totals existed are counted as the triggers
// count them.
func TestOldCatalogsGetGoneTotals(t *testing.T) {
	s := smallCatalog(t) // the file 1 is on a tape
	mustExec(t, s, `INSERT INTO scans (id, started_at) VALUES (2, 0);
		INSERT INTO files (dir_id, name, size, mtime, n, nas, scan_id) VALUES (2, 'g', 7, 0, 1, 0, 1), (2, 'h', 5, 0, 1, 0, 1), (1, 'i', 3, 0, 1, 0, 1);
		UPDATE files SET nas = 1, scan_id = 2 WHERE name IN ('f', 'g');
		UPDATE files SET nas = 2, scan_id = 2, moved_to = 1 WHERE name = 'h'`)
	totals := func() string {
		return query[string](t, s.readers, `SELECT group_concat(concat_ws(' ', scan_id, nas, files, bytes, saved_files, saved_bytes), ', ')
			FROM (SELECT * FROM gone_totals WHERE collection_id = 1 ORDER BY scan_id, nas)`)
	}
	const want = "2 1 2 107 1 100, 2 2 1 5 0 0"
	if got := totals(); got != want {
		t.Fatalf("the triggers have counted %s, want %s", got, want)
	}
	migration, err := embedded.ReadFile("migrations/202612191319_add_gone_totals.sql")
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s, `DROP TRIGGER files_added_gone; DROP TRIGGER files_changed_gone; DROP TRIGGER files_removed_gone; DROP TRIGGER contents_archived_gone;
		DROP INDEX files_gone; DROP TABLE gone_totals; `+string(migration))
	if got := totals(); got != want {
		t.Errorf("the migration has counted %s, want %s", got, want)
	}
}

// What was renamed before dir_moved_tapes existed is counted as the triggers count it. The random
// steps in internal/catalog compare the triggers with the files.
func TestOldCatalogsKnowTheTapesOfRenamedFolders(t *testing.T) {
	s := smallCatalog(t) // the file 1 is d/f, in a pack on tape 1 and alone on tape 2
	mustExec(t, s, `INSERT INTO dirs (parent_id, collection_id, name) VALUES (1, 1, 'renamed');
		INSERT INTO files (id, dir_id, name, size, mtime, content_id, n, nas, scan_id) VALUES (2, 1, 'between', 100, 0, 1, 1, 0, 1), (3, 3, 'f', 100, 0, 1, 1, 0, 1);
		UPDATE files SET nas = 2, moved_to = 2 WHERE id = 1;
		UPDATE files SET nas = 2, moved_to = 3 WHERE id = 2`)
	if err := s.WriteTx(t.Context(), func(*gen.Queries) error { return nil }); err != nil { // adds the totals
		t.Fatal(err)
	}
	tapes := func() string {
		return query[string](t, s.readers, `SELECT group_concat(concat_ws(' ', name, tape_id, t.files, t.bytes), ', ')
			FROM (SELECT * FROM dir_moved_tapes ORDER BY dir_id, tape_id) t JOIN dirs d ON d.id = t.dir_id`)
	}
	const want = " 1 1 100,  2 1 100, renamed 1 1 100, renamed 2 1 100"
	if got := tapes(); got != want {
		t.Fatalf("the triggers have counted %q, want %q", got, want)
	}
	migration, err := embedded.ReadFile("migrations/202612202200_add_moved_tapes.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, made := range slices.Backward(regexp.MustCompile(`(?m)^CREATE (TABLE|VIEW|TRIGGER) (\w+)`).FindAllStringSubmatch(string(migration), -1)) {
		mustExec(t, s, "DROP "+made[1]+" IF EXISTS "+made[2]) // a view takes its triggers with it
	}
	mustExec(t, s, string(migration))
	if got := tapes(); got != want {
		t.Errorf("the migration has counted %q, want %q", got, want)
	}
	if n := query[int](t, s.readers, "SELECT count(*) FROM moved_tape_changes"); n != 0 {
		t.Errorf("%d changes are left", n)
	}
}

// A catalog from before the system folders of a NAS were on the list of names gets them if
// nobody has changed its list. Every other list stays exactly as it is.
func TestOldCatalogsLeaveOutSystemFolders(t *testing.T) {
	const first = "202612232120_add_system_folders_left_out.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	// One such catalog for all cases, because all migrations take seconds under the race detector.
	made := t.TempDir()
	s, err := open(t.Context(), made, before)
	if err != nil {
		t.Fatal(err)
	}
	mustClose(t, s)
	catalog, err := os.ReadFile(filepath.Join(made, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	const old = "node_modules/ .cache/ .Trash*/ *.tmp Thumbs.db .DS_Store"
	for _, tt := range []struct{ name, change, want string }{
		{"nobody has changed it", "", old + " @Recycle/ @Recently-Snapshot/ .@__thumb/ #recycle/ #snapshot/ @eaDir/ @tmp/ .zfs/ .recycle/ .Recycle.Bin/" +
			" $RECYCLE.BIN/ System Volume Information/ .Spotlight-V100/ .fseventsd/ .TemporaryItems/ lost+found/"},
		{"empty", "DELETE FROM left_out_patterns", ""},
		{"one is gone", "DELETE FROM left_out_patterns WHERE position = 6", strings.TrimSuffix(old, " .DS_Store")},
		{"one is new", "INSERT INTO left_out_patterns VALUES (7, '@Recycle/')", old + " @Recycle/"},
		{"one is another", "UPDATE left_out_patterns SET pattern = '*.iso' WHERE position = 4", strings.Replace(old, "*.tmp", "*.iso", 1)},
		{"another order", "UPDATE left_out_patterns SET position = 9 WHERE position = 1", strings.TrimPrefix(old, "node_modules/ ") + " node_modules/"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "catalog.db"), catalog, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := open(t.Context(), dir, before)
		if err != nil {
			t.Fatal(err)
		}
		if tt.change != "" {
			mustExec(t, s, tt.change)
		}
		mustClose(t, s)
		s = mustOpen(t, dir, nil)
		if got := query[string](t, s.readers, "SELECT coalesce(group_concat(pattern, ' '), '') FROM (SELECT pattern FROM left_out_patterns ORDER BY position)"); got != tt.want {
			t.Errorf("%s: the list is %q, want %q", tt.name, got, tt.want)
		}
	}
}

// What was moved before dirs.moved_files existed is counted as the triggers count it.
func TestOldCatalogsKnowTheirMovedFiles(t *testing.T) {
	const first = "202612202240_add_moved_files.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	// Of the folder old, 1 is at another path now, 2 is there too and was deleted there, 3 is on a
	// tape, 4 was deleted, and 5 is at another path in the folder itself.
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, items, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0, 0);
		INSERT INTO scans (id, started_at) VALUES (1, 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'old'), (3, 2, 1, 'inside'), (4, 1, 1, 'new');
		INSERT INTO contents (id, collection_id, sha256, size, archived) VALUES
			(1, 1, CAST(printf('%032d', 1) AS BLOB), 5, 0), (2, 1, CAST(printf('%032d', 2) AS BLOB), 5, 0), (3, 1, CAST(printf('%032d', 3) AS BLOB), 5, 1),
			(4, 1, CAST(printf('%032d', 4) AS BLOB), 5, 0), (5, 1, CAST(printf('%032d', 5) AS BLOB), 5, 0);
		INSERT INTO files (id, dir_id, name, size, mtime, nas, moved_to, content_id, scan_id) VALUES
			(11, 4, '1', 5, 0, 0, NULL, 1, 1), (12, 4, '2', 5, 0, 1, NULL, 2, 1), (13, 4, '3', 5, 0, 1, NULL, 3, 1), (15, 2, '6', 5, 0, 0, NULL, 5, 1),
			(1, 3, '1', 5, 0, 2, 11, 1, 1), (2, 3, '2', 5, 0, 2, 12, 2, 1), (3, 2, '3', 5, 0, 2, 13, 3, 1), (4, 2, '4', 5, 0, 1, NULL, 4, 1), (5, 2, '5', 5, 0, 2, 15, 5, 1);
		DELETE FROM total_changes`)
	mustClose(t, s)

	s, err = Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	moved := func() string {
		return query[string](t, s.readers, "SELECT group_concat(name || '=' || moved_files, ' ') FROM (SELECT * FROM dirs ORDER BY id)")
	}
	if got, want := moved(), "=3 old=3 inside=1 new=0"; got != want {
		t.Errorf("the folders have %q, want %q", got, want)
	}
	// The triggers count from there: 1 is deleted at its new path too.
	if err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetFile(t.Context(), gen.SetFileParams{ID: 11, Nas: 1, N: 1, Size: 5, ContentID: new(int64(1)), ScanID: 1})
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := moved(), "=2 old=2 inside=0 new=0"; got != want {
		t.Errorf("after a change, the folders have %q, want %q", got, want)
	}
}

// What was gone before dirs.kept_files existed is counted as the triggers and CountGoneOnTapes count it.
func TestOldCatalogsKnowTheirKeptFiles(t *testing.T) {
	const first = "202612212330_add_kept_files.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	// Content 1 is on a tape that counts, 2 is not. In the folder a, 1 was deleted and is kept, 2 was
	// deleted and is not, 3 was deleted but an earlier version is kept, 4 was moved before anything was
	// written under its path, 5 was moved after an earlier version was, and 6 left the collection. In
	// a/b, 7 is still there and 8 was deleted and is kept.
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, items, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0, 0);
		INSERT INTO scans (id, started_at) VALUES (1, 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'a'), (3, 2, 1, 'b');
		INSERT INTO contents (id, collection_id, sha256, size, archived) VALUES
			(1, 1, CAST(printf('%032d', 1) AS BLOB), 5, 1), (2, 1, CAST(printf('%032d', 2) AS BLOB), 5, 0);
		INSERT INTO files (id, dir_id, name, size, mtime, nas, content_id, scan_id) VALUES
			(1, 2, '1', 5, 0, 1, 1, 1), (2, 2, '2', 5, 0, 1, 2, 1), (3, 2, '3', 5, 0, 1, 2, 1), (4, 2, '4', 5, 0, 2, 1, 1),
			(5, 2, '5', 5, 0, 2, 1, 1), (6, 2, '6', 5, 0, 3, 1, 1), (7, 3, '7', 5, 0, 0, 1, 1), (8, 3, '8', 5, 0, 1, 1, 1);
		INSERT INTO past_versions (file_id, n, size, mtime, content_id) VALUES (3, 1, 5, 0, 1), (5, 1, 5, 0, 2)`) // Open adds the other totals
	mustClose(t, s)

	s, err = Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	kept := func() string {
		counted, err := gen.New(s.readers).CountGoneOnTapes(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s, counted %d", query[string](t, s.readers, "SELECT group_concat(name || '=' || kept_files, ' ') FROM (SELECT * FROM dirs ORDER BY id)"), counted)
	}
	if got, want := kept(), "=5 a=5 b=1, counted 5"; got != want {
		t.Errorf("the folders have %q, want %q", got, want)
	}
	// The triggers count from there: 1 is back, and 2 gets the content of 1.
	if err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		return errors.Join(q.SetFile(t.Context(), gen.SetFileParams{ID: 1, Nas: 0, N: 1, Size: 5, ContentID: new(int64(1)), ScanID: 1}),
			q.SetFile(t.Context(), gen.SetFileParams{ID: 2, Nas: 1, N: 1, Size: 5, ContentID: new(int64(1)), ScanID: 1}))
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := kept(), "=5 a=5 b=1, counted 5"; got != want {
		t.Errorf("after a change, the folders have %q, want %q", got, want)
	}
	if got, want := query[string](t, s.readers, "SELECT group_concat(file_id, ' ') FROM (SELECT * FROM kept_files ORDER BY 1)"), "2 3 5 6 8"; got != want {
		t.Errorf("the files that count are %s, want %s", got, want)
	}
}

// Every item of an old catalog goes on tape, and the folders know how many they have.
func TestOldCatalogsGetTheChoiceOfItems(t *testing.T) {
	const first = "202612191448_add_item_choice.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	// Folders 1 "" > 2 a > 3 b. The items are a/b with two files, the file a/f, which a tape
	// has, a/g, which is gone, and a/h.
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, items, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 3, 0);
		INSERT INTO scans (id, started_at) VALUES (1, 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'a'), (3, 2, 1, 'b');
		INSERT INTO items (id, collection_id, dir_id, name) VALUES (1, 1, 3, ''), (2, 1, 2, 'f'), (3, 1, 2, 'g'), (4, 1, 2, 'h');
		INSERT INTO files (dir_id, name, item_id, size, mtime, n, nas, scan_id) VALUES
			(3, 'x', 1, 5, 70, 1, 0, 1), (3, 'y', 1, 6, 90, 1, 0, 1), (2, 'f', 2, 7, 10, 1, 0, 1), (2, 'g', 3, 8, 20, 1, 1, 1), (2, 'h', 4, 9, -5, 1, 0, 1);
		UPDATE items SET files = 2, bytes = 11, waiting_files = 2, waiting_bytes = 11 WHERE id = 1;
		UPDATE items SET files = 1, bytes = 7 WHERE id = 2;
		UPDATE items SET gone_files = 1 WHERE id = 3;
		UPDATE items SET files = 1, bytes = 9, waiting_files = 1, waiting_bytes = 9 WHERE id = 4;
		UPDATE dirs SET files = 4, bytes = 27, waiting_files = 3, waiting_bytes = 20 WHERE id < 3;
		UPDATE dirs SET files = 2, bytes = 11, waiting_files = 2, waiting_bytes = 11 WHERE id = 3;
		DELETE FROM total_changes`)
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	if got, want := query[string](t, s.readers, `SELECT group_concat(concat_ws(' ', id, later, folder_id, changed, state, waiting_files, waiting_bytes, later_bytes), ', ')
		FROM (SELECT * FROM items ORDER BY id)`), "1 0 2 90 0 2 11 0, 2 0 2 10 2 0 0 0, 3 0 2 20 3 0 0 0, 4 0 2 0 0 1 9 0"; got != want {
		t.Errorf("the items are %s, want %s", got, want)
	}
	if got, want := query[string](t, s.readers, `SELECT group_concat(concat_ws(' ', id, items, waiting_items, later_items, waiting_bytes, later_bytes), ', ')
		FROM (SELECT * FROM dirs ORDER BY id)`), "1 3 2 0 20 0, 2 3 2 0 20 0, 3 1 1 0 11 0"; got != want {
		t.Errorf("the folders are %s, want %s", got, want)
	}
	// The triggers count from there.
	if err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		_, err := Choose(t.Context(), q, true, Items{Below: 3})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := query[string](t, s.readers, "SELECT concat_ws(' ', items, waiting_items, later_items, waiting_bytes, later_bytes) FROM dirs WHERE id = 1"), "3 1 1 9 11"; got != want {
		t.Errorf("after a choice, the collection has %s, want %s", got, want)
	}
}

// An old summary has no versions, so it describes as many things as it has entries.
func TestOldSummariesGetTheirThings(t *testing.T) {
	const first = "202612200853_add_summary_groups.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'a');
		INSERT INTO summaries (collection_id, run, entries, kept) VALUES (1, 3, 5, 2);
		INSERT INTO summary_entries (collection_id, run, path, dir_id, title) VALUES (1, 3, 'a', 2, 'A'), (1, 2, 'a', 2, 'Old')`)
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	if got, want := query[string](t, s.readers, "SELECT concat_ws(' ', things, (SELECT group_concat(title || group_key || edition) FROM current_summaries)) FROM summaries"), "7 A"; got != want {
		t.Errorf("the summary has %q, want %q", got, want)
	}
}

// The search and the choice of items were made side by side, so a catalog can have got
// either one first. Both have triggers for the table files.
func TestTheSearchAndTheChoiceComeInAnyOrder(t *testing.T) {
	var schemas []string
	for _, late := range []string{"202612191441_add_search.sql", "202612191448_add_item_choice.sql"} {
		before := testMigrations(t, nil).(fstest.MapFS)
		if before[late] == nil {
			t.Fatalf("there is no migration %s", late)
		}
		delete(before, late)
		delete(before, "202612202240_add_moved_files.sql") // it builds on both
		delete(before, "202612212330_add_kept_files.sql")  // and so does this one
		dir := t.TempDir()
		s, err := open(t.Context(), dir, before)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0);
			INSERT INTO scans (id, started_at) VALUES (1, 0);
			INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, '');
			INSERT INTO items (id, collection_id, dir_id, name) VALUES (1, 1, 1, 'x')`)
		mustClose(t, s)

		s = mustOpen(t, dir, nil)
		schemas = append(schemas, query[string](t, s.readers, "SELECT group_concat(sql, char(10)) FROM (SELECT sql FROM sqlite_schema WHERE type = 'trigger' ORDER BY name)"))
		mustExec(t, s, "UPDATE items SET folder_id = 1; UPDATE search_progress SET next_block = 3") // as if there had been 128 files
		if err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := q.AddFile(t.Context(), gen.AddFileParams{DirID: 1, Name: "x", ItemID: new(int64(1)), Size: 5, ScanID: 1})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := Choose(t.Context(), q, true, Items{IDs: []int64{1}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		const state = `SELECT concat_ws(' ', (SELECT next_block FROM search_progress), i.later_files, i.later_bytes, d.files, d.waiting_files, d.later_files, d.later_items)
			FROM items i JOIN dirs d ON d.id = i.dir_id`
		if got, want := query[string](t, s.readers, state), "1 1 5 1 0 1 1"; got != want {
			t.Errorf("with %s at the end, the catalog has %s, want %s", late, got, want)
		}
		// The block is made again only for a file that is in the index.
		for id, want := range map[int]int64{128: 2, 129: 3} {
			mustExec(t, s, fmt.Sprintf(`UPDATE search_progress SET next_block = 3;
				INSERT INTO files (id, dir_id, name, size, mtime, n, nas, scan_id) VALUES (%d, 1, 'f%[1]d', 1, 1, 1, 0, 1)`, id))
			if got := query[int64](t, s.readers, "SELECT next_block FROM search_progress"); got != want {
				t.Errorf("after file %d, the index goes to block %d, want %d", id, got, want)
			}
		}
	}
	if schemas[0] != schemas[1] {
		t.Errorf("the triggers depend on the order:\n%s\n\n%s", schemas[0], schemas[1])
	}
}

func TestLoadMigrationsRefusesOtherNames(t *testing.T) {
	for _, name := range []string{"0002_tapes.sql", "202612312359.sql", "202612312359_Tapes.sql", "notes.txt"} {
		if _, err := loadMigrations(fstest.MapFS{name: &fstest.MapFile{}}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A COMMIT in a migration would keep half of a failed upgrade.
func TestMigrationsDoNotEndTheTransaction(t *testing.T) {
	migrations, err := loadMigrations(testMigrations(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if name := endsTransaction(t, migrations); name != "" {
		t.Errorf("migration %s ends the transaction; remove its COMMIT, END or ROLLBACK", name)
	}

	bad := append(slices.Clone(migrations), migration{name: "bad", sql: "CREATE TABLE a (b INTEGER); COMMIT; BEGIN;"})
	if name := endsTransaction(t, bad); name != "bad" {
		t.Errorf("a migration with COMMIT was not found, got %q", name)
	}
}

// endsTransaction returns the name of the first migration that ends the
// transaction in which it runs.
func endsTransaction(t *testing.T, migrations []migration) string {
	t.Helper()
	db, err := openPool(filepath.Join(t.TempDir(), FileName), 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// A savepoint does not outlive its transaction.
	if _, err := tx.ExecContext(t.Context(), "SAVEPOINT whole"); err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations {
		if _, err := tx.ExecContext(t.Context(), m.sql); err != nil {
			t.Fatalf("migration %s: %v", m.name, err)
		}
		if _, err := tx.ExecContext(t.Context(), "RELEASE whole; SAVEPOINT whole"); err != nil {
			return m.name
		}
	}
	return ""
}

func TestRequireWALRefusesAnotherMode(t *testing.T) {
	db, err := openPool(filepath.Join(t.TempDir(), FileName), 1, url.Values{"_journal_mode": {"DELETE"}})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := requireWAL(t.Context(), db); err == nil || !strings.Contains(err.Error(), `"delete"`) {
		t.Errorf("requireWAL = %v, want an error that names the mode", err)
	}
}

// Containers can overlap for a moment when one replaces the other.
func TestOverlappingOpensApplyAMigrationOnce(t *testing.T) {
	dir := t.TempDir()
	mustClose(t, mustOpen(t, dir, nil))
	migrations := map[string]string{"900001010000_probe.sql": "CREATE TABLE probe (a INTEGER) STRICT;"}
	files := testMigrations(t, migrations)
	results := make(chan error)
	for range 4 {
		go func() {
			s, err := open(t.Context(), dir, files)
			if err == nil {
				err = s.Close()
			}
			results <- err
		}()
	}
	for range 4 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	mustOpen(t, dir, migrations)
}

// Whoever has used tapeshelf before it knew when the setup had ended must not begin again.
func TestOldCatalogsHaveTheSetupBehindThem(t *testing.T) {
	const first = "202612192117_add_setup_end.sql"
	const ended = "SELECT ended_at IS NOT NULL FROM setup_state"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	const collection = "INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0);"
	for name, tt := range map[string]struct {
		has  string
		want bool
	}{
		"nothing":      {"", false},
		"only choices": {"UPDATE setup_state SET checklist_hidden = 1; INSERT INTO settings (key, value) VALUES ('scan.at', 'off')", false},
		"a collection": {collection, true},
		"a tape": {collection + `INSERT INTO volumes (id, collection_id, number) VALUES (1, 1, 1);
			INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, job_id) VALUES (1, 'T', 1, 3, 1, 1, 1)`, true},
	} {
		dir := t.TempDir()
		s, err := open(t.Context(), dir, before)
		if err != nil {
			t.Fatal(err)
		}
		for statement := range strings.SplitSeq(tt.has, ";") {
			mustExec(t, s, statement)
		}
		mustClose(t, s)
		s = mustOpen(t, dir, nil)
		if got := query[bool](t, s.readers, ended); got != tt.want {
			t.Errorf("with %s, the setup has ended: %t, want %t", name, got, tt.want)
		}
		mustClose(t, s)
	}
	// A new data folder begins with the wizard.
	if s := mustOpen(t, t.TempDir(), nil); query[bool](t, s.readers, ended) {
		t.Error("in a new catalog, the setup has ended")
	}
}

// What an old catalog has about the drives stays, but a 0 was never a measured number.
func TestTheHistoryOfOldDrives(t *testing.T) {
	const first = "202612192337_add_drive_history.sql"
	before := testMigrations(t, nil).(fstest.MapFS)
	if before[first] == nil {
		t.Fatalf("there is no migration %s", first)
	}
	maps.DeleteFunc(before, func(name string, _ *fstest.MapFile) bool { return name >= first })
	dir := t.TempDir()
	s, err := open(t.Context(), dir, before)
	if err != nil {
		t.Fatal(err)
	}
	for _, values := range []string{"'HU1', 1320, 34, '[20]', 'all'", "'HU2', 0, 0, '[]', NULL"} {
		mustExec(t, s, "INSERT INTO drives (serial, power_on_hours, loads, tape_alerts, role, vendor, model, firmware, device, generation, simulated, added_at) VALUES ("+values+", '', '', '', '', 5, 0, 0)")
	}
	mustExec(t, s, "INSERT INTO collections (id, slug, name, kind, label_name, created_at) VALUES (1, 'c', 'C', 'archive', 'C', 0)")
	// The job 1 has written T001 and T002, has begun T003, and promises T004.
	for i := range 3 {
		mustExec(t, s, fmt.Sprintf("INSERT INTO volumes (id, collection_id, number) VALUES (%d, 1, %[1]d)", i+1))
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at, written_at)
			VALUES (%d, 'T', %[1]d, 3, %[1]d, 1, 0, 'T0000%[1]dL5', 'u%[1]d', 0, %[2]s)`, i+1, []string{"5", "6", "NULL"}[i]))
	}
	for i, job := range []string{`'write', '["T001","T002","T003","T004"]', 'HU1'`, `'write', '["T002"]', 'HU1'`, `'other', '["T001"]', 'HU2'`, `'write', '["T001"]', ''`} {
		mustExec(t, s, fmt.Sprintf(`INSERT INTO jobs (id, kind, tapes, drive, title, collection, params, added_by, automatic, state, rank, access, only_drive, created_at, finished_at)
			VALUES (%d, %s, '', '', '{}', '', 0, 'done', %[1]d, 'new', '', 0, 1)`, i+1, job))
	}
	mustClose(t, s)

	s = mustOpen(t, dir, nil)
	if got, want := query[string](t, s.readers, `SELECT group_concat(serial || ' ' || coalesce(power_on_hours, '?') || ' ' || coalesce(loads, '?') || ' ' || tape_alerts || ' ' || coalesce(role, '?'), ', ')
		FROM (SELECT * FROM drives ORDER BY serial)`), "HU1 1320 34 [20] all, HU2 ? ? null ?"; got != want {
		t.Errorf("the drives are %q, want %q", got, want)
	}
	if got, want := query[string](t, s.readers, "SELECT group_concat(drive || ' ' || volume_uuid, ', ') FROM (SELECT * FROM drive_writes ORDER BY volume_uuid)"), "HU1 u1, HU1 u2"; got != want {
		t.Errorf("the drives have written %q, want %q", got, want)
	}
}
