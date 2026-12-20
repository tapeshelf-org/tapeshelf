-- name: ListDrives :many
SELECT * FROM drives ORDER BY added_at, serial;

-- name: AddDrive :one
INSERT INTO drives (serial, vendor, model, firmware, device, generation, simulated, role, added_at, tape_alerts)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'null')
RETURNING *;

-- What the drive itself says. The role and the version belong to the user.
-- name: UpdateDriveFacts :exec
UPDATE drives SET vendor = ?, model = ?, firmware = ?, device = ?, generation = ?,
    power_on_hours = ?, loads = ?, tape_alerts = ?, cleaned_at = ?
WHERE serial = ?;

-- name: SetDriveRole :exec
UPDATE drives SET role = ?, version = version + 1 WHERE serial = ?;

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

-- name: CountTapesWritten :one
SELECT count(*) FROM drive_writes JOIN tapes ON tapes.volume_uuid = drive_writes.volume_uuid WHERE drive = ?;
