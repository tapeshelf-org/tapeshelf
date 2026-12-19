-- What is known of some contents, to find those that nobody has looked at yet.
-- name: ListPhotoContents :many
SELECT c.id, c.sha256, CAST(coalesce(p.version, 0) AS INTEGER) AS version, CAST(coalesce(p.with_gps, 0) AS INTEGER) AS with_gps
FROM contents c LEFT JOIN photo_details p ON p.content_id = c.id WHERE c.id IN (sqlc.slice(ids));

-- name: ListPhotoDetails :many
SELECT * FROM photo_details WHERE content_id IN (sqlc.slice(contents));

-- It writes nothing if the content is gone meanwhile.
-- name: SetPhotoDetails :exec
INSERT INTO photo_details (content_id, version, taken, taken_from, utc_offset, camera, duration_ms, latitude, longitude, with_gps)
SELECT c.id, @version, @taken, @taken_from, sqlc.narg(utc_offset), @camera, sqlc.narg(duration_ms), sqlc.narg(latitude), sqlc.narg(longitude), @with_gps
FROM contents c WHERE c.id = @content AND c.collection_id = @collection
ON CONFLICT (content_id) DO UPDATE SET
    version = excluded.version, taken = excluded.taken, taken_from = excluded.taken_from, utc_offset = excluded.utc_offset,
    camera = excluded.camera, duration_ms = excluded.duration_ms,
    latitude = excluded.latitude, longitude = excluded.longitude, with_gps = excluded.with_gps;

-- Somebody has switched them off, which is rare.
-- name: DeletePhotoPositions :exec
UPDATE photo_details SET latitude = NULL, longitude = NULL, with_gps = 0
WHERE with_gps = 1 AND (SELECT c.collection_id FROM contents c WHERE c.id = content_id) = @collection;

-- name: DeletePhotoDetails :exec
DELETE FROM photo_details WHERE (SELECT c.collection_id FROM contents c WHERE c.id = content_id) = @collection;

-- The collections that have some contents.
-- name: ListContentOwners :many
SELECT sha256, collection_id FROM contents WHERE sha256 IN (sqlc.slice(hashes));
