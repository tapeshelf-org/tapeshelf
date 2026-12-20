package storetest

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// Dump returns the rows of every table of the database in dir, as sorted text, without the
// index of the search. A store may have it open.
func Dump(t testing.TB, dir string) map[string][]string {
	t.Helper()
	db := openToRead(t, dir)
	defer db.Close()
	all := map[string][]string{}
	for _, name := range query(t, db, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'files\_fts%' ESCAPE '\'`) {
		name = strings.TrimSuffix(strings.TrimPrefix(name, "name="), " ")
		all[name] = query(t, db, `SELECT * FROM "`+name+`"`)
	}
	return all
}

// Query returns the rows that a query finds in the database in dir, as sorted text with the
// names of the columns. A store may have it open.
func Query(t testing.TB, dir, text string) []string {
	t.Helper()
	db := openToRead(t, dir)
	defer db.Close()
	return query(t, db, text)
}

func openToRead(t testing.TB, dir string) *sql.DB {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: filepath.Join(dir, store.FileName), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func query(t testing.TB, db *sql.DB, text string) (all []string) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), text)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		values, to := make([]any, len(names)), make([]any, len(names))
		for i := range values {
			to[i] = &values[i]
		}
		if err := rows.Scan(to...); err != nil {
			t.Fatal(err)
		}
		var line strings.Builder
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				v = fmt.Sprintf("%x", b)
			}
			fmt.Fprintf(&line, "%s=%v ", names[i], v)
		}
		all = append(all, line.String())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(all)
	return all
}

// OtherOwner makes the database in dir that of another library. All new stores of this package
// are copies of one, also its random name. A store may have it open.
func OtherOwner(t testing.TB, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "UPDATE catalog_backup SET owner = lower(hex(randomblob(4)))"); err != nil {
		t.Fatal(err)
	}
}
