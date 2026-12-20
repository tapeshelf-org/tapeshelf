-- name: ListPreviews :many
SELECT sha256, px, version, made_at, failure, image_id, bytes, loaded_at FROM previews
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
    image_id = excluded.image_id, bytes = excluded.bytes, loaded_at = NULL;

-- A picture from a tape.
-- name: SetLoadedPreview :exec
INSERT INTO previews (sha256, collection_id, px, version, made_at, image_id, bytes, loaded_at)
VALUES (@sha256, @collection, @px, @version, @at, @image, @bytes, @at)
ON CONFLICT (sha256, collection_id) DO UPDATE SET
    px = excluded.px, version = excluded.version, made_at = excluded.made_at, failure = NULL,
    image_id = excluded.image_id, bytes = excluded.bytes, loaded_at = excluded.loaded_at;

-- It keeps a picture from before.
-- name: SetPreviewFailure :exec
INSERT INTO previews (sha256, collection_id, px, version, made_at, failure) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (sha256, collection_id) DO UPDATE SET
    px = excluded.px, version = excluded.version, made_at = excluded.made_at, failure = excluded.failure;

-- name: ListPreviewUsage :many
SELECT * FROM usage WHERE bytes > 0;

-- Goes on after a row.
-- name: ListPreviewOwners :many
SELECT sha256, collection_id FROM previews
WHERE sha256 >= @sha256 AND (sha256 > @sha256 OR collection_id > @collection)
ORDER BY sha256, collection_id LIMIT @count;

-- name: DeletePreview :exec
DELETE FROM previews WHERE sha256 = ? AND collection_id = ?;

-- The contents whose picture is here and on a tape too. Those that were loaded after a time
-- are left out. It goes on after a content.
-- name: ListPreviewsOnTapesToo :many
SELECT p.sha256 FROM previews p
WHERE p.sha256 > @after AND p.collection_id = @collection AND p.image_id IS NOT NULL
    AND coalesce(p.loaded_at, 0) <= CAST(@loaded_until AS INTEGER)
    AND EXISTS (SELECT 1 FROM on_tapes o WHERE o.sha256 = p.sha256 AND o.good = 1)
ORDER BY p.sha256 LIMIT @count;

-- How many pictures of a collection are here, and how many of them are on one of some volumes
-- too. It reads all rows of the collection, and is for somebody who wants to delete them.
-- name: CountPreviewsToDelete :one
SELECT count(*) AS files, CAST(coalesce(sum(bytes), 0) AS INTEGER) AS bytes,
    CAST(coalesce(sum(safe), 0) AS INTEGER) AS safe_files, CAST(coalesce(sum(bytes * safe), 0) AS INTEGER) AS safe_bytes
FROM (
    SELECT p.bytes, EXISTS (
        SELECT 1 FROM on_tapes o CROSS JOIN tapes t ON t.id = o.tape
        WHERE o.sha256 = p.sha256 AND o.good = 1 AND t.collection_id = @collection AND t.uuid IN (sqlc.slice(volumes))
    ) AS safe
    FROM previews p WHERE p.collection_id = @collection AND p.image_id IS NOT NULL
);

-- The row stays, so that nobody makes the picture again. A trigger notes the picture in
-- dropped, and Previews.Clean deletes it.
-- name: DropPreviewImage :exec
UPDATE previews SET image_id = NULL, bytes = 0, loaded_at = NULL WHERE sha256 = ? AND collection_id = ?;

-- name: FindPreviewTape :one
SELECT id FROM tapes WHERE uuid = ?;

-- name: AddPreviewTape :one
INSERT INTO tapes (uuid, collection_id) VALUES (?, ?)
ON CONFLICT (uuid) DO UPDATE SET collection_id = excluded.collection_id RETURNING id;

-- name: SetPreviewOnTape :exec
INSERT INTO on_tapes (sha256, tape, zip, good) VALUES (?, ?, ?, 1)
ON CONFLICT (sha256, tape) DO UPDATE SET zip = excluded.zip, good = excluded.good;

-- zip is 0 for all zip files of the tape. It reads all rows, because it is rare that one is
-- damaged.
-- name: DoubtPreviewsOnTape :exec
UPDATE on_tapes SET good = 0 WHERE tape = @tape AND (zip = @zip OR @zip = 0);

-- name: ListPreviewsOnTapes :many
SELECT o.sha256, o.good, t.uuid FROM on_tapes o CROSS JOIN tapes t ON t.id = o.tape
WHERE t.collection_id = @collection AND o.sha256 IN (sqlc.slice(hashes));

-- The tapes of which somebody knows what previews they have.
-- name: ListPreviewVolumes :many
SELECT uuid FROM tapes;

-- How many previews a tape has, and how many of them are not here. It reads all rows, and
-- somebody who asks for it is going to fetch a tape.
-- name: CountPreviewsOnTape :one
SELECT count(*) AS files, CAST(coalesce(sum(p.image_id IS NULL), 0) AS INTEGER) AS missing
FROM tapes t CROSS JOIN on_tapes o ON o.tape = t.id LEFT JOIN previews p ON p.sha256 = o.sha256 AND p.collection_id = t.collection_id
WHERE t.uuid = ?;

-- The images come first, and then their notes, in one transaction.
-- name: DeleteDroppedImages :execrows
DELETE FROM images WHERE id IN (SELECT image_id FROM dropped ORDER BY image_id LIMIT ?);

-- name: ForgetDroppedImages :execrows
DELETE FROM dropped WHERE image_id IN (SELECT image_id FROM dropped ORDER BY image_id LIMIT ?);
