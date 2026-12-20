package app

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/copying"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// UseCopies sets the kind of the jobs that copy a tape.
func (a *App) UseCopies(k *copying.Kind) { a.copies = k }

// CopyTape adds a job that copies a tape. Without a number of the copy, it is the first one that
// is missing, or one more than the collection keeps.
func (a *App) CopyTape(ctx context.Context, r copying.Request) (*job.Job, error) {
	if _, err := a.planCopy(ctx, &r); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, r.Spec())
}

// planCopy finds out which copy it is. The job makes this one, whatever happens before it begins.
func (a *App) planCopy(ctx context.Context, r *copying.Request) (*copying.Plan, error) {
	p, err := a.copies.Plan(ctx, *r)
	if err != nil {
		return nil, err
	}
	r.Copy = p.Copy
	return p, p.Refused()
}

// CopyPlan is what CopyTape would do at this moment.
type CopyPlan struct {
	*copying.Plan
	Title string // of the job
	// Files and Bytes are what goes from the one tape to the other.
	Files, Bytes int64
	// Read, Write and Verify are about how long it takes, as fast as the drive was lately, or
	// else at best.
	Read, Write, Verify time.Duration
	// Blank are the blank tapes as somebody has counted them, or nil.
	Blank *int
}

// PlanCopy says what CopyTape would do. It returns the same errors, and changes nothing.
func (a *App) PlanCopy(ctx context.Context, r copying.Request) (*CopyPlan, error) {
	p, err := a.planCopy(ctx, &r)
	if err != nil {
		return nil, err
	}
	d, err := a.jobs.DryRun(ctx, r.Spec())
	if err != nil {
		return nil, err
	}
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return nil, err
	}
	s, err := a.speeds(ctx, a.drives.List())
	if err != nil {
		return nil, err
	}
	_, s.best = p.From.Generation.Native()
	takes := func(step string) time.Duration {
		return atSpeed(d.Total.Bytes, s.of(job.Pass{Kind: copying.Name, Step: step}))
	}
	return &CopyPlan{
		Plan: p, Title: d.Title, Files: d.Total.Files, Bytes: d.Total.Bytes, Blank: blank.Count,
		Read: takes(job.StepRead), Write: takes(job.StepWrite), Verify: takes(job.StepVerify),
	}, nil
}

// CopiesNotQueued returns the copies that are missing and that no job makes, and why.
func (a *App) CopiesNotQueued(ctx context.Context) ([]CopyDue, error) {
	if a.copies == nil { // as in a test
		return nil, nil
	}
	all, err := a.copies.NotQueued(ctx)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	places, err := a.library.Places(ctx)
	if err != nil {
		return nil, err
	}
	due := make([]CopyDue, len(all))
	for i, n := range all {
		due[i] = CopyDue{NotQueued: n}
		for _, p := range places {
			if p.ID == n.Place {
				due[i].At = p.Name
			}
		}
	}
	return due, nil
}

// CopyDue is a copy that no job makes.
type CopyDue struct {
	copying.NotQueued
	// At is the name of the place where it belongs, or "".
	At string
}
