package storetest

import (
	"database/sql"
	"net/url"
	"path/filepath"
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
