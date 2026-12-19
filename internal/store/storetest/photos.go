package storetest

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// photos inserts $PHOTOS photos at once, because a test with the race detector has no time
// to record them one by one. The triggers see the same as after a scan and a job:
//
//   - The files photos/<n>/IMG_<n>.JPG, 100 in each folder, and a text next to every tenth.
//   - The details of four of five, which were taken on the days since 2001, some a day.
//   - The tape $TAPE has the first half, of which every third is gone from the NAS.
const photos = `
CREATE TEMP TABLE n AS WITH RECURSIVE c (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < $PHOTOS) SELECT i FROM c;
INSERT INTO dirs (id, parent_id, collection_id, name) SELECT 1000000, id, collection_id, 'photos' FROM dirs WHERE collection_id = $COLLECTION AND parent_id IS NULL;
INSERT INTO dirs (id, parent_id, collection_id, name) SELECT 1000001 + i, 1000000, $COLLECTION, i FROM n WHERE i <= $PHOTOS / 100;
INSERT INTO contents (id, collection_id, sha256, size) SELECT i, $COLLECTION, CAST(printf('%032d', i) AS BLOB), 1000 + i FROM n;
INSERT INTO files (id, dir_id, name, size, mtime, content_id, scan_id)
SELECT i, 1000002 + (i - 1) / 100, printf('IMG_%06d.JPG', i), 1000 + i, (1600000000 + i) * 1000000000, i, $SCAN FROM n;
INSERT INTO files (id, dir_id, name, size, mtime, scan_id)
SELECT $PHOTOS + i, 1000002 + (i - 1) / 100, printf('IMG_%06d.xmp', i), 10, (1600000000 + i) * 1000000000, $SCAN FROM n WHERE i % 10 = 0;
INSERT INTO photo_details (content_id, version, taken, taken_from, camera, with_gps)
SELECT i, 1, 978307200 + (i * 7919 % 9000) * 86400 + i % 50 * 60, 0, 'Camera', 0 FROM n WHERE i % 5 <> 0;
INSERT INTO tape_files (id, tape_id, partition, start_block, size, content_id, file_id, written_at)
SELECT i, $TAPE, 'b', i, 1000 + i, i, i, 1600000000 FROM n WHERE i <= $PHOTOS / 2;
UPDATE tape_files SET readable = 1 WHERE id <= $PHOTOS / 2;
UPDATE files SET nas = 1 WHERE id <= $PHOTOS / 2 AND id % 3 = 0;
DROP TABLE n;
`

// FillPhotos inserts photos into a collection of the kind Photos that has no file yet, in
// a store from this package without any other file. The tape belongs to the collection.
func FillPhotos(t testing.TB, s *store.Store, collection, scan, tape int64, count int) {
	t.Helper()
	dir, ok := directories.Load(s)
	if !ok {
		t.Fatal("storetest: this store is not from storetest, or it is closed")
	}
	dsn := url.URL{Scheme: "file", Path: filepath.Join(dir.(string), store.FileName), RawQuery: "_txlock=immediate"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	number := func(name string) string {
		n := map[string]int64{"PHOTOS": int64(count), "COLLECTION": collection, "SCAN": scan, "TAPE": tape}[name]
		return strconv.FormatInt(n, 10)
	}
	if _, err := tx.ExecContext(t.Context(), os.Expand(photos, number)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// The rest happens at the end of a transaction of the store.
	if err := s.WriteTx(t.Context(), func(*gen.Queries) error { return nil }); err != nil {
		t.Fatal(err)
	}
}
