package store

import (
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// orConflict finds INSERT OR IGNORE, UPDATE OR REPLACE, REPLACE INTO and so on.
var orConflict = regexp.MustCompile(`(?i)\b(OR\s+(IGNORE|REPLACE|FAIL|ABORT|ROLLBACK)|REPLACE\s+INTO)\b`)

// A trigger takes over how the statement that started it treats a conflict. So OR IGNORE in a
// trigger does nothing below an upsert, which aborts, and OR IGNORE in a query hides what goes
// wrong in a trigger. ON CONFLICT belongs to its own statement, and nothing overrides it.
func TestTriggersKeepTheirConflicts(t *testing.T) {
	comment := regexp.MustCompile(`--[^\n]*`)
	writes := regexp.MustCompile(`(?i)\b(?:INTO|UPDATE\s+OR\s+\w+)\s+(\w+)`)
	for _, db := range []struct {
		name, queries string
		writer        *sql.DB
	}{
		{"catalog", "*", mustOpen(t, t.TempDir(), nil).writer},
		{"previews", "previews/*", mustOpenPreviews(t, t.TempDir()).writer},
	} {
		rows, err := db.writer.QueryContext(t.Context(), `SELECT t.name, t.sql, t.tbl_name, o.type = 'view'
			FROM sqlite_schema t JOIN sqlite_schema o ON o.name = t.tbl_name AND o.type IN ('table', 'view') WHERE t.type = 'trigger'`)
		if err != nil {
			t.Fatal(err)
		}
		triggers, with := 0, map[string]bool{} // the tables and views that have one
		for rows.Next() {
			var name, text, table string
			var view bool
			if err := rows.Scan(&name, &text, &table, &view); err != nil {
				t.Fatal(err)
			}
			triggers, with[table] = triggers+1, true
			// SQLite refuses an upsert of a view.
			if or := orConflict.FindString(comment.ReplaceAllString(text, "")); or != "" && !view {
				t.Errorf("%s: the trigger %s has %s; write ON CONFLICT DO NOTHING or DO UPDATE behind the statement", db.name, name, or)
			}
		}
		if err := rows.Close(); err != nil || triggers == 0 {
			t.Fatalf("%s: %d triggers, error %v", db.name, triggers, err)
		}

		files, err := filepath.Glob("gen/" + db.queries + ".sql.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: the files with queries are %v, error %v", db.name, files, err)
		}
		for _, file := range files {
			for name, query := range generated(t, strings.TrimSuffix(strings.TrimPrefix(file, "gen/"), ".sql.go")) {
				if or := orConflict.FindString(comment.ReplaceAllString(query, "")); or != "" {
					if to := writes.FindStringSubmatch(comment.ReplaceAllString(query, "")); to == nil || with[to[1]] {
						t.Errorf("%s: the query %s has %s and starts triggers, which take it over", db.name, name, or)
					}
				}
			}
		}
	}
}
