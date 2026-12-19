-- name: DeleteIdempotencyKeysUntil :exec
DELETE FROM idempotency_keys WHERE created_at <= ?;

-- name: GetIdempotencyKey :one
SELECT * FROM idempotency_keys WHERE caller = ? AND key = ?;

-- name: AddIdempotencyKey :exec
INSERT INTO idempotency_keys (caller, key, fingerprint, created_at) VALUES (?, ?, ?, ?);

-- name: StoreIdempotentAnswer :exec
UPDATE idempotency_keys SET status = ?, content_type = ?, body = ?
WHERE caller = ? AND key = ?;

-- name: DeleteIdempotencyKey :exec
DELETE FROM idempotency_keys WHERE caller = ? AND key = ?;
