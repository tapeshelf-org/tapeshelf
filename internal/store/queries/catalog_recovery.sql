-- name: GetRecoveryState :one
SELECT * FROM recovery_state;

-- name: SetRecoveryState :exec
INSERT INTO recovery_state (id, state, made_of) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET state = excluded.state, made_of = excluded.made_of;

-- name: DeleteRecoveryState :exec
DELETE FROM recovery_state;

-- name: ListRecoveryTapes :many
SELECT * FROM recovery_tapes ORDER BY volume_uuid;

-- name: SetRecoveryTape :exec
INSERT INTO recovery_tapes (volume_uuid, state, since) VALUES (?, ?, ?)
ON CONFLICT (volume_uuid) DO UPDATE SET state = excluded.state, since = min(since, excluded.since);

-- name: DeleteRecoveryTape :exec
DELETE FROM recovery_tapes WHERE volume_uuid = ?;

-- The recovery ends the setup once more, when the user has looked at everything.
-- name: ReopenSetup :exec
UPDATE setup_state SET ended_at = NULL;

-- name: CountTapeFiles :one
SELECT count(*) FROM tape_files WHERE tape_id = ?;

-- Whether a tape has something at a place. Empty files have no place, so only the file
-- tells them apart.
-- name: FindRecorded :one
SELECT id FROM tape_files
WHERE tape_id = @tape AND partition = @partition AND start_block = @start_block AND (@partition <> '' OR file_id = @file)
LIMIT 1;
