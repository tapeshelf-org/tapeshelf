-- name: ListTokens :many
SELECT * FROM tokens ORDER BY created_at, name;

-- name: GetToken :one
SELECT * FROM tokens WHERE id = ?;

-- name: GetTokenByHash :one
SELECT * FROM tokens WHERE hash = ?;

-- name: AddToken :exec
INSERT INTO tokens (id, name, scope, hash, created_at) VALUES (?, ?, ?, ?, ?);

-- name: SetTokenUsed :exec
UPDATE tokens SET last_used_at = ? WHERE id = ?;

-- name: DeleteToken :execrows
DELETE FROM tokens WHERE id = ?;
