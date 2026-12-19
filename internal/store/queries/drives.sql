-- name: ListDrives :many
SELECT * FROM drives ORDER BY added_at, serial;

-- name: AddDrive :one
INSERT INTO drives (serial, vendor, model, firmware, device, generation, simulated, role, added_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- What the drive itself says. The role and the version belong to the user.
-- name: UpdateDriveFacts :exec
UPDATE drives SET vendor = ?, model = ?, firmware = ?, device = ?, generation = ?,
    power_on_hours = ?, loads = ?, tape_alerts = ?, cleaned_at = ?
WHERE serial = ?;
