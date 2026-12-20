-- The pictures of the entries that exporters describe; see internal/preview/entries.go.

-- name: GetEntryPicture :one
SELECT i.jpeg, p.version FROM entry_pictures p CROSS JOIN entry_images i ON i.id = p.image_id WHERE p.collection_id = ? AND p.sha256 = ?;

-- The pictures of a collection that are there, by their hash. It goes on after one.
-- name: ListEntryPictures :many
SELECT sha256, bytes FROM entry_pictures
WHERE collection_id = @collection AND sha256 > @after AND image_id IS NOT NULL
ORDER BY sha256 LIMIT @count;

-- name: ListEntryPicturesOf :many
SELECT sha256, bytes, version FROM entry_pictures WHERE collection_id = @collection AND image_id IS NOT NULL AND sha256 IN (sqlc.slice(hashes));

-- Everything that was tried, also without a picture.
-- name: ListEntryPictureTries :many
SELECT sha256, version, run, tries FROM entry_pictures
WHERE collection_id = @collection AND sha256 > @after
ORDER BY sha256 LIMIT @count;

-- name: CountEntryPictures :one
SELECT count(*) AS pictures, CAST(coalesce(sum(bytes), 0) AS INTEGER) AS bytes FROM entry_pictures WHERE collection_id = ? AND image_id IS NOT NULL;

-- name: CountFailedEntryPictures :one
SELECT count(*) FROM entry_pictures WHERE collection_id = ? AND failure IS NOT NULL AND image_id IS NULL;

-- name: ListFailedEntryPictures :many
SELECT name, failure FROM entry_pictures WHERE collection_id = ? AND failure IS NOT NULL AND image_id IS NULL LIMIT ?;

-- name: AddEntryImage :one
INSERT INTO entry_images (jpeg) VALUES (?) RETURNING id;

-- name: SetEntryPicture :exec
INSERT INTO entry_pictures (collection_id, sha256, version, run, tries, image_id, bytes) VALUES (?, ?, ?, ?, 0, ?, ?)
ON CONFLICT (collection_id, sha256) DO UPDATE SET version = excluded.version, run = excluded.run, tries = 0, name = '', failure = NULL,
    image_id = excluded.image_id, bytes = excluded.bytes;

-- It keeps a picture from before, and counts the failures of one version.
-- name: SetEntryPictureFailure :exec
INSERT INTO entry_pictures (collection_id, sha256, version, run, tries, name, failure) VALUES (?, ?, ?, ?, 1, ?, ?)
ON CONFLICT (collection_id, sha256) DO UPDATE SET tries = CASE WHEN version = excluded.version THEN tries + 1 ELSE 1 END,
    version = excluded.version, run = excluded.run, name = excluded.name, failure = excluded.failure;

-- name: DeleteEntryPicture :exec
DELETE FROM entry_pictures WHERE collection_id = ? AND sha256 = ?;

-- The first collection after one that has rows.
-- name: NextEntryPictureCollection :one
SELECT collection_id FROM entry_pictures WHERE collection_id > ? ORDER BY collection_id LIMIT 1;
