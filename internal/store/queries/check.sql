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
