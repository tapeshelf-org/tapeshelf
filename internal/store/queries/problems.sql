-- name: AddProblem :one
INSERT INTO problems (kind, job, tape, drive, message, facts, opened_at) VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetProblem :one
SELECT * FROM problems WHERE id = ?;

-- name: UpdateProblem :exec
UPDATE problems SET tape = ?, drive = ?, message = ?, facts = ? WHERE id = ?;

-- name: ListProblems :many
SELECT * FROM problems WHERE id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(limit);

-- name: ListOpenProblems :many
SELECT * FROM problems WHERE resolved_at IS NULL AND id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(limit);

-- name: GetProblemOfDrive :one
SELECT * FROM problems WHERE resolved_at IS NULL AND job IS NULL AND kind = ? AND drive = ?;

-- name: GetProblemOfTape :one
SELECT * FROM problems WHERE resolved_at IS NULL AND job IS NULL AND kind = ? AND tape = ?;

-- What some jobs had to wait for or stopped because of, and what is over, in its order.
-- name: ListProblemsOfJobs :many
SELECT * FROM problems WHERE job IN (sqlc.slice(jobs)) AND resolved_at IS NOT NULL ORDER BY id;

-- No row changes if it is over already.
-- name: ResolveProblem :execrows
UPDATE problems SET resolved_at = ?, action = ? WHERE id = ? AND resolved_at IS NULL;

-- The problems of a job that are over because it goes on without an answer. keep is the one
-- that stays open, or 0.
-- name: CloseProblemsOfJob :many
UPDATE problems SET resolved_at = sqlc.arg(now)
WHERE job = sqlc.arg(job) AND id <> sqlc.arg(keep) AND resolved_at IS NULL
RETURNING id;

-- name: CountAnswers :one
SELECT COUNT(*) FROM problems WHERE kind = ? AND tape = ? AND action = ?;
