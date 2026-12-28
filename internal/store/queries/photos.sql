-- What is known of some contents, to find those that nobody has looked at yet.
-- name: ListPhotoContents :many
SELECT c.id, c.sha256, CAST(coalesce(p.version, 0) AS INTEGER) AS version, CAST(coalesce(p.with_gps, 0) AS INTEGER) AS with_gps
FROM contents c LEFT JOIN photo_details p ON p.content_id = c.id WHERE c.id IN (sqlc.slice(ids));

-- name: ListPhotoDetails :many
SELECT * FROM photo_details WHERE content_id IN (sqlc.slice(contents));

-- name: ListPhotoDetailsByHash :many
SELECT c.sha256, sqlc.embed(p) FROM contents c JOIN photo_details p ON p.content_id = c.id
WHERE c.collection_id = @collection AND c.sha256 IN (sqlc.slice(hashes));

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

-- What store.addPhotos needs of the files in photo_changes. It is in photo_changes and
-- not in files if the file was deleted.
-- name: ListPhotoChanges :many
SELECT f.id, f.name, f.nas, f.n, f.size, f.mtime, f.content_id, d.collection_id, k.kind,
    CAST(coalesce(c.archived, 0) AS INTEGER) AS archived
FROM photo_changes x CROSS JOIN files f ON f.id = x.file_id CROSS JOIN dirs d ON d.id = f.dir_id
    CROSS JOIN collections k ON k.id = d.collection_id LEFT JOIN contents c ON c.id = f.content_id
WHERE x.file_id > @after ORDER BY x.file_id LIMIT @count;

-- name: AnyPhotoChange :one
SELECT EXISTS (SELECT 1 FROM photo_changes);

-- name: ForgetPhotoChanges :exec
DELETE FROM photo_changes;

-- name: ListPhotoRows :many
SELECT * FROM photos WHERE file_id IN (sqlc.slice(files));

-- Those of some files that are on the list of a job, or whose first copy is on its tape.
-- name: ListFilesOfVolume :many
SELECT f.id FROM files f WHERE f.id IN (sqlc.slice(files)) AND (
    EXISTS (SELECT 1 FROM job_items l WHERE l.item = f.item_id AND l.job = ?)
    OR EXISTS (SELECT 1 FROM photos p WHERE p.file_id = f.id AND p.tape_id = ? AND p.tape_id <> 0));

-- name: AddPhoto :exec
INSERT INTO photos (file_id, collection_id, month, tape_id, taken, size, content_id, gone) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeletePhoto :exec
DELETE FROM photos WHERE file_id = ?;

-- The tapes that have the beginning of some contents and count, with the number of the copy.
-- name: ListReadableDirect :many
SELECT t.content_id, t.tape_id, a.copy FROM tape_files t JOIN tapes a ON a.id = t.tape_id
WHERE t.content_id IN (sqlc.slice(contents)) AND t.readable = 1 AND t.part_offset = 0;

-- name: ListReadablePacked :many
SELECT m.content_id, t.tape_id, a.copy FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id JOIN tapes a ON a.id = t.tape_id
WHERE m.content_id IN (sqlc.slice(contents)) AND t.readable = 1;

-- The files that have some contents now.
-- name: ListNamesWithContents :many
SELECT id, name, nas, content_id FROM files WHERE content_id IN (sqlc.slice(contents));

-- name: ListTakenOf :many
SELECT content_id, taken FROM photo_details WHERE content_id IN (sqlc.slice(contents));

-- name: ListPhotoMonths :many
SELECT * FROM photo_months WHERE collection_id = ?;

-- From which month to which one the photos on each tape are.
-- name: ListMonthsOnTapes :many
SELECT tape_id, CAST(min(month) AS INTEGER) AS oldest, CAST(max(month) AS INTEGER) AS newest
FROM photo_months WHERE tape_id <> 0 GROUP BY tape_id;

-- name: ListMonthsOnTape :many
SELECT month, CAST(sum(files) AS INTEGER) AS files, CAST(sum(bytes) AS INTEGER) AS bytes
FROM photo_months WHERE tape_id = ? GROUP BY month ORDER BY month;

-- The newest and the oldest photo of each month; content_id is NULL if nobody has read it.
-- name: ListPhotoMonthSamples :many
SELECT m.month, m.tape_id,
    CAST(coalesce((SELECT p.content_id FROM photos p WHERE p.collection_id = m.collection_id AND p.month = m.month AND p.tape_id = m.tape_id
        ORDER BY p.taken DESC LIMIT 1), 0) AS INTEGER) AS newest,
    CAST(coalesce((SELECT p.content_id FROM photos p WHERE p.collection_id = m.collection_id AND p.month = m.month AND p.tape_id = m.tape_id
        ORDER BY p.taken LIMIT 1), 0) AS INTEGER) AS oldest
FROM photo_months m WHERE m.collection_id = ?;

-- Goes on after a photo, from the newest to the oldest.
-- name: ListPhotosOfMonth :many
SELECT sqlc.embed(p), f.name, f.dir_id FROM photos p CROSS JOIN files f ON f.id = p.file_id
WHERE p.collection_id = @collection AND p.month = @month AND p.tape_id = @tape AND (p.taken, p.file_id) < (@taken, @file)
ORDER BY p.taken DESC, p.file_id DESC LIMIT @count;

-- name: ListPhotosByFile :many
SELECT p.collection_id, p.month, p.tape_id, p.size, p.gone, p.content_id, f.name, f.dir_id FROM files f CROSS JOIN photos p ON p.file_id = f.id
WHERE f.id BETWEEN @first AND @last;

-- The contents whose pictures stand for some files: those of the versions that the page
-- Photos shows, or the current ones.
-- name: ListPicturesOfFiles :many
SELECT f.id, d.collection_id, f.name, coalesce(p.content_id, f.content_id) AS content_id
FROM files f JOIN dirs d ON d.id = f.dir_id LEFT JOIN photos p ON p.file_id = f.id WHERE f.id IN (sqlc.slice(files));

-- name: ListHashes :many
SELECT id, sha256 FROM contents WHERE id IN (sqlc.slice(contents));

-- The photos of some months that a tape has, in the order in which the catalog got them. So
-- a photo that gets another month in between is neither missing nor there twice, as it could
-- be in the order of the page. It goes on after a file. A collection with many photos has
-- most of the rows here, so it reads the table and not the index.
-- name: ListPhotosOnTapes :many
SELECT file_id FROM photos NOT INDEXED
WHERE file_id > @after AND collection_id = @collection AND month >= @first_month AND month <= @last_month
    AND tape_id > 0 AND (CAST(@tape AS INTEGER) = 0 OR tape_id = @tape)
ORDER BY file_id LIMIT @count;
