-- name: GetSearchProgress :one
SELECT next_block FROM search_progress;

-- name: SetSearchProgress :exec
UPDATE search_progress SET next_block = ?;

-- 0 without a file.
-- name: GetLastFile :one
SELECT CAST(coalesce(max(id), 0) AS INTEGER) FROM files;

-- What a search compares with the words, for the files of a block or of a part of it.
-- name: ListPathsOfFiles :many
SELECT id, dir_id, name, nas FROM files WHERE id BETWEEN @first AND @last ORDER BY id;

-- The blocks in which a file can match. Without the casts, sqlc does not accept rowid.
-- name: FindBlocks :many
SELECT CAST(s.rowid AS INTEGER) AS block FROM search(CAST(@pieces AS TEXT)) s
WHERE s.rowid BETWEEN CAST(@first AS INTEGER) AND CAST(@last_block AS INTEGER) ORDER BY s.rowid LIMIT @count;

-- name: SetBlock :exec
INSERT INTO search_blocks (block, pieces) VALUES (?, ?);
