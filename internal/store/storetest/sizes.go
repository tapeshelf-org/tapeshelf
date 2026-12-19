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
