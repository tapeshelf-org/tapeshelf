package job

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Use says which unfinished job needs a tape. The zero value means that none does.
type Use struct {
	Job int64
	// Rests means that no job works with the tape now or is about to: each one that needs it
	// waits for somebody, is paused or has stopped. So the tape can be given up. The Look of the
	// kind notices that, and its Step goes on without the tape.
	Rests bool
	// Works means that a job runs now that writes to its tapes. If it has several, it is the
	// tape that is not finished.
	Works bool
}

// TapesInUse returns which unfinished job needs each tape, by the number of the tape.
// Of several jobs it is the first one in the queue. A job that is only scheduled for
// later does not count, because its tape can travel until then.
func TapesInUse(ctx context.Context, q *gen.Queries) (map[string]Use, error) {
	jobs, err := unfinishedJobs(ctx, q)
	if err != nil {
		return nil, err
	}
	needed := map[string]Use{}
	for _, j := range jobs {
		state := State(j.State)
		if state == Scheduled {
			continue
		}
		rests := state == Waiting || state == Paused || state == Stopped
		works := (state == Running || state == Pausing) && writesLater(j)
		for _, t := range tapesOf(j) {
			use, again := needed[t]
			if !again {
				use = Use{Job: j.ID, Rests: true}
			}
			use.Rests = use.Rests && rests
			use.Works = use.Works || works
			needed[t] = use
		}
	}
	return needed, nil
}

// NeedsTape returns the first unfinished job that can still use the tape in a drive, or 0: one
// that keeps the drive, waits for its turn there, names the tape, or takes a blank one. Of the
// jobs that are scheduled for later, only those that begin before a time count. In the
// transaction of the caller, no job can be added before the caller has stored what it decides.
// all are the drives, d among them.
func NeedsTape(ctx context.Context, q *gen.Queries, all []drives.Drive, d drives.Drive, before time.Time) (int64, error) {
	return needsTape(ctx, q, all, d, before, false)
}

// NeedsDrive is NeedsTape for somebody who wants the drive with its tape for some minutes. A job that
// is scheduled to begin before the time and that the drive may run needs it too, also if it names
// another tape: it would have to wait for the drive.
func NeedsDrive(ctx context.Context, q *gen.Queries, all []drives.Drive, d drives.Drive, before time.Time) (int64, error) {
	return needsTape(ctx, q, all, d, before, true)
}

func needsTape(ctx context.Context, q *gen.Queries, all []drives.Drive, d drives.Drive, before time.Time, drive bool) (int64, error) {
	if d.Loaded == nil {
		return 0, nil
	}
	jobs, err := unfinishedJobs(ctx, q)
	if err != nil {
		return 0, err
	}
	f, err := fleetOf(ctx, q, all)
	if err != nil {
		return 0, err
	}
	if id := f.needs(jobs, d.Serial, d.Loaded.Tape, d.Loaded.Blank, before); id != 0 || !drive {
		return id, nil
	}
	return f.soon(jobs, d.Serial, before), nil
}

// presentTapes is Job.PresentTapes. A job that only reads takes its tapes in the order that
// suits the user, so it counts them, but each one that it names is one that it still needs.
func presentTapes(j *gen.Job) []string {
	tapes := tapesOf(j)
	if j.TapeIndex > 0 && len(tapes) > 0 && Access(j.Access) != ReadTape {
		return tapes[len(tapes)-1:]
	}
	return tapes
}

// writesLater reports whether a job writes to a tape now or later. One that has said what it goes
// on with can be reading for that.
func writesLater(j *gen.Job) bool { return Access(j.Access) != ReadTape || j.NextTapes != nil }

// nextTapes returns the tapes that the job can go on with, see Run.SetNext.
func nextTapes(j *gen.Job) (tapes []string) {
	if j.NextTapes == nil {
		return presentTapes(j)
	}
	mustDecode(*j.NextTapes, &tapes)
	return tapes
}

func tapesOf(j *gen.Job) (tapes []string) {
	mustDecode(j.Tapes, &tapes)
	return tapes
}
