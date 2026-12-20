package app

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// TapeRequest is what somebody needs who stands next to a drive with a tape in the hand.
// The state and the Wait of Job say whether the job needs a tape now, and which kind.
type TapeRequest struct {
	Job job.Job
	// Drive is the one that waits for the tape, or nil if no drive has the job. A job that waits for
	// tapes in two drives has none, but the user is told which drive each of them is for.
	Drive *drives.Drive
	// Also is the other tape that such a job needs, or nil.
	Also *AlsoWanted
	// SeveralDrives means that the user has to know which one it is.
	SeveralDrives bool
	// Want is the tape that the job needs, with the place where it is. For a blank tape it
	// is the number that the tape gets, with the kind library.CaseReserved. Its Number is
	// "" if the job does not say.
	Want library.Case
	// Blank is how many blank tapes are on the shelf, or nil if nobody has counted them.
	Blank *int
	// Next is the job that comes next in the queue if this one is skipped, or nil.
	Next *job.Job
	// Others are the other jobs that keep a drive and wait for a tape.
	Others []job.Job
	// Before is the last job that this drive has done, or nil.
	Before *job.Job

	// Erase is what the job asks about the tape in the drive: whether it may erase it. It is
	// nil without such a question. The answer goes to ResolveProblem, with the problem in the
	// Wait of the job.
	Erase *blanktape.Question

	// Notified is the last message that the user got about what the job needs now, or nil.
	Notified *Notified
	// Example means that this is a moment later than the rest of the sample data.
	Example bool
}

// AlsoWanted is the tape that a job needs in a second drive.
type AlsoWanted struct {
	job.Wanted
	Want  library.Case
	Drive *drives.Drive // nil if it is not known any more
}

// Notified is a message that was sent.
type Notified = notices.Told

// TapeRequest returns what there is to know about the tape that a job needs. A job that
// needs none now is not an error: somebody may open the page from an old notification.
func (a *App) TapeRequest(ctx context.Context, id int64) (TapeRequest, error) {
	j, err := a.jobs.Get(ctx, id)
	if err != nil {
		return TapeRequest{}, err
	}
	r := TapeRequest{Job: *j}
	if j.State.Finished() {
		return r, nil
	}
	if r.Want, err = a.wantedTape(ctx, *j); err != nil {
		return r, err
	}
	if asksToErase(*j) {
		p, err := a.Problem(ctx, *j.Problem)
		if err != nil {
			return r, err
		}
		r.Erase = p.Erase
	}
	if r.Notified, err = notices.AboutJob(ctx, a.store.Read(), id); err != nil {
		return r, err
	}
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return r, err
	}
	r.Blank = blank.Count
	all := a.drives.List()
	r.SeveralDrives = len(drives.Around(all)) > 1 // the tape must go into the one that gets the jobs
	if j.HoldsDrive {
		r.Drive = driveWith(all, j.Drive)
	}
	if w := j.Wait; w != nil && w.Drive != "" && waitsForTape(*j) {
		r.Drive = driveWith(all, w.Drive)
		if w.Also != nil {
			r.Also = &AlsoWanted{Wanted: *w.Also, Drive: driveWith(all, w.Also.Drive)}
			if w.Also.Tape != "" {
				if r.Also.Want, err = a.library.Case(ctx, w.Also.Tape); err != nil {
					return r, err
				}
			}
		}
	}
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, []job.State{job.Waiting, job.Queued}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return r, err
	}
	for _, other := range page.Items {
		switch {
		case other.ID == id:
		case other.State == job.Queued:
			if r.Next == nil && !other.HoldsDrive && (other.OnlyDrive == "" || other.OnlyDrive == j.Drive) {
				r.Next = &other
			}
		case (other.HoldsDrive || other.Wait != nil && other.Wait.Aside) && (waitsForTape(other) || asksToErase(other)):
			r.Others = append(r.Others, other)
		}
	}
	if r.Drive == nil {
		return r, nil
	}
	last, err := a.jobs.List(ctx, []job.State{job.Done}, paging.Request{Limit: 10})
	if i := slices.IndexFunc(last.Items, func(other job.Job) bool { return other.Drive == j.Drive }); i >= 0 {
		r.Before = &last.Items[i]
	}
	return r, err
}

func driveWith(all []drives.Drive, serial string) *drives.Drive {
	if i := slices.IndexFunc(all, func(d drives.Drive) bool { return d.Serial == serial }); i >= 0 {
		return &all[i]
	}
	return nil
}

// wantedTape returns the tape that a job waits for, or else the one that it works
// with or needs first.
func (a *App) wantedTape(ctx context.Context, j job.Job) (library.Case, error) {
	numbers, blank := j.PresentTapes(), false
	if j.Wait != nil {
		blank = j.Wait.Reason == job.ReasonBlankTape || j.Wait.Otherwise == job.ReasonBlankTape
		if j.Wait.Tape != "" {
			numbers = []string{j.Wait.Tape}
		}
	}
	for _, number := range numbers {
		c, err := a.library.Case(ctx, number)
		if err != nil {
			return library.Case{}, err
		}
		if !blank || c.Kind == library.CaseReserved {
			return c, nil
		}
	}
	return library.Case{}, nil
}

// waitsForTape reports whether a job needs somebody to insert a tape.
func waitsForTape(j job.Job) bool {
	return j.State == job.Waiting && j.Wait != nil && (j.Wait.Reason == job.ReasonTape || j.Wait.Reason == job.ReasonBlankTape)
}

// asksToErase reports whether a job asks about the tape in the drive, and nobody has
// answered yet.
func asksToErase(j job.Job) bool {
	return j.State == job.Waiting && j.Problem != nil && j.Wait != nil && j.Wait.Reason == job.ReasonDecision && j.Wait.Otherwise == job.ReasonBlankTape
}
