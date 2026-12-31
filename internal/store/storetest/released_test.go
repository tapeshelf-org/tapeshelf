package storetest

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/store"
)

// changed names what a migration changes on purpose in the databases of a release: a table such as
// "jobs", or a column such as "jobs.wait", with the reason. It is not compared any more, so the
// change that adds it here also adds a test of what becomes of the old rows.
var changed = map[string]string{}

// From version 1.0 on, an upgrade keeps the database. A migration that a release has cannot change
// or go away either, because store.Open refuses the databases of that release then.
func TestAnUpgradeKeepsWhatAReleaseHasWritten(t *testing.T) {
	t.Parallel()
	for _, version := range Releases(t) {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			dir := Released(t, version)
			names := []string{store.FileName, store.PreviewsFileName}
			before := map[string]map[string]table{}
			for _, name := range names {
				before[name] = tables(t, filepath.Join(dir, name))
				if len(before[name]) == 0 {
					t.Fatalf("%s of the release is empty", name)
				}
			}

			s, err := store.Open(t.Context(), dir)
			if err != nil {
				t.Fatalf("the catalog of the release does not open: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			p, replaced, err := store.OpenPreviews(t.Context(), dir)
			if err != nil || replaced != nil {
				t.Fatalf("the previews of the release do not open: %v, %v", err, replaced)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}

			checkIntegrity(t, dir)
			for _, name := range names {
				for _, problem := range missing(before[name], tables(t, filepath.Join(dir, name)), changed) {
					t.Errorf("after the upgrade of %s: %s", name, problem)
				}
			}
		})
	}
}

// The comparison finds what a careless migration does, and accepts what a good one may do.
func TestWhatAnUpgradeLoses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		migration string
		changed   map[string]string
		want      string // a part of the only problem, or "" for none
	}{
		"more": {migration: `ALTER TABLE places ADD COLUMN phone TEXT NOT NULL DEFAULT ''; CREATE TABLE more (a INTEGER) STRICT;
			INSERT INTO library_names (name) VALUES ('another')`},
		"a table made again":     {migration: "CREATE TABLE n (name TEXT, path TEXT); INSERT INTO n SELECT 'x', path FROM exclusions; DROP TABLE exclusions; ALTER TABLE n RENAME TO exclusions"},
		"a table that is gone":   {migration: "DROP TABLE exclusions", want: "the table exclusions is gone"},
		"a column that is gone":  {migration: "ALTER TABLE tapes DROP COLUMN note", want: "the column tapes.note is gone"},
		"rows that are gone":     {migration: "DELETE FROM kept_files", want: "rows of kept_files are not there"},
		"a value that is lost":   {migration: "UPDATE tapes SET place = '' WHERE id = 2", want: "rows of tapes are not there"},
		"one of two equal rows":  {migration: "UPDATE printed_labels SET complete = 1 WHERE number = 'T901'", want: "1 of 2 rows of printed_labels are not there"},
		"an index of the search": {migration: "INSERT INTO search (search) VALUES ('delete-all')", want: "rows of search are not there"},
		"a change on purpose": {migration: "DROP TABLE exclusions; ALTER TABLE tapes DROP COLUMN note",
			changed: map[string]string{"exclusions": "for this test", "tapes.note": "for this test"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(Released(t, "v1.0.0"), store.FileName)
			before := tables(t, path)
			change(t, path, tt.migration)
			got := missing(before, tables(t, path), tt.changed)
			if tt.want == "" && len(got) > 0 || tt.want != "" && (len(got) != 1 || !strings.Contains(got[0], tt.want)) {
				t.Errorf("problems = %q, want %q", got, tt.want)
			}
		})
	}
}

// table is what a table has. Its rows are in the form that SQL uses for values.
type table struct {
	columns []string
	rows    []map[string]string
}

