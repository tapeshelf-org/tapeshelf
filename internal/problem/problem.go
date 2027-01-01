// Package problem keeps what waits for an answer of the user. It owns the table problems.
//
// The list in kinds.go says which kinds there are, what each does to a job, and which answers
// it takes. Whoever opens a problem gives it the facts of its kind, which are JSON in the
// table, and a message.
//
// # The problems of jobs
//
// A job has at most one open problem, and it is open exactly as long as the job waits or
// has stopped because of it: the package job opens it in the transaction in which the job
// begins to wait, and closes it in the one in which the job does anything else, such as go
// on, pause or end. Nothing else may open or close the problem of a job. So an answer
// always finds the job that has asked, or it is refused.
//
// Only a job that tries again by itself keeps its problem while it runs, until it knows
// whether that has helped. Otherwise a share that is gone for a night would be a new problem,
// with a new notification, every quarter of an hour. Nobody can answer it at that moment.
//
// # The others
//
// A problem without a job only reports something. Whoever opens it closes it when it is over:
// package cleaning those about drives. Package checking opens those about tapes, and package
// library closes them, when a check finds nothing wrong or when nobody needs the tape any more.
// Package library also opens, counts and closes those about tapes without an end of data.
package problem

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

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
	// Message says in whole sentences what has happened. It is for scripts and notifications;
	// the pages have their own words. It is "" for an old one.
	Message string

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
	Message     string
	// Facts is what the kind wants to know later. It becomes a JSON object. The user can see
	// it, and it is in the copies of the catalog, so it has no secret.
	Facts any
}

// Open stores a problem and returns its number. job is 0 for one without a job.
func Open(ctx context.Context, q *gen.Queries, job int64, n New, now time.Time) (int64, error) {
	if e := n.Kind.Effect(); e == "" || (e == Reports) != (job == 0) {
		return 0, fmt.Errorf("a problem of the kind %q, which %s, is opened for job %d", n.Kind, e, job)
	}
	facts, err := n.facts()
	if err != nil {
		return 0, err
	}
	params := gen.AddProblemParams{Kind: string(n.Kind), Tape: n.Tape, Drive: n.Drive, Message: n.Message, Facts: facts, OpenedAt: now.Unix()}
	if job != 0 {
		params.Job = &job
	}
	id, err := q.AddProblem(ctx, params)
	if err != nil {
		return 0, fmt.Errorf("store a problem: %w", err)
	}
	return id, nil
}

func (n New) facts() (string, error) {
	facts, err := json.Marshal(n.Facts)
	if err != nil {
		return "", fmt.Errorf("encode the facts of a problem: %w", err)
	}
	return string(facts), nil
}

// Update stores what is known about an open problem now. Its kind and its beginning stay.
func Update(ctx context.Context, q *gen.Queries, id int64, n New) error {
	facts, err := n.facts()
	if err == nil {
		err = q.UpdateProblem(ctx, gen.UpdateProblemParams{Tape: n.Tape, Drive: n.Drive, Message: n.Message, Facts: facts, ID: id})
	}
	if err != nil {
		return fmt.Errorf("update problem %d: %w", id, err)
	}
	return nil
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
	p := fromRow(row)
	return &p, nil
}

func fromRow(row gen.Problem) Problem {
	p := Problem{
		ID: row.ID, Kind: Kind(row.Kind), Tape: row.Tape, Drive: row.Drive, OpenedAt: time.Unix(row.OpenedAt, 0), Action: row.Action,
		Message: row.Message, facts: row.Facts,
	}
	if row.Job != nil {
		p.Job = *row.Job
	}
	if row.ResolvedAt != nil {
		p.ResolvedAt = new(time.Unix(*row.ResolvedAt, 0))
	}
	return p
}

// before is the position in a list.
type before struct{ ID int64 }

// List returns the problems, the newest first, or only those that are open.
func List(ctx context.Context, q *gen.Queries, open bool, page paging.Request) (paging.Page[Problem], error) {
	from := before{math.MaxInt64}
	if err := page.After(&from); err != nil {
		return paging.Page[Problem]{}, err
	}
	limit := int64(page.Limit) + 1
	var rows []gen.Problem
	var err error
	if open {
		rows, err = q.ListOpenProblems(ctx, gen.ListOpenProblemsParams{Before: from.ID, Limit: limit})
	} else {
		rows, err = q.ListProblems(ctx, gen.ListProblemsParams{Before: from.ID, Limit: limit})
	}
	if err != nil {
		return paging.Page[Problem]{}, fmt.Errorf("list the problems: %w", err)
	}
	all := make([]Problem, len(rows))
	for i, row := range rows {
		all[i] = fromRow(row)
	}
	return paging.Cut(all, page.Limit, func(p Problem) any { return before{p.ID} }), nil
}

// OfJobs returns the problems that some jobs had and that are over, by the number of the job. The
// first one comes first.
func OfJobs(ctx context.Context, q *gen.Queries, jobs []int64) (map[int64][]Problem, error) {
	numbers := make([]*int64, len(jobs))
	for i := range jobs {
		numbers[i] = &jobs[i]
	}
	rows, err := q.ListProblemsOfJobs(ctx, numbers)
	if err != nil {
		return nil, fmt.Errorf("list the problems of jobs: %w", err)
	}
	all := map[int64][]Problem{}
	for _, row := range rows {
		p := fromRow(row)
		all[p.Job] = append(all[p.Job], p)
	}
	return all, nil
}

// OfDrive returns the open problem of a kind that has no job and is about a drive, or nil.
func OfDrive(ctx context.Context, q *gen.Queries, kind Kind, drive string) (*Problem, error) {
	row, err := q.GetProblemOfDrive(ctx, gen.GetProblemOfDriveParams{Kind: string(kind), Drive: drive})
	return orNil(row, err, "drive", drive)
}

// OfTape returns the open problem of a kind that has no job and is about a tape, or nil.
func OfTape(ctx context.Context, q *gen.Queries, kind Kind, number string) (*Problem, error) {
	row, err := q.GetProblemOfTape(ctx, gen.GetProblemOfTapeParams{Kind: string(kind), Tape: number})
	return orNil(row, err, "tape", number)
}

func orNil(row gen.Problem, err error, what, which string) (*Problem, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the problem of %s %s: %w", what, which, err)
	}
	p := fromRow(row)
	return &p, nil
}

// WasAnswered says whether the user has ever given an answer to a problem of a kind about a tape.
func WasAnswered(ctx context.Context, q *gen.Queries, kind Kind, number, action string) (bool, error) {
	n, err := q.CountAnswers(ctx, gen.CountAnswersParams{Kind: string(kind), Tape: number, Action: action})
	if err != nil {
		return false, fmt.Errorf("read the answers about the tape %s: %w", number, err)
	}
	return n > 0, nil
}

// Over is the error for an answer that comes too late.
func Over(id int64) error {
	return fault.New(fault.Conflict, "Problem %d is over: it was answered already, or something has changed since.", id)
}

// Resolve stores the answer of the user, or that the problem is over without one if action is
// "". It returns Over if the problem is not open any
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
