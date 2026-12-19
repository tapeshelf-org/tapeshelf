-- name: ListPreviews :many
SELECT sha256, px, version, made_at, failure, image_id, bytes FROM previews
WHERE collection_id = ? AND sha256 IN (sqlc.slice(hashes));

-- name: GetPreviewImage :one
SELECT i.jpeg FROM previews p JOIN images i ON i.id = p.image_id WHERE p.sha256 = ? AND p.collection_id = ?;

-- The same picture for another collection.
-- name: FindPreviewImage :one
SELECT i.jpeg FROM previews p JOIN images i ON i.id = p.image_id
WHERE p.sha256 = ? AND p.px = ? AND p.version = ? AND p.failure IS NULL LIMIT 1;

-- name: AddPreviewImage :one
INSERT INTO images (jpeg) VALUES (?) RETURNING id;

-- name: SetPreview :exec
INSERT INTO previews (sha256, collection_id, px, version, made_at, image_id, bytes) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (sha256, collection_id) DO UPDATE SET
    px = excluded.px, version = excluded.version, made_at = excluded.made_at, failure = NULL,
    image_id = excluded.image_id, bytes = excluded.bytes;

-- It keeps a picture from before.
-- name: SetPreviewFailure :exec
INSERT INTO previews (sha256, collection_id, px, version, made_at, failure) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (sha256, collection_id) DO UPDATE SET
    px = excluded.px, version = excluded.version, made_at = excluded.made_at, failure = excluded.failure;

-- name: SumPreviews :many
SELECT collection_id, CAST(sum(bytes) AS INTEGER) AS bytes FROM previews GROUP BY collection_id;

-- Goes on after a row.
-- name: ListPreviewOwners :many
SELECT sha256, collection_id FROM previews
WHERE sha256 >= @sha256 AND (sha256 > @sha256 OR collection_id > @collection)
ORDER BY sha256, collection_id LIMIT @count;

-- name: DeletePreview :exec
DELETE FROM previews WHERE sha256 = ? AND collection_id = ?;