// tables returns every table of a database. The inner tables of the search are left out, and an
// index of the search has only the numbers of its rows, because it keeps no texts.
func tables(t *testing.T, path string) map[string]table {
	t.Helper()
	db := openFile(t, path)
	defer db.Close()
	all := map[string]table{}
	for _, line := range query(t, db, `SELECT l.name AS n, l.type AS t FROM pragma_table_list AS l WHERE l.schema = 'main' AND l.type IN ('table', 'virtual') AND l.name NOT LIKE 'sqlite\_%' ESCAPE '\'`) {
		name, kind, _ := strings.Cut(strings.TrimPrefix(line, "n="), " ")
		result := table{columns: []string{"rowid"}}
		if strings.TrimSpace(kind) == "t=table" {
			result.columns = nil
			for _, column := range query(t, db, fmt.Sprintf("SELECT name AS n FROM pragma_table_info('%s')", name)) {
				result.columns = append(result.columns, strings.TrimSpace(strings.TrimPrefix(column, "n=")))
			}
		}
		var quoted []string
		for _, column := range result.columns {
			quoted = append(quoted, fmt.Sprintf("quote(%q)", column))
		}
		rows, err := db.QueryContext(t.Context(), fmt.Sprintf("SELECT %s FROM %q", strings.Join(quoted, ", "), name))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			values, to := make([]string, len(quoted)), make([]any, len(quoted))
			for i := range values {
				to[i] = &values[i]
			}
			if err := rows.Scan(to...); err != nil {
				t.Fatal(err)
			}
			row := map[string]string{}
			for i, column := range result.columns {
				row[column] = values[i]
			}
			result.rows = append(result.rows, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		all[name] = result
	}
	return all
}

// missing says what was in the tables before and is not there now. More tables, columns and rows
// are no problem.
func missing(before, after map[string]table, changed map[string]string) (problems []string) {
	for name, old := range before {
		if changed[name] != "" {
			continue
		}
		now, ok := after[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("the table %s is gone", name))
			continue
		}
		var both []string
		for _, column := range old.columns {
			switch {
			case changed[name+"."+column] != "":
			case !slices.Contains(now.columns, column):
				problems = append(problems, fmt.Sprintf("the column %s.%s is gone", name, column))
			default:
				both = append(both, column)
			}
		}
		text := func(row map[string]string) string {
			var b strings.Builder
			for _, column := range both {
				fmt.Fprintf(&b, "%s=%s ", column, row[column])
			}
			return b.String()
		}
		left := map[string]int{}
		for _, row := range now.rows {
			left[text(row)]++
		}
		lost, example := 0, ""
		for _, row := range old.rows {
			if line := text(row); left[line] > 0 {
				left[line]--
			} else if lost++; lost == 1 {
				example = line[:min(len(line), 500)]
			}
		}
		if lost > 0 {
			problems = append(problems, fmt.Sprintf("%d of %d rows of %s are not there as they were, such as %s", lost, len(old.rows), name, example))
		}
	}
	slices.Sort(problems)
	return problems
}

func openFile(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// change runs SQL in a database that no store has open.
func change(t *testing.T, path, text string) {
	t.Helper()
	db := openFile(t, path)
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), text); err != nil {
		t.Fatal(err)
	}
}

// `make released-databases` sets these: the version, and the data directory that TestAYear has left.
const (
	releasedVariable = "UPDATE_RELEASED"
	fromVariable     = "UPDATE_RELEASED_FROM"
)

