-- name: ListPlaces :many
SELECT * FROM places ORDER BY id;

-- name: AddPlace :one
INSERT INTO places (slug, name, distance_km) VALUES (?, ?, ?) RETURNING *;

-- name: SetPlace :exec
UPDATE places SET name = ?, distance_km = ?, has_drive = ?, version = ? WHERE id = ?;

-- name: DeletePlace :exec
DELETE FROM places WHERE id = ?;

-- name: ForgetPlaceOfDestroyedTapes :exec
UPDATE tapes SET place = '' WHERE place = ? AND condition = 'destroyed';

-- name: SetTapePlaced :exec
UPDATE tapes SET placed_at = ? WHERE id = ?;

-- name: ListCopyPlaces :many
SELECT * FROM copy_places ORDER BY collection_id, copy;

-- name: SetCopyPlace :exec
INSERT INTO copy_places (collection_id, copy, place) VALUES (?, ?, ?);

-- name: DeleteCopyPlaces :exec
DELETE FROM copy_places WHERE collection_id = ?;

-- name: ListTrips :many
SELECT * FROM trips ORDER BY id;

-- name: ListTripTapes :many
SELECT * FROM trip_tapes ORDER BY trip_id, tape_id;

-- name: SetTrip :exec
INSERT INTO trips (id, from_place, to_place, day, packed_at, version) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET from_place = excluded.from_place, to_place = excluded.to_place, day = excluded.day,
    packed_at = excluded.packed_at, version = excluded.version;

-- Its tapes go with it.
-- name: DeleteTrip :exec
DELETE FROM trips WHERE id = ?;

-- name: AddTripTape :exec
INSERT INTO trip_tapes (trip_id, tape_id, arrived_at) VALUES (?, ?, ?);

-- name: DeleteTripTapes :exec
DELETE FROM trip_tapes WHERE trip_id = ?;

-- The tapes with something that was not read back. It looks for one entry of each tape, because
-- a tape that is being written can have a million, and Overview asks every second.
-- name: ListUnverifiedTapes :many
SELECT id FROM tapes WHERE EXISTS (SELECT 1 FROM tape_files WHERE tape_id = tapes.id AND verified_at IS NULL);
