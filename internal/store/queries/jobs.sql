-- name: AddJob :one
INSERT INTO jobs (kind, title, collection, tapes, params, added_by, automatic, state, rank, access, only_drive,
    total_bytes, total_files, created_at, scheduled_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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

-- name: ListJobsToCleanUp :many
SELECT * FROM jobs WHERE cleanup = 1 ORDER BY id;

-- name: UpdateJob :exec
UPDATE jobs SET state = ?, wait = ?, rank = ?, drive = ?, holds_drive = ?, interrupted = ?,
    cancelling = ?, cleanup = ?, problem = ?, started_at = ?, finished_at = ?
WHERE id = ?;

-- name: SetJobCheckpoint :exec
UPDATE jobs SET checkpoint = ? WHERE id = ?;

-- name: SetJobProgress :exec
UPDATE jobs SET done_bytes = ?, done_files = ?, total_bytes = ?, total_files = ? WHERE id = ?;

-- name: SetJobTapes :exec
UPDATE jobs SET tapes = ? WHERE id = ?;

-- name: SetJobCleanedUp :exec
UPDATE jobs SET cleanup = 0 WHERE id = ?;

-- name: DeleteJob :exec
DELETE FROM jobs WHERE id = ?;

-- name: AddJobStep :exec
INSERT INTO job_steps (job, n, name, state) VALUES (?, ?, ?, ?);

-- name: ListJobSteps :many
SELECT * FROM job_steps WHERE job IN (sqlc.slice(jobs)) ORDER BY job, n;

-- name: UpdateJobStep :exec
UPDATE job_steps SET state = ?, detail = ?, started_at = ?, finished_at = ? WHERE job = ? AND n = ?;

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