// This is no test, but the part of `make released-databases` that needs SQL. It fills the tables
// that the year leaves empty, and packs both databases.
func TestWriteTheDatabasesOfARelease(t *testing.T) {
	version, from := os.Getenv(releasedVariable), os.Getenv(fromVariable)
	if version == "" {
		t.Skip("only for make released-databases")
	}
	to := filepath.Join("released", version)
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for name, rest := range map[string]string{store.FileName: restOfTheCatalog, store.PreviewsFileName: restOfThePreviews} {
		path := filepath.Join(from, name)
		change(t, path, "PRAGMA foreign_keys = 1; BEGIN;"+rest+"; COMMIT; VACUUM")
		for table, content := range tables(t, path) {
			if len(content.rows) == 0 && !slices.Contains(alwaysEmpty, table) {
				t.Errorf("%s: the table %s is empty. Add a row to the text with the rest, so that upgrades are tested with it", name, table)
			}
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{me.Username, me.HomeDir} {
			if len(private) > 1 && private != "root" && bytes.Contains(content, []byte(private)) {
				t.Fatalf("%s has %q in it, and the repository is public", name, private)
			}
		}
		var packed bytes.Buffer
		w, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, name+".gz"), packed.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// alwaysEmpty are the tables that have rows only inside one transaction, or, as dropped, until the
// next cleaning.
var alwaysEmpty = []string{"total_changes", "photo_changes", "moved_tape_changes", "dropped"}

// restOfTheCatalog has a row for each table in which a year leaves none. Everything is invented.
const restOfTheCatalog = `
INSERT INTO settings (key, value) VALUES ('version', '2'), ('notify.quiet_from', '"22:30"');
INSERT INTO idempotency_keys (caller, key, fingerprint, created_at, status, content_type, body)
	VALUES ('tok_a1b2c3d4', 'key-1', zeroblob(32), 1767000000, 200, 'application/json', CAST('{}' AS BLOB));
INSERT INTO tokens (id, name, scope, hash, created_at) VALUES ('tok_a1b2c3d4', 'home automation', 'read', randomblob(32), 1767000000);
INSERT INTO revoked_tokens (hash, name, revoked_at) VALUES (randomblob(32), 'old script', 1767000000);
INSERT INTO exclusions (path) VALUES ('downloads');
INSERT INTO label_layouts (kind, width, height, columns, rows, top, "left", gap_x, gap_y, shift_x, shift_y, barcode, next_free, version)
	VALUES ('cartridge', 70, 16.9, 3, 17, 4.85, 0, 0, 0, 0.5, 0, 1, 4, 2);
INSERT INTO printed_labels (number, kind, complete) VALUES ('T901', 'cartridge', 0), ('T902', 'cartridge', 0);
INSERT INTO job_items (job, n, item) SELECT max(id), 1, 1 FROM jobs;
INSERT INTO announced_files (job, tape, files) SELECT max(id), 2, '[]' FROM jobs;
INSERT INTO accepted_suggestions (collection_id, suggestion, details) SELECT id, 'films', '{}' FROM collections WHERE slug = 'films';
INSERT INTO first_order (turn, collection_id) SELECT 1, id FROM collections WHERE slug = 'films' ON CONFLICT DO NOTHING;
INSERT INTO attribute_sets (id, hash, attributes) VALUES (1, -8312606973575083080, x'000c757365722e636f6d6d656e740568656c6c6f');
UPDATE files SET attributes_id = 1 WHERE id = (SELECT min(id) FROM files);
INSERT INTO write_holds (collection_id, job, reason, waiting_bytes) SELECT id, 1, 'cancelled', 1000 FROM collections WHERE slug = 'films';
INSERT INTO restore_files (job, n, path, file_id, version, sha256)
	SELECT (SELECT max(id) FROM jobs), 1, 'restored/film.mkv', (SELECT min(id) FROM files), 1, zeroblob(32);
INSERT INTO restore_reads (job, tape_id, partition, start_block, offset, n, tape_file, size)
	SELECT (SELECT max(id) FROM jobs), tape_id, 'b', 10, 0, 1, id, 1000 FROM tape_files LIMIT 1;
INSERT INTO copy_holds (volume_id, copy, job, reason) SELECT max(id), 3, 1, 'failed' FROM volumes;
INSERT INTO recovery_tapes (volume_uuid, state, since) VALUES ('00000000-0000-4000-8000-000000000001', 'skipped', 1767000000);
INSERT INTO snapshot_skips (collection_id, skipped_at) SELECT id, 1767000000 FROM collections WHERE kind = 'snapshot';
INSERT INTO snapshot_holds (snapshot_id, copy, job, reason) SELECT max(id), 3, 1, 'cancelled' FROM snapshots;
INSERT INTO ejections (drive, state, stay, cartridge, tape, name, blank, at) SELECT serial, 'out', '1', '', 'T002', '', 0, 1767000000 FROM drives;
INSERT INTO buffer_answers (source, answer, at) VALUES ('films', 'not_now', 1767000000);
INSERT INTO drive_checks (drive, volume_uuid, checked_at, files, unreadable, readable)
	SELECT serial, '00000000-0000-4000-8000-000000000001', 1767000000, 5, 1, 1 FROM drives;
INSERT INTO generation_plan (id, generation, applied_at) VALUES (1, 6, 1767000000);
INSERT INTO case_form (id, kind) VALUES (1, 'insert');
INSERT INTO tape_marks (tape_id, state, at) SELECT max(id), 'done', 1767000000 FROM tapes;
INSERT INTO library_names (name) VALUES ('0badcafe')`

const restOfThePreviews = `
INSERT INTO entry_images (id, jpeg) VALUES (1, x'ffd8ffd9');
INSERT INTO entry_pictures (collection_id, sha256, version, run, tries, image_id, bytes) VALUES (4, zeroblob(32), 1, 1, 0, 1, 4)`
