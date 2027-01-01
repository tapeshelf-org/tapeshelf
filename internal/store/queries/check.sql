-- For the check of a whole tape; see internal/catalog/unreadable.go.

-- Everything on a tape in its order, with what must be there. For a pack, the columns of the
-- content are NULL. failed means that the last check could not read it.
-- name: ListToCheck :many
SELECT sqlc.embed(t), c.sha256, c.size AS content_size,
    CAST(EXISTS (SELECT 1 FROM unreadable_files u WHERE u.tape_file = t.id) AS INTEGER) AS failed
FROM tape_files t LEFT JOIN contents c ON c.id = t.content_id
WHERE t.tape_id = @tape
    AND (t.partition <> @partition OR t.start_block >= @start_block) AND t.id <> @id -- as in ListTapeFiles
    AND (t.partition, t.start_block, t.id) > (@partition, @start_block, @id)
ORDER BY t.partition, t.start_block, t.id LIMIT @count;

-- What was read back once. A part of a file that is larger than a tape is a file here.
-- name: SumToCheck :one
SELECT CAST(coalesce(sum(t.size), 0) AS INTEGER) AS bytes,
    CAST(coalesce(sum(CASE WHEN t.pack_id IS NULL THEN 1 ELSE (SELECT count(*) FROM pack_members m WHERE m.pack_id = t.pack_id) END), 0) AS INTEGER) AS files
FROM tape_files t WHERE t.tape_id = @tape AND t.verified_at IS NOT NULL;

-- name: WasReadBack :one
SELECT EXISTS (SELECT 1 FROM tape_files WHERE tape_id = ? AND verified_at IS NOT NULL);

-- Whether a check or a recovery has added something that counts from a tape itself. What a job has written has its job.
-- name: LearnedSince :one
SELECT EXISTS (SELECT 1 FROM tape_files WHERE tape_id = ? AND job_id IS NULL AND verified_at > ?);

-- name: AddUnreadableFile :exec
INSERT INTO unreadable_files (tape_file, offset, tape_id) SELECT t.id, CAST(@offset AS INTEGER), t.tape_id FROM tape_files t WHERE t.id = @tape_file;

-- name: DeleteUnreadableFiles :execrows
DELETE FROM unreadable_files WHERE tape_file = ?;

-- name: ListUnreadableFiles :many
SELECT u.offset, sqlc.embed(t), m.content_id AS member_content, m.file_id AS member_file
FROM unreadable_files u JOIN tape_files t ON t.id = u.tape_file
LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset
WHERE u.tape_id = @tape AND u.tape_file >= @file AND (u.tape_file, u.offset) > (@file, @offset)
ORDER BY u.tape_file, u.offset LIMIT @count;

-- Up to where a check has read a tape. An older one that has come further stays, because what
-- is behind was read then.
-- name: SetTapeReading :exec
INSERT INTO tape_readings (tape_id, began_at, partition, start_block, tape_file) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (tape_id) DO UPDATE SET began_at = excluded.began_at, partition = excluded.partition, start_block = excluded.start_block, tape_file = excluded.tape_file
WHERE (excluded.partition, excluded.start_block, excluded.tape_file) >= (tape_readings.partition, tape_readings.start_block, tape_readings.tape_file);

-- name: GetTapeReading :one
SELECT * FROM tape_readings WHERE tape_id = ?;

-- name: DeleteTapeReading :exec
DELETE FROM tape_readings WHERE tape_id = ?;

-- Every reading without its files: when the check began, and whether a file in front of the
-- place up to which it has read cannot be read. There is one row for each tape at most.
-- name: ListTapeReadings :many
SELECT r.tape_id, r.began_at,
    CAST(EXISTS (
        SELECT 1 FROM unreadable_files u CROSS JOIN tape_files t ON t.id = u.tape_file
        WHERE u.tape_id = r.tape_id AND (t.partition, t.start_block, t.id) <= (r.partition, r.start_block, r.tape_file)
    ) AS INTEGER) AS unreadable
FROM tape_readings r;

-- How much of a tape is in front of the first file that the last reading could not read, or
-- nothing at all if there is none.
-- name: SumBeforeUnreadable :one
WITH first AS (
    SELECT t.partition, t.start_block, t.id, u.offset
    FROM tape_readings r CROSS JOIN unreadable_files u ON u.tape_id = r.tape_id CROSS JOIN tape_files t ON t.id = u.tape_file
    WHERE r.tape_id = @tape AND (t.partition, t.start_block, t.id) <= (r.partition, r.start_block, r.tape_file) ORDER BY t.partition, t.start_block, t.id, u.offset LIMIT 1
)
SELECT CAST(coalesce(sum(t.size), 0) AS INTEGER) AS bytes,
    CAST(coalesce(sum(CASE WHEN t.id = f.id THEN f.offset WHEN (t.partition, t.start_block, t.id) < (f.partition, f.start_block, f.id) THEN t.size ELSE 0 END), 0) AS INTEGER) AS front
FROM first f CROSS JOIN tape_files t WHERE t.tape_id = @tape;
