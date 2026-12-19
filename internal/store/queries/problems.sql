-- name: AddProblem :one
INSERT INTO problems (kind, job, tape, drive, facts, opened_at) VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetProblem :one
SELECT * FROM problems WHERE id = ?;

-- No row changes if it is over already.
-- name: ResolveProblem :execrows
UPDATE problems SET resolved_at = ?, action = ? WHERE id = ? AND resolved_at IS NULL;

-- The problems of a job that are over because it goes on without an answer. keep is the one
-- that stays open, or 0.
-- name: CloseProblemsOfJob :many
UPDATE problems SET resolved_at = sqlc.arg(now)
WHERE job = sqlc.arg(job) AND id <> sqlc.arg(keep) AND resolved_at IS NULL
RETURNING id;
