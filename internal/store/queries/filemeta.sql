-- name: FindOwner :one
SELECT id FROM owners WHERE uid = ? AND gid = ? AND mode = ?;

-- name: AddOwner :one
INSERT INTO owners (uid, gid, mode) VALUES (?, ?, ?) RETURNING id;

-- name: ListOwners :many
SELECT * FROM owners WHERE id IN (sqlc.slice(ids));

-- name: SetFileOwner :exec
UPDATE files SET owner_id = ? WHERE id = ?;

-- name: FindAttributeSet :one
SELECT id FROM attribute_sets WHERE hash = ? AND attributes = ?;

-- name: AddAttributeSet :one
INSERT INTO attribute_sets (hash, attributes) VALUES (?, ?) RETURNING id;

-- name: ListAttributeSets :many
SELECT * FROM attribute_sets WHERE id IN (sqlc.slice(ids));

-- name: SetFileAttributes :exec
UPDATE files SET attributes_id = ? WHERE id = ?;

-- For a file that goes back to an older version.
-- name: TakePastDetails :exec
UPDATE files SET owner_id = (SELECT v.owner_id FROM past_versions v WHERE v.file_id = files.id AND v.n = @n),
    attributes_id = (SELECT v.attributes_id FROM past_versions v WHERE v.file_id = files.id AND v.n = @n)
WHERE files.id = @file;

-- name: HasAttributeSets :one
SELECT CAST(EXISTS (SELECT 1 FROM attribute_sets) AS INTEGER) AS has;

-- Triggers delete the sets.
-- name: ForgetFileAttributes :exec
UPDATE files SET attributes_id = NULL WHERE attributes_id IS NOT NULL;

-- name: ForgetPastAttributes :exec
UPDATE past_versions SET attributes_id = NULL WHERE attributes_id IS NOT NULL;

-- name: AddContentType :exec
INSERT INTO content_types (name) VALUES (?) ON CONFLICT (name) DO NOTHING;

-- name: ListContentTypes :many
SELECT * FROM content_types WHERE id IN (sqlc.slice(ids));

-- name: SetContentType :exec
UPDATE contents SET type_id = (SELECT t.id FROM content_types t WHERE t.name = @name)
WHERE contents.id = @content AND type_id IS NOT (SELECT t.id FROM content_types t WHERE t.name = @name);
