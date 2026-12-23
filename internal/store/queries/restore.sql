-- What a job still has to bring back; see internal/collection/restoring.

-- name: AddRestoreFile :exec
INSERT INTO restore_files (job, n, path, file_id, version, sha256) VALUES (?, ?, ?, ?, ?, ?);

-- name: FindRestoreFile :one
SELECT * FROM restore_files WHERE job = ? AND path = ?;

-- name: GetRestoreFile :one
SELECT * FROM restore_files WHERE job = ? AND n = ?;

-- name: ListRestoreFiles :many
SELECT * FROM restore_files WHERE job = @job AND n > @after ORDER BY n LIMIT @count;

-- Files in parts of which something is on the disk.
-- name: ListRestoreParts :many
SELECT * FROM restore_files WHERE job = ? AND done <> '' ORDER BY n;

-- name: SetRestoreFile :exec
UPDATE restore_files SET failed = ?, done = ? WHERE job = ? AND n = ?;

-- Another version takes the place of one that cannot be read.
-- name: SetRestoreFileVersion :exec
UPDATE restore_files SET version = ?, sha256 = ?, failed = '', done = '' WHERE job = ? AND n = ?;

-- The files of which something has to be read from a tape.
-- name: ListRestoreFilesOn :many
SELECT f.* FROM restore_files f
WHERE f.job = @job AND f.n > @after AND EXISTS (SELECT 1 FROM restore_reads r WHERE r.job = f.job AND r.n = f.n AND r.tape_id = @tape)
ORDER BY f.n LIMIT @count;

-- name: DeleteRestoreFile :exec
DELETE FROM restore_files WHERE job = ? AND n = ?;

-- name: DeleteRestoreFiles :exec
DELETE FROM restore_files WHERE job = ?;

-- name: AddRestoreRead :exec
INSERT INTO restore_reads (job, tape_id, partition, start_block, offset, n, tape_file, size) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- The next ones on a tape, in its order.
-- name: ListRestoreReads :many
SELECT sqlc.embed(r), sqlc.embed(f)
FROM restore_reads r CROSS JOIN restore_files f ON f.job = r.job AND f.n = r.n
WHERE r.job = @job AND r.tape_id = @tape
ORDER BY r.partition, r.start_block, r.offset, r.n LIMIT @count;

-- name: SumRestoreReads :many
SELECT tape_id, count(*) AS reads, CAST(sum(size) AS INTEGER) AS bytes
FROM restore_reads WHERE job = ? GROUP BY tape_id ORDER BY tape_id;

-- name: CountRestoreReadsOf :one
SELECT count(*) FROM restore_reads WHERE job = ? AND n = ?;

-- name: DeleteRestoreRead :exec
DELETE FROM restore_reads WHERE job = ? AND tape_id = ? AND partition = ? AND start_block = ? AND offset = ? AND n = ?;

-- name: DeleteRestoreReadsOf :exec
DELETE FROM restore_reads WHERE job = ? AND n = ?;

-- What no tape has as a copy that counts of a directory and everything below it, by the tapes that have it all the
-- same: one row for each different set of tapes, as in SumSnapshotBelow. Of each file, it is the newest version that is on
-- a tape in the right condition, as a restore takes it. With an item, only the files of that one. A file in parts has a
-- row of its own, with its number in split, because several tapes together can have it. A file that was moved before a
-- tape got it under this path comes back where it went, so it is not here. Most files are archived, and nothing else is
-- looked up for these.
-- name: SumRestBelow :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id)
SELECT CAST(coalesce(s.tapes, '') AS TEXT) AS tapes, CAST(s.split AS INTEGER) AS split, count(*) AS files, CAST(sum(s.size) AS INTEGER) AS bytes
FROM (SELECT c.size,
        iif(EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = c.id AND t.size < c.size), newest.file, 0) AS split,
        (SELECT group_concat(has.tape, ' ') FROM (
            SELECT t.tape_id * 2 + t.readable AS tape FROM tape_files t WHERE t.content_id = c.id AND t.size = c.size
            UNION ALL
            SELECT t.tape_id * 2 + t.readable FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = c.id) has) AS tapes
    FROM (SELECT f.id AS file, iif(f.content_id IS NOT NULL AND (
                EXISTS (SELECT 1 FROM tape_files t JOIN tapes b ON b.id = t.tape_id WHERE t.content_id = f.content_id AND b.condition IN ('ok', 'damaged'))
                OR EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id JOIN tapes b ON b.id = t.tape_id WHERE m.content_id = f.content_id AND b.condition IN ('ok', 'damaged'))),
            f.content_id,
            (SELECT v.content_id FROM past_versions v WHERE v.file_id = f.id AND (
                EXISTS (SELECT 1 FROM tape_files t JOIN tapes b ON b.id = t.tape_id WHERE t.content_id = v.content_id AND b.condition IN ('ok', 'damaged'))
                OR EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id JOIN tapes b ON b.id = t.tape_id WHERE m.content_id = v.content_id AND b.condition IN ('ok', 'damaged')))
            ORDER BY v.n DESC LIMIT 1)) AS content
        FROM tree CROSS JOIN files f ON f.dir_id = tree.id LEFT JOIN contents a ON a.id = f.content_id
        WHERE coalesce(a.archived, 0) = 0 AND (CAST(@item AS INTEGER) = 0 OR f.item_id = @item)
            AND (f.nas <> 2 OR EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
                OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.file_id = f.id)
                OR EXISTS (SELECT 1 FROM pack_members m WHERE m.content_id = f.content_id AND m.file_id = f.id))) newest
    CROSS JOIN contents c ON c.id = newest.content
    WHERE c.archived = 0) s
GROUP BY s.tapes, s.split;
