// Package problem keeps what waits for an answer of the user. It owns the table problems.
//
// The package knows no kind of problem. Whoever opens one gives it a Kind and facts of its
// own, which are JSON in the table, and knows which answers are possible. So a new kind
// changes nothing here.
//
// # The problems of jobs
//
// A job has at most one open problem, and it is open exactly as long as the job waits or
// has stopped because of it: the package job opens it in the transaction in which the job
// begins to wait, and closes it in the one in which the job does anything else, such as go
// on, pause or end. Nothing else may open or close the problem of a job. So an answer
// always finds the job that has asked, or it is refused.
package problem

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Kind says what has happened, in a word of the API. The constants are where the problems
// are opened.
type Kind string

// Problem is something that the user has to decide, or had to.
type Problem struct {
	ID   int64
	Kind Kind
	Job  int64 // that waits or has stopped because of it, or 0
	// Tape is the number of the tape that it is about, and Drive a serial number. Both can
	// be "".
	Tape, Drive string
	OpenedAt    time.Time
	ResolvedAt  *time.Time // nil while it is open
	// Action is the answer of the user. It is "" if the problem went away without one.
	Action string

	facts string
}

// Facts decodes what the kind has stored into v.
func (p *Problem) Facts(v any) error {
	if err := json.Unmarshal([]byte(p.facts), v); err != nil {
		return fmt.Errorf("decode the facts of problem %d: %w", p.ID, err)
	}
	return nil
}

// New describes a problem that begins.
type New struct {
	Kind        Kind
	Tape, Drive string
	// Facts is what the kind wants to know later. It becomes a JSON object. The user can see
	// it, and it is in the copies of the catalog, so it has no secret.
	Facts any
}

// Open stores a problem and returns its number. job is 0 for one without a job.
func Open(ctx context.Context, q *gen.Queries, job int64, n New, now time.Time) (int64, error) {
	facts, err := json.Marshal(n.Facts)
	if err != nil {
		return 0, fmt.Errorf("encode the facts of a problem: %w", err)
	}
	params := gen.AddProblemParams{Kind: string(n.Kind), Tape: n.Tape, Drive: n.Drive, Facts: string(facts), OpenedAt: now.Unix()}
	if job != 0 {
		params.Job = &job
	}
	id, err := q.AddProblem(ctx, params)
	if err != nil {
		return 0, fmt.Errorf("store a problem: %w", err)
	}
	return id, nil
}

// Get returns a problem, or a fault.NotFound.
func Get(ctx context.Context, q *gen.Queries, id int64) (*Problem, error) {
	row, err := q.GetProblem(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.New(fault.NotFound, "There is no problem %d.", id)
	}
	if err != nil {
		return nil, fmt.Errorf("read problem %d: %w", id, err)
	}
	p := &Problem{
		ID: row.ID, Kind: Kind(row.Kind), Tape: row.Tape, Drive: row.Drive, OpenedAt: time.Unix(row.OpenedAt, 0), Action: row.Action, facts: row.Facts,
	}
	if row.Job != nil {
		p.Job = *row.Job
	}
	if row.ResolvedAt != nil {
		p.ResolvedAt = new(time.Unix(*row.ResolvedAt, 0))
	}
	return p, nil
}

// Over is the error for an answer that comes too late.
func Over(id int64) error {
	return fault.New(fault.Conflict, "Problem %d is over: it was answered already, or something has changed since.", id)
}

// Resolve stores the answer of the user. It returns Over if the problem is not open any
// more, so only one of several answers counts.
func Resolve(ctx context.Context, q *gen.Queries, id int64, action string, now time.Time) error {
	at := now.Unix()
	n, err := q.ResolveProblem(ctx, gen.ResolveProblemParams{ResolvedAt: &at, Action: action, ID: id})
	if err != nil {
		return fmt.Errorf("store the answer to problem %d: %w", id, err)
	}
	if n == 0 {
		return Over(id)
	}
	return nil
}

// CloseOfJob ends the open problems of a job without an answer, except for keep, and
// returns them. Only the package job calls it.
func CloseOfJob(ctx context.Context, q *gen.Queries, job, keep int64, now time.Time) ([]int64, error) {
	at := now.Unix()
	ids, err := q.CloseProblemsOfJob(ctx, gen.CloseProblemsOfJobParams{Now: &at, Job: &job, Keep: keep})
	if err != nil {
		return nil, fmt.Errorf("close the problems of job %d: %w", job, err)
	}
	return ids, nil
}
