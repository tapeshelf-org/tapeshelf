//go:build scale

package scale

import (
	"fmt"
	"log/slog"
	"maps"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// checkGoneOnTapes measures the count used by the migration plan and the move page.
// A quarter of the present files disappear, throughout the household's many folders, so
// that more than a million are gone; half of them took the scale tier over its limit. The
// original fixture also has older versions, moved paths, packs and second copies.
// Triggers keep the count (dirs.kept_files), and it must equal both a count of its own
// and CountGoneOnTapes, which goes through the files.
func checkGoneOnTapes(t *testing.T, st *store.Store, dir string, h catalogtest.Household) {
	t.Helper()
	const limit = 100 * time.Millisecond // the other requests in TestCatalogOfFiveMillionFiles
	ctx, cat, bus := t.Context(), catalog.New(st), events.New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	integer := func(text string) int64 {
		t.Helper()
		n, err := strconv.ParseInt(text, 10, 64)
		must(err)
		return n
	}

	began, deleted := time.Now(), 0
	scan, err := cat.StartScan(ctx, catalogtest.Later.Add(time.Hour))
	must(err)
	// Get the real IDs, including the files added or renamed by the second scan.
	// One row per collection keeps the setup from retaining millions of formatted rows.
	for _, row := range storetest.Query(t, dir, `SELECT d.collection_id, group_concat(f.id) AS ids
		FROM files f JOIN dirs d ON d.id = f.dir_id
		WHERE f.nas = 0 AND f.id % 4 = 0 GROUP BY d.collection_id`) {
		collection, ids, ok := strings.Cut(strings.TrimSpace(row), " ids=")
		if !ok {
			t.Fatalf("unexpected file IDs: %.100s", row)
		}
		batch := catalog.Batch{Scan: scan, Collection: integer(strings.TrimPrefix(collection, "collection_id="))}
		for id := range strings.SplitSeq(ids, ",") {
			batch.Gone, deleted = append(batch.Gone, integer(id)), deleted+1
			if len(batch.Gone) == 2000 {
				_, err := cat.RecordScan(ctx, batch)
				must(err)
				batch.Gone = batch.Gone[:0]
			}
		}
		_, err := cat.RecordScan(ctx, batch)
		must(err)
	}
	must(cat.FinishScan(ctx, scan, catalogtest.Later.Add(2*time.Hour), nil))
	deleting := time.Since(began)
	stats := storetest.Query(t, dir,
		`SELECT count(*) AS files, count(DISTINCT dir_id) AS folders FROM files WHERE nas <> 0`)
	if len(stats) != 1 {
		t.Fatalf("unexpected gone file totals: %v", stats)
	}
	var gone, folders int64
	_, err = fmt.Sscanf(stats[0], "files=%d folders=%d", &gone, &folders)
	must(err)
	if gone < int64(h.Files/4) || folders < int64(h.Files/100) {
		t.Fatalf("only %d of %d files are gone, in %d folders", gone, h.Files, folders)
	}
	t.Logf("%d files are gone, in %d folders; deleting %d of them took %v (%.0f files/s)", gone, folders,
		deleted, deleting.Round(time.Second), float64(deleted)/deleting.Seconds())

	collections := collection.New(st, bus, storage.New(storage.Config{Root: t.TempDir(), Log: slog.New(slog.DiscardHandler), Bus: bus}))
	// Run the SQL from its source rather than keeping a second copy of the query.
	source, err := os.ReadFile("../../internal/store/queries/catalog.sql")
	must(err)
	_, query, ok := strings.Cut(string(source), "-- name: CountGoneOnTapes :one\n")
	if !ok {
		t.Fatal("CountGoneOnTapes is missing")
	}
	query, _, _ = strings.Cut(query, ";")
	// counted goes through the files of every collection, as the migration plan did before.
	counted := func() map[string]int64 {
		t.Helper()
		counts := map[string]int64{}
		started := time.Now()
		for slug, id := range h.Collections {
			rows := storetest.Query(t, dir, strings.ReplaceAll(query, "@collection", fmt.Sprint(id)))
			if n := integer(strings.TrimPrefix(strings.TrimSpace(rows[0]), "files=")); n > 0 {
				counts[slug] = n
			}
		}
		t.Logf("CountGoneOnTapes for all collections took %v", time.Since(started).Round(time.Millisecond))
		return counts
	}

	// Count from the actual verified locations on good tapes, independently of
	// contents.archived, the recursive folder totals and CountGoneOnTapes. No file in
	// this fixture is split across tapes. Every moved-away path was written before
	// the move, so none is a NeverHere path. DISTINCT counts versions and copies once.
	want := func() map[string]int64 {
		t.Helper()
		counts := map[string]int64{}
		for _, row := range storetest.Query(t, dir, `WITH saved(content_id) AS (
			SELECT tf.content_id FROM tape_files tf JOIN tapes t ON t.id = tf.tape_id
			WHERE tf.content_id IS NOT NULL AND tf.verified_at IS NOT NULL AND t.condition = 'ok'
			UNION
			SELECT m.content_id FROM pack_members m JOIN tape_files tf ON tf.pack_id = m.pack_id
			JOIN tapes t ON t.id = tf.tape_id WHERE tf.verified_at IS NOT NULL AND t.condition = 'ok'
		), versions(file_id, content_id) AS (
			SELECT id, content_id FROM files WHERE content_id IS NOT NULL
			UNION ALL SELECT file_id, content_id FROM past_versions
		)
		SELECT c.slug, count(DISTINCT f.id) AS files FROM versions v
		JOIN saved s ON s.content_id = v.content_id JOIN files f ON f.id = v.file_id
		JOIN dirs d ON d.id = f.dir_id JOIN collections c ON c.id = d.collection_id
		WHERE f.nas <> 0 GROUP BY c.slug`) {
			slug, files, ok := strings.Cut(strings.TrimSpace(row), " files=")
			if !ok {
				t.Fatalf("unexpected count: %s", row)
			}
			counts[strings.TrimPrefix(slug, "slug=")] = integer(files)
		}
		return counts
	}
	check := func(when string) map[string]int64 {
		t.Helper()
		expected := want()
		if got := counted(); !maps.Equal(got, expected) {
			t.Errorf("%s: CountGoneOnTapes = %v, want %v", when, got, expected)
		}
		// As in the other catalog checks, retry a slow request twice, keeping the
		// shortest time. Setup and the independent count are outside this interval.
		took := time.Hour
		for try := 0; try < 3 && took > limit; try++ {
			started := time.Now()
			got, err := collections.GoneOnTape(ctx)
			took = min(took, time.Since(started))
			must(err)
			if !maps.Equal(got, expected) {
				t.Fatalf("%s: GoneOnTape = %v, want %v", when, got, expected)
			}
		}
		t.Logf("%s: GoneOnTape = %v, shortest request %v (limit %v)", when, expected, took, limit)
		if took > limit {
			t.Errorf("%s: GoneOnTape takes %v, want %v at most", when, took, limit)
		}
		return expected
	}
	before := check("all tapes count")

	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + dir})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	tapes := library.New(st, bus, current)
	rows, err := st.Read().ListTapes(ctx)
	must(err)
	// Games still have their second copy. Photos lose both copies of a volume;
	// projects and docs lose their first volume, for which there is no second copy.
	lost := map[int64]bool{}
	for _, slug := range []string{"games", "photos", "projects", "docs"} {
		lost[h.Tapes[slug][0]] = true
	}
	lost[h.Copies[h.Tapes["photos"][0]]] = true
	for _, row := range rows {
		if lost[row.ID] {
			started := time.Now()
			_, err := tapes.Mark(ctx, fmt.Sprintf("%s%0*d", row.Prefix, row.Digits, row.Number), library.Lost)
			must(err)
			t.Logf("marking tape %d lost took %v", row.ID, time.Since(started).Round(time.Millisecond))
		}
	}
	after := check("some tapes are lost")
	if after["games"] != before["games"] || after["photos"] >= before["photos"] || after["projects"] >= before["projects"] || after["docs"] >= before["docs"] {
		t.Errorf("lost tapes did not exercise surviving copies and lost files: before %v, after %v", before, after)
	}
}
