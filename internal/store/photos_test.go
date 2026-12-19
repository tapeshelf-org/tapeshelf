package store

import (
	"maps"
	"testing"
	"testing/fstest"
	"time"
)

func TestOnTheWall(t *testing.T) {
	east, west := time.FixedZone("", 13*3600), time.FixedZone("", -10*3600)
	for _, tt := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2019, 12, 31, 23, 30, 0, 0, east), "2019-12-31 23:30:00"},
		{time.Date(2019, 12, 31, 23, 30, 0, 999, west), "2019-12-31 23:30:00"},
		{time.Date(1969, 12, 31, 23, 30, 0, 1, west), "1969-12-31 23:30:00"},
	} {
		if got := time.Unix(onTheWall(tt.at), 0).UTC().Format(time.DateTime); got != tt.want {
			t.Errorf("%v is %s on the wall, want %s", tt.at, got, tt.want)
		}
	}
}

// The first start after an update fills the page Photos.
func TestOldCatalogsGetPhotos(t *testing.T) {
	const first = "202612191842_add_photos.sql"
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
	mustExec(t, s, `INSERT INTO collections (id, slug, name, kind, label_name, items, created_at) VALUES (1, 'p', 'P', 'photos', 'P', 1, 0), (2, 'c', 'C', 'archive', 'C', 1, 0);
		INSERT INTO scans (id, started_at) VALUES (1, 0);
		INSERT INTO dirs (id, parent_id, collection_id, name) VALUES (1, NULL, 1, ''), (2, 1, 1, 'a'), (3, NULL, 2, '');
		INSERT INTO contents (id, collection_id, sha256, size, archived) VALUES (1, 1, CAST(printf('%032d', 1) AS BLOB), 5, 1), (2, 1, CAST(printf('%032d', 2) AS BLOB), 6, 0);
		INSERT INTO files (id, dir_id, name, size, mtime, nas, content_id, scan_id) VALUES
			(1, 2, 'x.jpg', 5, 0, 1, 1, 1), (2, 2, 'y.jpg', 6, 0, 0, 2, 1), (3, 2, 'z.txt', 7, 0, 0, NULL, 1), (4, 3, 'x.jpg', 8, 0, 0, NULL, 1);
		INSERT INTO photo_details (content_id, version, taken, taken_from, with_gps) VALUES (1, 1, 1577835000, 0, 0), (2, 1, 1577835000, 0, 0);
		INSERT INTO volumes (id, collection_id, number) VALUES (1, 1, 1);
		INSERT INTO tapes (id, prefix, number, digits, volume_id, copy, begun_at, barcode, volume_uuid, formatted_at) VALUES (9, 'T', 9, 3, 1, 1, 1, 'T00009L5', 'u9', 1);
		INSERT INTO tape_files (tape_id, partition, start_block, size, content_id, file_id, written_at) VALUES (9, 'b', 5, 5, 1, 1, 0);
		UPDATE tape_files SET readable = 1;
		DELETE FROM total_changes`)
	mustClose(t, s)

	s, err = Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const want = "1 201912 0 1 6 0, 1 201912 9 1 5 1"
	got := query[string](t, s.readers, `SELECT group_concat(concat_ws(' ', collection_id, month, tape_id, files, bytes, gone_files), ', ') FROM photo_months`)
	if got != want {
		t.Errorf("the months are %s, want %s", got, want)
	}
	if n := query[int](t, s.readers, "SELECT count(*) FROM photo_changes"); n != 0 {
		t.Errorf("%d files wait", n)
	}
}
