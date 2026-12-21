package app

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// TapeRoom is the room on a tape, and around the job that writes to it now.
type TapeRoom struct {
	// Free is the room now. Known is false if nobody has measured it.
	Free  int64
	Known bool
	// Writing means that a job writes to the tape now. Before is the room that the tape had
	// before that job began to write to it, and After the room that it keeps when the job has
	// written everything.
	Writing       bool
	Before, After int64
}

// TapeRoom says how much room a tape has. writer is the job that writes with the drive in which
// the tape is, or nil.
func (a *App) TapeRoom(ctx context.Context, id string, writer *job.Job) (TapeRoom, error) {
	t, err := a.library.Tape(ctx, id)
	if err != nil {
		return TapeRoom{}, err
	}
	// The library counts the room after each sync of the job, which is nearly all that the job
	// has written.
	return RoomOf(t, writer, true), nil
}

// RoomOf is TapeRoom for a tape that somebody has read. counted says whether the room of the
// tape has what the writer has written so far.
func RoomOf(t library.Tape, writer *job.Job, counted bool) TapeRoom {
	r := TapeRoom{Free: t.Usage.Free, Known: t.Usage.Capacity > 0}
	if !r.Known || writer == nil || !writesTo(*writer, t.ID) {
		return r
	}
	p := writer.Progress
	r.Writing, r.Before = true, r.Free
	if counted {
		r.Before += p.Done.Bytes
	}
	r.After = max(r.Before-p.Total.Bytes, 0)
	return r
}

// writesTo reports whether a job is in its step that writes to a tape, so that its progress is
// what the tape gets.
func writesTo(j job.Job, tape string) bool {
	if j.Progress == nil || j.Progress.Total.Bytes <= 0 || !slices.Contains(j.PresentTapes(), tape) {
		return false
	}
	return slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.State == job.StepRunning && s.Name == job.StepWrite })
}
