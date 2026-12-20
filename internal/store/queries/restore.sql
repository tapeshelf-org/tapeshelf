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
