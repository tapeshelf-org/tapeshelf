package storetest

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// Sizes returns how many bytes each table and each index takes in the database
// in dir. No store may have it open.
func Sizes(t testing.TB, dir string) map[string]int64 {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: filepath.Join(dir, store.FileName), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), "SELECT name, sum(pgsize) FROM dbstat GROUP BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	sizes := map[string]int64{}
	for rows.Next() {
		var name string
		var size int64
		if err := rows.Scan(&name, &size); err != nil {
			t.Fatal(err)
		}
		sizes[name] = size
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return sizes
}

// Rows returns how many rows a table of a store from this package has.
func Rows(t testing.TB, s *store.Store, table string) int {
	t.Helper()
	dir, ok := directories.Load(s)
	if !ok {
		t.Fatal("storetest: this store is not from storetest, or it is closed")
	}
	dsn := url.URL{Scheme: "file", Path: filepath.Join(dir.(string), store.FileName), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// checkIntegrity compares every index with its table, and every reference with the
// row that it names, in the database in dir. No store may have it open.
func checkIntegrity(t testing.TB, dir string) {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: filepath.Join(dir, store.FileName), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Errorf("the database is damaged: %s, %v", result, err)
	}
	var missing int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM pragma_foreign_key_check").Scan(&missing); err != nil || missing > 0 {
		t.Errorf("%d rows refer to missing ones, %v", missing, err)
	}
}

// WithoutSearchIndex empties the index of the search in the database in dir, as if it
// came from a version without one. No store may have it open.
func WithoutSearchIndex(t testing.TB, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO search (search) VALUES ('delete-all'); UPDATE search_progress SET next_block = 1"); err != nil {
		t.Fatal(err)
	}
}

// WithoutSummaryIndex empties the index of the search in the summaries, as WithoutSearchIndex
// does it for the files. A migration does the same if catalog.fold changes.
func WithoutSummaryIndex(t testing.TB, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const clear = "INSERT INTO summary_search (summary_search) VALUES ('delete-all'); UPDATE summary_entries SET search_id = NULL, title_key = ''"
	if _, err := db.ExecContext(t.Context(), clear); err != nil {
		t.Fatal(err)
	}
}

// WithoutMovedTapes turns the catalog in dir back into one before the migration
// 202612202200_add_moved_tapes, and before the one that repaired a trigger of it. Opening it
// applies both again, as for a catalog of an older version. No store may have it open.
func WithoutMovedTapes(t testing.TB, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var undo strings.Builder
	undo.WriteString("BEGIN;\n")
	for _, trigger := range strings.Fields(`share_tapes_of_content count_moved_file files_added_moved files_change_moved
		files_changed_moved files_remove_moved past_versions_add_moved past_versions_added_moved past_versions_remove_moved
		past_versions_removed_moved count_moved_at_place tape_files_add_moved tape_files_added_moved tape_files_remove_moved
		tape_files_removed_moved`) {
		fmt.Fprintf(&undo, "DROP TRIGGER %s;\n", trigger)
	}
	undo.WriteString(`DROP VIEW share_tapes; DROP VIEW count_moved; DROP VIEW count_moved_at;
		DROP TABLE dir_moved_tapes; DROP TABLE moved_tape_changes; DROP TABLE shared_tapes;
		DROP INDEX pack_members_by_content; CREATE INDEX pack_members_by_content ON pack_members (content_id);
		DROP INDEX tape_files_by_content; CREATE INDEX tape_files_by_content ON tape_files (content_id) WHERE content_id IS NOT NULL;
		DELETE FROM schema_migrations WHERE name IN ('202612202200_add_moved_tapes', '202612202230_repair_triggers');
		COMMIT;`)
	if _, err := db.ExecContext(t.Context(), undo.String()); err != nil {
		t.Fatal(err)
	}
}

// WithoutKeptFiles turns the catalog in dir back into one before the migration
// 202612212330_add_kept_files. Opening it applies that again, as for a catalog of an older
// version. No store may have it open.
func WithoutKeptFiles(t testing.TB, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var undo strings.Builder
	undo.WriteString("BEGIN;\n")
	for _, trigger := range strings.Fields(`files_added_kept files_changed_kept files_removed_kept contents_archived_kept
		past_versions_added_kept past_versions_changed_kept past_versions_removed_kept tape_files_added_kept
		tape_files_changed_kept tape_files_removed_kept pack_members_added_kept pack_members_changed_kept
		pack_members_removed_kept`) {
		fmt.Fprintf(&undo, "DROP TRIGGER %s;\n", trigger)
	}
	undo.WriteString(`DROP VIEW count_kept_files; DROP VIEW set_kept_files; DROP TABLE kept_files;
		ALTER TABLE dirs DROP COLUMN kept_files; ALTER TABLE total_changes DROP COLUMN kept_files;
		DELETE FROM schema_migrations WHERE name = '202612212330_add_kept_files';
		COMMIT;`)
	if _, err := db.ExecContext(t.Context(), undo.String()); err != nil {
		t.Fatal(err)
	}
}
