-- name: ListDrives :many
SELECT * FROM drives ORDER BY added_at, serial;

-- name: AddDrive :one
INSERT INTO drives (serial, vendor, model, firmware, device, computer, generation, simulated, role, added_at, tape_alerts)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'null')
RETURNING *;

-- What the drive itself says. The role and the version belong to the user.
-- name: UpdateDriveFacts :exec
UPDATE drives SET vendor = ?, model = ?, firmware = ?, device = ?, computer = ?, generation = ?,
    power_on_hours = ?, loads = ?, tape_alerts = ?, cleaned_at = ?
WHERE serial = ?;

-- Who gets the jobs again was not dismissed.
-- name: SetDriveRole :exec
UPDATE drives SET role = ?, dismissed = 0, version = version + 1 WHERE serial = ?;

-- name: DismissDrive :exec
UPDATE drives SET dismissed = 1 WHERE serial = ?;

-- name: AddDriveReads :exec
INSERT INTO drive_reads (drive, job, at, corrected, failed) VALUES (?, ?, ?, ?, ?);

-- name: AddDriveWrite :exec
INSERT INTO drive_writes (drive, volume_uuid) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- since is 0 if nothing was ever counted. counted is how many of the rows have a number
-- of corrected errors.
-- name: GetDriveReads :one
SELECT
    CAST(coalesce((SELECT min(at) FROM drive_reads AS every WHERE every.drive = sqlc.arg(serial)), 0) AS INTEGER) AS since,
    count(*) AS uses, count(corrected) AS counted,
    CAST(coalesce(sum(corrected), 0) AS INTEGER) AS corrected, CAST(coalesce(sum(failed), 0) AS INTEGER) AS failed
FROM drive_reads WHERE drive_reads.drive = sqlc.arg(serial) AND drive_reads.at >= sqlc.arg(after);

-- What the drives had to say about each check of one tape, the newest first, and when the drive was
-- cleaned last. tape is its number in quotes, as in the list jobs.tapes. A check has no other tape.
-- name: ListReadsOfChecks :many
SELECT r.drive, r.at, r.failed, d.cleaned_at
FROM drive_reads r JOIN jobs j ON j.id = r.job JOIN drives d ON d.serial = r.drive
WHERE j.kind = 'check' AND j.tapes = '[' || CAST(@tape AS TEXT) || ']'
ORDER BY r.at DESC, r.id DESC LIMIT 20;

-- Whether a job has ended without any file that the drive could not read since then, with other
-- tapes than this one.
-- name: HasReadOthersWell :one
SELECT CAST(EXISTS (SELECT 1 FROM drive_reads r JOIN jobs j ON j.id = r.job
    WHERE r.drive = @drive AND r.at > @after AND r.failed = 0 AND j.state = 'done' AND j.tapes <> '[]' AND instr(j.tapes, @tape) = 0) AS INTEGER);

-- name: CountTapesWritten :one
SELECT count(*) FROM drive_writes JOIN tapes ON tapes.volume_uuid = drive_writes.volume_uuid WHERE drive = ?;

-- name: SetDriveCheck :exec
INSERT INTO drive_checks (drive, volume_uuid, checked_at, files, unreadable, readable) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (drive, volume_uuid) DO UPDATE SET checked_at = excluded.checked_at, files = excluded.files, unreadable = excluded.unreadable, readable = excluded.readable;

-- name: ListDriveChecks :many
SELECT * FROM drive_checks WHERE drive = ? ORDER BY checked_at, volume_uuid;

-- name: ListDriveWrites :many
SELECT volume_uuid FROM drive_writes WHERE drive = ?;

-- name: ListDriveTapes :many
SELECT * FROM drive_tapes;

-- name: SetDriveTape :exec
REPLACE INTO drive_tapes (drive, cartridge, volume, used) VALUES (?, ?, ?, ?);

-- name: DeleteDriveTapes :exec
DELETE FROM drive_tapes;
