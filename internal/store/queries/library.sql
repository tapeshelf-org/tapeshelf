-- name: ListVolumes :many
SELECT * FROM volumes ORDER BY collection_id, number;

-- name: AddVolume :one
INSERT INTO volumes (collection_id, number) VALUES (?, ?) RETURNING *;

-- name: DeleteVolumesWithoutTape :exec
DELETE FROM volumes WHERE id NOT IN (SELECT volume_id FROM tapes WHERE volume_id IS NOT NULL);

-- All tape numbers that are reserved or used, also those that never became a tape.
-- name: ListTapes :many
SELECT * FROM tapes ORDER BY prefix, number;

-- name: ListTapesByUUID :many
SELECT * FROM tapes WHERE volume_uuid IN (sqlc.slice('uuids'));

-- name: ReserveTape :one
INSERT INTO tapes (prefix, number, digits, volume_id, copy, job_id, replaces, kept_at, moved_by, first_volume) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: BeginTape :exec
UPDATE tapes SET begun_at = ?, cartridge = ?, generation = ?, barcode = ? WHERE id = ?;

-- The tape is where the drive is. chain is the first tape of the chain of snapshots that it goes on
-- with. Without that, a tape for snapshots begins a chain, and any other one has none.
-- name: FormatTape :exec
UPDATE tapes SET job_id = NULL, volume_uuid = @volume_uuid, formatted_at = @formatted_at, capacity_bytes = @capacity_bytes, used_bytes = @used_bytes,
    place = (SELECT slug FROM places WHERE has_drive = 1),
    chain = coalesce(sqlc.narg(chain), (SELECT tapes.id FROM volumes v JOIN collections c ON c.id = v.collection_id WHERE v.id = tapes.volume_id AND c.kind = 'snapshot'))
WHERE tapes.id = @id;

-- A tape on which nothing is yet leaves the chain that it was to go on with, and begins one.
-- name: BeginChain :execrows
UPDATE tapes SET chain = tapes.id WHERE tapes.id = ? AND tapes.chain IS NOT NULL AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.tape_id = tapes.id);

-- name: FreeReservedTapes :exec
DELETE FROM tapes WHERE job_id = ? AND begun_at IS NULL;

-- name: GiveUpBegunTapes :exec
UPDATE tapes SET job_id = NULL, volume_id = NULL, replaces = NULL, moved_by = NULL, first_volume = NULL WHERE job_id = ? AND begun_at IS NOT NULL;

-- From now on the tape counts like any other. in_place_at is NULL after a recovery of the catalog.
-- name: SetTapeInPlace :exec
UPDATE tapes SET moved_by = NULL, in_place_at = ? WHERE id = ?;

-- Everything that can change in a tape once it is formatted.
-- name: SetTape :exec
UPDATE tapes SET copy = ?, replaces = ?, used_bytes = ?, capacity_bytes = ?, written_at = ?, checked_at = ?, suspect_at = ?, full_at = ?,
    condition = ?, replaced_by = ?, part_of = ?, part_at = ?, place = ?, note = ?, version = ?, was_damaged = ?
WHERE id = ?;

-- How much its own description takes on a tape.
-- name: SetTapeOwnBytes :exec
UPDATE tapes SET own_bytes = ? WHERE id = ?;

-- Nothing ever takes it back.
-- name: SetTapeNoEnd :exec
UPDATE tapes SET no_end_at = ? WHERE id = ?;

-- The first answer counts, and nothing ever takes it back.
-- name: SetTapeAddingAgreed :exec
UPDATE tapes SET adding_agreed_at = ? WHERE id = ? AND adding_agreed_at IS NULL;

-- name: ListTapeMarks :many
SELECT * FROM tape_marks;

-- name: SetTapeMark :exec
REPLACE INTO tape_marks (tape_id, state, missing, stay, at) VALUES (?, ?, ?, ?, ?);

-- name: DeleteTapeMark :exec
DELETE FROM tape_marks WHERE tape_id = ?;

-- name: DeletePrintedLabel :exec
DELETE FROM printed_labels WHERE number = ? AND kind = ?;

-- name: ListPrintedLabels :many
SELECT * FROM printed_labels;

-- name: AddPrintedLabel :exec
INSERT INTO printed_labels (number, kind, complete) VALUES (?, ?, ?)
ON CONFLICT (number, kind) DO UPDATE SET complete = max(complete, excluded.complete);

-- name: GetBlankTapes :one
SELECT count FROM blank_tapes;

-- name: SetBlankTapes :exec
INSERT INTO blank_tapes (id, count) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET count = excluded.count;

-- Nothing changes if nobody has counted them, or if there should be none.
-- name: TakeBlankTape :execrows
UPDATE blank_tapes SET count = count - 1 WHERE count > 0;

-- Nobody has counted them any more.
-- name: ForgetBlankTapes :execrows
DELETE FROM blank_tapes;

-- name: SetTapeErased :exec
UPDATE tapes SET erased_at = ? WHERE id = ?;

-- Nothing changes if nobody has counted them.
-- name: ReturnBlankTape :execrows
UPDATE blank_tapes SET count = min(count + 1, CAST(sqlc.arg(most) AS INTEGER));

-- Whether anything was read back on a tape that does not count any more, such as a lost one. Jobs read back in
-- the order of the tape, so the beginning says it. Empty files do not count, as in what is on tape.
-- name: WasReadBackOnGoneTape :one
SELECT EXISTS (SELECT 1 FROM tapes WHERE condition NOT IN ('ok', 'standby') AND EXISTS (
    SELECT 1 FROM (SELECT t.verified_at, t.size FROM tape_files t WHERE t.tape_id = tapes.id ORDER BY t.partition, t.start_block LIMIT 1000) AS first
    WHERE first.verified_at IS NOT NULL AND first.size > 0));

-- name: ListCopyHolds :many
SELECT * FROM copy_holds;

-- name: SetCopyHold :exec
INSERT OR REPLACE INTO copy_holds (volume_id, copy, job, reason) VALUES (?, ?, ?, ?);

-- name: DeleteCopyHold :exec
DELETE FROM copy_holds WHERE volume_id = ? AND copy = ?;

-- name: DeleteFailedCopyHolds :exec
DELETE FROM copy_holds WHERE volume_id = ? AND reason = 'failed';

-- name: SetTapeLeaving :exec
UPDATE tapes SET leaving = ? WHERE id = ?;

-- name: GetGenerationPlan :one
SELECT generation, applied_at FROM generation_plan;

-- name: SetGenerationPlan :exec
INSERT INTO generation_plan (id, generation, applied_at) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET generation = excluded.generation, applied_at = excluded.applied_at;

-- The tapes that wait to take the place of others, also those that a job still writes.
-- name: ListMovedTapes :many
SELECT c.slug, t.prefix, t.number, t.digits FROM tapes t JOIN volumes v ON v.id = t.volume_id JOIN collections c ON c.id = v.collection_id
WHERE t.moved_by IS NOT NULL AND t.condition = 'ok' AND t.volume_uuid IS NOT NULL ORDER BY t.id;
