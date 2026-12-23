package app

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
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
	// else at best. With two drives, Read is a part of Write and is 0.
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
	result := &CopyPlan{
		Plan: p, Title: d.Title, Files: d.Total.Files, Bytes: d.Total.Bytes, Blank: blank.Count,
		Read: takes(job.StepRead), Write: takes(job.StepWrite), Verify: takes(job.StepVerify),
	}
	if p.Pair != nil {
		result.Read = 0
	}
	return result, nil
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
	var s speeds
	if a.drives != nil { // it is nil in some tests
		if s, err = a.speeds(ctx, a.drives.List()); err != nil {
			return nil, err
		}
	}
	due := make([]CopyDue, len(all))
	for i, n := range all {
		due[i] = CopyDue{NotQueued: n}
		if !n.Plan.NoDrive && s.best > 0 {
			due[i].Takes = s.copying(n.From.Usage.Used())
		}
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
	// Takes is about how long the drive works for it, and 0 if nobody can say.
	Takes time.Duration
}

// copying is how long it takes to copy a tape with some bytes on it.
func (s speeds) copying(bytes int64) (sum time.Duration) {
	for _, step := range []string{job.StepRead, job.StepWrite, job.StepVerify} {
		sum += atSpeed(bytes, s.of(job.Pass{Kind: copying.Name, Step: step}))
	}
	return sum
}

// SecondCopies is what follows if a collection that keeps one copy keeps two.
type SecondCopies struct {
	Full, Open int // volumes: those that are copied at once, and those that are when they are full
	// GoesOn is how many of the full ones go on with a tape that a job has begun, so they need no
	// blank one.
	GoesOn int
	Bytes  int64
	// Takes is about how long the drive works for the full ones, and 0 if nobody can say.
	Takes time.Duration
	// Blank says whether there are enough tapes for these copies and everything else.
	Blank BlankTapes
}

// Tapes returns how many blank tapes the full volumes need.
func (s SecondCopies) Tapes() int { return s.Full - s.GoesOn }

// SecondCopiesOf counts the volumes that would be copied.
func SecondCopiesOf(c collection.Collection) (s SecondCopies) {
	for _, v := range c.Volumes {
		written := tapeWith(v) != ""
		second := v.OlderSets > 0 || slices.ContainsFunc(v.Copies, func(one library.Copy) bool {
			return one.Number > 1 && (one.Complete() || one.Queued() || one.Job != 0)
		})
		switch {
		case !written || second || v.State == library.VolumeReplaced:
		case v.State == library.VolumeOpen:
			s.Open++
		default:
			s.Full++
			if slices.ContainsFunc(v.Unfinished(), func(one library.Copy) bool { return one.Number == 2 }) {
				s.GoesOn++
			}
			s.Bytes += v.Usage.Used()
		}
	}
	return s
}

// SecondCopies says what would follow if a collection kept two copies. It changes nothing.
func (a *App) SecondCopies(ctx context.Context, id string) (SecondCopies, error) {
	all, err := a.collections.List(ctx)
	if err != nil {
		return SecondCopies{}, err
	}
	i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id })
	if i < 0 {
		return SecondCopies{}, fault.New(fault.NotFound, "There is no collection %s.", id)
	}
	s := SecondCopiesOf(all[i])
	chains, err := a.ChainsNotQueued(ctx)
	if err != nil {
		return s, err
	}
	if s.Blank, err = a.blankTapes(ctx, len(missingCopies(all))+len(newChains(chains, all))+s.Tapes()); err != nil {
		return s, err
	}
	speed, err := a.speeds(ctx, a.drives.List())
	if speed.best > 0 {
		s.Takes = speed.copying(s.Bytes)
	}
	return s, err
}
