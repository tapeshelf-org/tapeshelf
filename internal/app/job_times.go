package app

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// JobTime is about how long a job still needs its drive, without the time in which somebody
// has to change a tape. Each part is 0 if the job does not have it, or has done it.
type JobTime struct {
	Read   time.Duration // of what is on a tape already
	Write  time.Duration
	Verify time.Duration // reading back what it has written
}

// Sum is everything together. It is 0 if nobody can say how long the job takes.
func (t JobTime) Sum() time.Duration { return t.Read + t.Write + t.Verify }

// JobTimes returns about how long some jobs that have not ended still take, by their numbers.
// Those about which nothing can be said are missing: there is more than one drive, or the
// job does not say how much it has to do.
func (a *App) JobTimes(ctx context.Context, jobs []job.Job) (map[int64]JobTime, error) {
	times := map[int64]JobTime{}
	if len(jobs) == 0 {
		return times, nil
	}
	s, err := a.speeds(ctx, a.drives.List())
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if t := s.left(j); t.Sum() > 0 {
			times[j.ID] = t
		}
	}
	return times, nil
}

// speeds says how fast the drive is, in bytes per second.
type speeds struct {
	best     int64 // what its generation can do, or 0
	measured map[job.Pass]int64
}

// speeds returns those of the only drive that gets jobs. With several, nobody knows which one
// takes a job, so they are all 0.
func (a *App) speeds(ctx context.Context, all []drives.Drive) (s speeds, err error) {
	chosen := drives.ChosenOf(all)
	if len(chosen) != 1 {
		return s, nil
	}
	_, s.best = collection.TapesFor(all).New.Native()
	s.measured, err = a.jobs.Rates(ctx, chosen[0].Serial)
	return s, err
}

// of returns what was measured if there is anything, and otherwise the best that is possible.
// A drive reads every tape at about the same speed, whatever for.
func (s speeds) of(p job.Pass) int64 {
	if rate := s.measured[p]; rate > 0 {
		return rate
	}
	if p.Step != job.StepWrite {
		if rate := s.measured[job.Pass{Kind: collection.WriteJob, Step: job.StepVerify}]; rate > 0 {
			return rate
		}
	}
	return s.best
}

// passes are the steps of a job that move the data of a tape, as far as they are not done. Only
// what a job has written is read back from the tape: after a restore, a step with the same name
// looks at the NAS.
func passes(j job.Job) (left []string) {
	all := []string{job.StepRead, job.StepWrite, job.StepVerify}
	if len(j.Steps) == 0 {
		if (j.Kind == copying.Name || j.Kind == collection.MoveJob) && j.Pair == nil { // with two drives, reading is a part of writing
			return all
		}
		return all[1:]
	}
	writes := slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepWrite })
	for _, step := range all {
		if !slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == step && s.State != job.StepDone }) {
			continue
		}
		if left = append(left, step); !writes {
			break
		}
	}
	return left
}

// WithBuffer adds what a buffer changes about the time that a job still writes: the tape starts later, and
// it cannot end before everything has arrived.
func WithBuffer(j job.Job, takes time.Duration) time.Duration {
	if in, ok := j.Buffer.StartsIn(); ok {
		takes += in
	}
	if in, ok := j.Buffer.ArrivedIn(j.Progress.Total.Bytes); ok {
		takes = max(takes, in)
	}
	return takes
}

// left is how long a job still takes, or only with the tape that it is at if it writes several.
// It is zero if nobody can say.
func (s speeds) left(j job.Job) (t JobTime) {
	if j.Progress == nil {
		return t
	}
	for _, step := range passes(j) {
		total, speed := j.Progress.Total.Bytes, s.of(job.Pass{Kind: j.Kind, Step: step})
		takes := atSpeed(total, speed)
		if slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == step && s.State == job.StepRunning }) {
			if takes = j.Progress.Remaining; takes == 0 || step == job.StepWrite && j.Buffer != nil && !j.Buffer.Runs {
				takes = atSpeed(total-j.Progress.Done.Bytes, speed) // the tape stands still, so its rate says nothing
			}
			if step == job.StepWrite && takes > 0 {
				takes = WithBuffer(j, takes)
			}
		}
		switch step {
		case job.StepRead:
			t.Read = takes
		case job.StepWrite:
			t.Write = takes
		case job.StepVerify:
			t.Verify = takes
		}
	}
	return t
}
