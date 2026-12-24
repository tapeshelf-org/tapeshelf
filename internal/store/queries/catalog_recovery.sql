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

-- The user ends the setup once more, after looking at everything. No tape has the addresses for
-- notifications, so a test of them says nothing any more.
-- name: ReopenSetup :exec
UPDATE setup_state SET ended_at = NULL, tested_channel = '';

-- name: CountTapeFiles :one
SELECT count(*) FROM tape_files WHERE tape_id = ?;

-- Whether a tape has something at a place. Empty files have no place, so only the file
-- tells them apart.
-- name: FindRecorded :one
SELECT id FROM tape_files
WHERE tape_id = @tape AND partition = @partition AND start_block = @start_block AND (@partition <> '' OR file_id = @file)
LIMIT 1;

-- How much a catalog has at a place on a tape.
-- name: CountRecordedAt :one
SELECT count(*) FROM tape_files WHERE tape_id = @tape AND partition = @partition AND start_block = @start_block;

-- name: ListLibraryNames :many
SELECT name FROM library_names ORDER BY name;

-- name: AddLibraryName :exec
INSERT INTO library_names (name)
SELECT @name WHERE @name <> '' AND NOT EXISTS (SELECT 1 FROM catalog_backup WHERE owner = @name)
ON CONFLICT DO NOTHING;
