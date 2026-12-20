-- name: ListEjections :many
SELECT * FROM ejections ORDER BY drive;

-- name: GetEjection :one
SELECT * FROM ejections WHERE drive = ?;

-- name: SetEjection :exec
REPLACE INTO ejections (drive, state, stay, cartridge, tape, name, blank, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteEjection :exec
DELETE FROM ejections WHERE drive = ?;
