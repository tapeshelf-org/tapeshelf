-- name: AddJobFlow :exec
INSERT INTO job_flows (job, source, at, generation, capacity, disk, bytes, staged, refused, obstacle, largest, took,
    stops, idle, refills, cramped, filling, read, read_time, spooled, spool_time)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (job, source) DO UPDATE SET
    at = excluded.at, generation = excluded.generation, capacity = excluded.capacity, disk = excluded.disk,
    bytes = bytes + excluded.bytes, staged = staged + excluded.staged, refused = refused + excluded.refused,
    obstacle = iif(excluded.obstacle = '', obstacle, excluded.obstacle), largest = max(largest, excluded.largest),
    took = took + excluded.took, stops = stops + excluded.stops, idle = idle + excluded.idle,
    refills = refills + excluded.refills, cramped = cramped + excluded.cramped, filling = filling + excluded.filling,
    read = read + excluded.read, read_time = read_time + excluded.read_time,
    spooled = spooled + excluded.spooled, spool_time = spool_time + excluded.spool_time;

-- name: ListJobFlows :many
SELECT * FROM job_flows WHERE job = ? ORDER BY source;

-- The newest first.
-- name: ListJobFlowsSince :many
SELECT * FROM job_flows WHERE at >= ? ORDER BY at DESC, job DESC;

-- name: ListBufferAnswers :many
SELECT * FROM buffer_answers;

-- name: SetBufferAnswer :exec
INSERT INTO buffer_answers (source, answer, at) VALUES (?, ?, ?)
ON CONFLICT (source) DO UPDATE SET answer = excluded.answer, at = excluded.at;

-- name: DeleteBufferAnswer :exec
DELETE FROM buffer_answers WHERE source = ?;
