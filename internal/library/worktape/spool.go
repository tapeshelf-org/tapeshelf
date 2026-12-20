package worktape

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Spool is the spool of a drive for a job that writes: files wait there for the tape, so a job is far
// ahead of it. What was written is on the tape only when a mark after it is safe. See tape.Spooled,
// and "The write job" in docs/drive-agent.md.
//
// The whole spool can need hours. So the job never waits for it in a way that a pause, a cancel or
// the end of the server cannot interrupt.
type Spool struct {
	tape.Spooled
	run  *job.Run
	left bool
	// handed is how far the job was after each file that the tape has not got, and there is how far
	// the tape is.
	handed []job.Amount
	there  job.Amount
}

// SpoolOptions returns what Job.Fills needs. total is how much the job is going to write in this
// mount, or 0.
func SpoolOptions(s config.WritingSettings, total int64) *tape.SpoolOptions {
	return &tape.SpoolOptions{Total: max(0, total), Everything: s.SpoolStart.Value == config.SpoolComplete}
}

// beginSpool writes what an earlier mount has left to the tape. The error is pipeline.ErrStopped if
// the user wants a pause meanwhile. The spool keeps the rest then.
func (j *Job) beginSpool(ctx context.Context, m *Mounted) error {
	s, ok := tape.As[tape.Spooled](m.Volume)
	if !ok || j.Fills == nil {
		return nil
	}
	m.Spool = &Spool{Spooled: s, run: j.Run}
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- s.Begin(waiting, j.Own.Key, *j.Fills) }()
	tick := time.NewTicker(look)
	defer tick.Stop()
	for paused := false; ; {
		select {
		case err := <-ended:
			if paused && err != nil && ctx.Err() == nil {
				return pipeline.ErrStopped
			}
			if errors.Is(err, tape.ErrMedia) {
				if _, unreadable := m.Volume.List(ctx); unreadable == nil {
					return Refused{err}
				}
			}
			return err
		case <-tick.C:
		}
		if state := s.Spool(); state.Waiting > 0 {
			j.Run.Spool(&state)
			j.Run.Detail("Before anything new comes, " + j.Own.Tape + " gets what still waits for it on the disk of the drive.")
		}
		if !paused && j.Run.PauseRequested() {
			paused = true
			cancel()
		}
	}
}

// Refused means that the tape was opened, and then did not take what an earlier mount had left.
type Refused struct{ error }

func (r Refused) Unwrap() error { return r.error }

const (
	// look is how often a job that waits for the tape looks what the user wants.
	look = time.Second
	// patience is how long a job that is to pause waits until the spool takes more of the file in
	// hand. A spool that is full, or whose disk does one thing at a time, can need an hour for that.
	patience = 30 * time.Second
)

// Options changes the options of a pipeline that fills the spool. The tape does not wait for it, so
// it needs little memory, and no folder that collects the files of slow sources.
func (s *Spool) Options(o pipeline.Options) pipeline.Options {
	o.Buffer, o.StageBelow, o.Staging = min(o.Buffer, 64e6), 0, ""
	return o
}

// From says how far the job is before its first file.
func (s *Spool) From(done job.Amount) { s.handed, s.there = nil, done }

// Handed says how far the job is after a file that went into the spool.
func (s *Spool) Handed(done job.Amount) { s.handed = append(s.handed, done) }

// Gotten tells the user how full the spool is, and returns what the tape has of what is done, and of
// what there is more of the next file. Only what the tape has counts for the user.
func (s *Spool) Gotten(done job.Amount, more int64) (job.Amount, int64) {
	state := s.Spool()
	s.run.Spool(&state)
	return s.gotten(state, done, more)
}

func (s *Spool) gotten(state tape.SpoolState, done job.Amount, more int64) (job.Amount, int64) {
	got, n := done.Bytes-state.Waiting, 0
	for ; n < len(s.handed) && s.handed[n].Bytes <= got; n++ {
		s.there = s.handed[n]
	}
	s.handed = s.handed[n:]
	s.there.Bytes = max(s.there.Bytes, got)
	// A file that is larger than the spool passes through. Of every other one, the tape has nothing
	// before it is complete.
	return s.there, max(0, more-state.Room)
}

// Drain waits until everything is on the tape. Each second, it calls meanwhile. The error is that of
// the context, or pipeline.ErrStopped if the user wants a pause, and then nothing is different from
// before: the rest still waits.
func (s *Spool) Drain(ctx context.Context, meanwhile func() error) error {
	for {
		soon, cancel := context.WithTimeout(ctx, look)
		err := s.Spooled.Drain(soon)
		cancel()
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case !errors.Is(err, context.DeadlineExceeded):
			return err
		case s.run.PauseRequested():
			return pipeline.ErrStopped
		}
		if err := meanwhile(); err != nil {
			return err
		}
	}
}

// Fill calls write, which writes files to the volume until the options of its pipeline say stop. If
// the user wants a pause and the spool takes nothing of the file in hand for a while, the context of
// write ends, and the error is pipeline.ErrStopped. moved has to change with each piece of a file.
func (s *Spool) Fill(ctx context.Context, moved *atomic.Int64, write func(context.Context) error) error {
	writing, cancel := context.WithCancel(ctx)
	defer cancel()
	watching := make(chan struct{})
	gaveUp := false
	go func() {
		defer close(watching)
		tick := time.NewTicker(look)
		defer tick.Stop()
		last, since := moved.Load(), time.Now()
		for {
			select {
			case <-writing.Done():
				return
			case <-tick.C:
			}
			if now := moved.Load(); now != last || !s.run.PauseRequested() {
				last, since = now, time.Now()
			} else if time.Since(since) >= patience {
				gaveUp = true
				cancel()
				return
			}
		}
	}()
	err := write(writing)
	cancel()
	<-watching
	if gaveUp && ctx.Err() == nil && errors.Is(err, context.Canceled) {
		return pipeline.ErrStopped
	}
	return err
}

// Leave ends the writing without waiting for the spool, for a pause, a cancelled job or a server that
// stops. Everything that was written must be known to the next call of the job, because the spool
// keeps it and gives it to the tape then.
//
// When the server stops, the drive goes on alone, and the result is true: the volume is gone, and only
// the next mount can tell what is on the tape. Otherwise Stat finds only what is. That the tape was
// shorter than it had said is no error here, because the next file tells so again.
func (s *Spool) Leave(ctx context.Context) (gone bool, err error) {
	if _, err := s.Mark(); err != nil && !errors.Is(err, tape.ErrNoSpace) {
		return false, err
	}
	if ctx.Err() != nil && !job.EndedByUser(ctx) {
		s.left = true
		return true, s.Spooled.Leave()
	}
	if err := s.Stop(ctx); err != nil && !errors.Is(err, tape.ErrNoSpace) {
		return false, err
	}
	return false, nil
}

// End unmounts a volume that was mounted for writing, and adds what is wrong with that to the error
// of the step. After an error, what waits in the spool stays there.
func (m *Mounted) End(ctx context.Context, err error) error {
	s, spooled := tape.As[tape.Spooled](m.Volume)
	if spooled && (err != nil || ctx.Err() != nil) && (m.Spool == nil || !m.Spool.left) {
		if stopped := s.Stop(ctx); stopped != nil && !errors.Is(err, stopped) {
			err = errors.Join(err, stopped)
		}
	}
	if m.Spool != nil {
		m.Spool.run.Spool(nil)
	}
	return errors.Join(err, m.Volume.Unmount())
}
