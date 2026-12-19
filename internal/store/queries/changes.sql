-- name: CountWaitingItems :one
SELECT count(*) FROM items WHERE collection_id = ? AND waiting_files > 0;

-- The last scan that had ended before a time. One that ends in the same second does
-- not count, because it can have ended later.
-- name: GetLastScanBefore :one
SELECT id FROM scans WHERE finished_at < ? ORDER BY id DESC LIMIT 1;

-- name: ListGoneTotals :many
SELECT * FROM gone_totals WHERE collection_id = @collection AND scan_id > @since AND files > 0 ORDER BY scan_id, nas;

-- The files that one scan found deleted or moved away. The first condition on nas
-- follows from the second. It tells SQLite that the index has all of them. The
-- parameters have no names, because sqlc numbers named ones, and then the list in
-- the middle would shift the last one.
-- name: ListGoneFiles :many
SELECT sqlc.embed(f), d.collection_id FROM files f CROSS JOIN dirs d ON d.id = f.dir_id
WHERE f.nas IN (1, 2) AND f.nas = ? AND f.scan_id = ? AND f.id > ? AND d.collection_id IN (sqlc.slice(collections))
ORDER BY f.id LIMIT ?;

-- name: ListScansByID :many
SELECT * FROM scans WHERE id IN (sqlc.slice(ids));
