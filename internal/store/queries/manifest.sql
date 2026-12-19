-- The files that have one of the contents now, and those that had it in an earlier
-- version. Only their numbers, because thousands of empty files can share a content.
-- name: ListFilesNowWithContents :many
SELECT content_id, id FROM files WHERE content_id IN (sqlc.slice(contents));

-- name: ListFilesOnceWithContents :many
SELECT content_id, file_id FROM past_versions WHERE content_id IN (sqlc.slice(contents));

-- name: ListItemsByID :many
SELECT * FROM items WHERE id IN (sqlc.slice(ids));
