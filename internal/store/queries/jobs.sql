-- name: AddJob :one
INSERT INTO jobs (kind, title, collection, tapes, params, added_by, automatic, state, rank, access, only_drive,
    total_bytes, total_files, tape_index, tape_count, created_at, scheduled_at, next_tapes, pair)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetJob :one
SELECT * FROM jobs WHERE id = ?;

-- name: ListUnfinishedJobs :many
SELECT * FROM jobs WHERE finished_at IS NULL ORDER BY rank;

-- name: CountJobsUnderWay :one
SELECT count(*) FROM jobs WHERE started_at IS NOT NULL AND finished_at IS NULL;

-- The newest first, after the job that finished at the given time with the given
-- id. The parameters have no names, because sqlc numbers those, and the numbers
-- after a slice would be wrong.
-- name: ListFinishedJobs :many
SELECT * FROM jobs
WHERE finished_at <= ? AND (finished_at < ? OR id < ?) AND state IN (sqlc.slice(states))
ORDER BY finished_at DESC, id DESC LIMIT ?;

-- name: LastJobOf :one
SELECT * FROM jobs WHERE collection = ? AND kind = ? ORDER BY id DESC LIMIT 1;

-- name: ListJobsToCleanUp :many
SELECT * FROM jobs WHERE cleanup = 1 ORDER BY id;

-- name: UpdateJob :exec
UPDATE jobs SET state = ?, wait = ?, rank = ?, drive = ?, holds_drive = ?, drive_role = ?, interrupted = ?,
    cancelling = ?, cleanup = ?, problem = ?, started_at = ?, finished_at = ?, pair = ?, second_drive = ?, only_drive = ?
WHERE id = ?;

-- name: SetJobTime :exec
UPDATE jobs SET scheduled_at = ? WHERE id = ?;

-- name: SetJobCheckpoint :exec
UPDATE jobs SET checkpoint = ? WHERE id = ?;

-- name: SetJobProgress :exec
UPDATE jobs SET done_bytes = ?, done_files = ?, total_bytes = ?, total_files = ? WHERE id = ?;

-- name: SetJobTitle :exec
UPDATE jobs SET title = ? WHERE id = ?;

-- name: SetJobTapes :exec
UPDATE jobs SET tapes = ? WHERE id = ?;

-- name: SetJobPresentTapes :exec
UPDATE jobs SET present_tapes = ? WHERE id = ?;

-- name: SetJobNext :exec
UPDATE jobs SET access = ?, next_tapes = ? WHERE id = ?;

-- name: SetJobPair :exec
UPDATE jobs SET pair = ? WHERE id = ?;

-- The generation of every tape that was formatted.
-- name: ListTapeGenerations :many
SELECT prefix, number, digits, generation FROM tapes WHERE volume_uuid IS NOT NULL;

-- name: SetJobTapeCount :exec
UPDATE jobs SET tape_index = ?, tape_count = ? WHERE id = ?;

-- name: SetJobCleanedUp :exec
UPDATE jobs SET cleanup = 0 WHERE id = ?;

-- name: DeleteJob :exec
DELETE FROM jobs WHERE id = ?;

-- name: AddJobStep :exec
INSERT INTO job_steps (job, n, name, state) VALUES (?, ?, ?, ?);

-- name: ListJobSteps :many
SELECT * FROM job_steps WHERE job IN (sqlc.slice(jobs)) ORDER BY job, n;

-- name: UpdateJobStep :exec
UPDATE job_steps SET state = ?, detail = ?, warning = ?, started_at = ?, finished_at = ? WHERE job = ? AND n = ?;

-- name: SetJobStepProgress :exec
UPDATE job_steps SET detail = ?, rate = ? WHERE job = ? AND n = ?;

-- name: DeleteJobStepsAfter :exec
DELETE FROM job_steps WHERE job = ? AND n > ?;

-- name: AddJobLogLine :exec
INSERT INTO job_log (job, n, at, text)
VALUES (sqlc.arg(job), (SELECT coalesce(max(l.n), 0) + 1 FROM job_log AS l WHERE l.job = sqlc.arg(job)), sqlc.arg(at), sqlc.arg(text));

-- name: TrimJobLog :exec
DELETE FROM job_log
WHERE job_log.job = sqlc.arg(job)
    AND job_log.n <= (SELECT max(l.n) FROM job_log AS l WHERE l.job = sqlc.arg(job)) - sqlc.arg(keep);

-- name: ListJobLog :many
SELECT at, text FROM job_log WHERE job = ? ORDER BY n;

-- The description of a job that has not begun with its items.
-- name: DescribeJob :exec
UPDATE jobs SET title = ?, total_bytes = ?, total_files = ?, access = ?, only_drive = ?, tape_index = ?, tape_count = ? WHERE id = ?;

-- What a job that writes has to put on its tape, in this order.
-- name: AddJobItem :exec
INSERT INTO job_items (job, n, item) VALUES (?, ?, ?);

-- name: ListJobItems :many
SELECT n, item FROM job_items WHERE job = ? AND n > ? ORDER BY n LIMIT ?;

-- name: DeleteJobItems :exec
DELETE FROM job_items WHERE job = ?;

-- name: SetJobItemsFixed :exec
UPDATE jobs SET items_fixed = ? WHERE id = ?;

-- The unfinished jobs that have some items on their lists.
-- name: ListJobsWithItems :many
SELECT l.item, j.id, j.collection, j.tapes, j.items_fixed FROM job_items l CROSS JOIN jobs j ON j.id = l.job
WHERE l.item IN (sqlc.slice(ids)) AND j.finished_at IS NULL;

-- The items of a collection that wait and that a job has begun to write.
-- name: ListItemsInWriting :many
SELECT i.id, i.dir_id, i.unsaved_bytes FROM jobs j CROSS JOIN job_items l ON l.job = j.id CROSS JOIN items i ON i.id = l.item
WHERE j.finished_at IS NULL AND j.items_fixed = 1 AND i.collection_id = ? AND i.state = 0;

-- How fast a drive was in the steps of its last jobs, the newest job first.
-- name: ListStepRates :many
SELECT j.kind, s.name, s.rate FROM jobs j CROSS JOIN job_steps s ON s.job = j.id
WHERE j.finished_at IS NOT NULL AND j.drive = sqlc.arg(drive) AND s.state = 'done' AND s.rate > 0
    AND s.finished_at - s.started_at >= CAST(sqlc.arg(min_seconds) AS INTEGER)
ORDER BY j.finished_at DESC, j.id DESC, s.n DESC LIMIT sqlc.arg(limit);

-- What a job is going to have on its tape, in the order of the tape.
-- name: AddAnnouncedFiles :one
INSERT INTO announced_files (job, tape, files) VALUES (?, ?, ?) RETURNING id;

-- name: ListAnnouncedFiles :many
SELECT tape, files FROM announced_files WHERE job = ? ORDER BY id;

-- name: DeleteAnnouncedFiles :exec
DELETE FROM announced_files WHERE id = ?;

-- name: DeleteAnnouncedFilesOfJob :exec
DELETE FROM announced_files WHERE job = ?;
