package drives

import (
	"context"
	"errors"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file knows whether a job has used the tape that is in a drive. It matters when the next
// job needs another one: somebody who has inserted a wrong tape must hear which one it was, but
// the tape of the job before is in the drive because tapeshelf wanted it there.

// Uses notes that the job works with the tape that is in the drive, because it is the right one. A
// kind of job calls it as soon as it knows that. Formatting, erasing and mounting a tape for
// writing say the same by themselves. d is the drive from Registry.Use; with any other one, nothing
// happens.
func Uses(d tape.Drive) {
	if l, ok := d.(interface{ Uses() }); ok {
		l.Uses()
	}
}

// Used reports whether a job has worked with the tape that is in the drive since it was inserted,
// also one in another process. It is also true if nobody knows that: after a restart, the same tape
// can have been out and in again. So what a user reads because of it has to be right in both cases.
// d is the drive from Registry.Use; with any other one, it is false.
func Used(d tape.Drive) bool {
	l, ok := d.(interface{ Used() bool })
	return ok && l.Used()
}

// seen is what the registry keeps about the tape in a drive, also over a restart.
type seen struct {
	// known is false until the registry has once seen what is in the drive.
	known bool
	// inside means that there was a tape. The rest is about this tape.
	inside            bool
	cartridge, volume string
	// changing means that a job formats or erases it, so the volume can be another one.
	changing bool
	used     bool
}

// see brings what is known up to date with the last answer of the drive.
func (f *facts) see(before *facts) {
	if f.contact != answered || f.unsure {
		return // whatever is in there
	}
	// Whatever happens to a tape that was there all the time, and that no job has, a person does.
	byHand := before.loaded != nil && before.loaded.Stay != "" && before.device == f.device && before.user == nil && f.user == nil
	if f.loaded == nil {
		if f.status.State != tape.StateMoving || byHand {
			f.seen = seen{known: true}
		}
		return
	}
	in := &f.loaded.Cartridge
	now := seen{known: true, inside: true, cartridge: in.Cartridge, volume: in.Volume.UUID}
	was := f.seen
	switch {
	case !was.known:
		now.used = true
	case !was.inside || was.cartridge != now.cartridge || !was.changing && was.volume != now.volume:
	case byHand && !before.same(f): // out and in again between two questions
	default:
		now = was
	}
	f.seen = now
}

// Used implements the function Used.
func (l *lease) Used() bool {
	l.registry.mu.Lock()
	defer l.registry.mu.Unlock()
	return l.drive.loaded != nil && l.drive.seen.used
}

// Uses implements the function Uses. A person who ejects a tape does not use it.
func (l *lease) Uses() {
	l.see(func(s *seen) {
		if s.inside {
			s.used = true
		}
	})
}

// see changes what is known about the tape, and stores it.
func (l *lease) see(f func(*seen)) {
	l.registry.change(l.drive, func(now *facts) error {
		if now.device != l.device || l.user.job == 0 {
			return errNoChange
		}
		was := now.seen
		if f(&now.seen); now.seen == was {
			return errNoChange
		}
		return nil
	})
}

// changing calls f, which makes another volume of what is on the tape. It is stored before that, so
// that the tape is recognised after a crash.
func (l *lease) changing(f func() error) error {
	var before seen
	l.see(func(s *seen) {
		if before = *s; s.inside {
			s.changing, s.used = true, true
		}
	})
	inUse := l.tapeInUse(true)
	err := f()
	l.tapeInUse(inUse)
	if errors.Is(err, tape.ErrNotBlank) || errors.Is(err, tape.ErrWriteProtected) || errors.Is(err, tape.ErrWrongTape) {
		l.see(func(s *seen) { // the drive has refused it, so nothing has changed
			if before.inside {
				*s = before
			}
		})
		return err
	}
	if err != nil {
		return err // the next change or the next tape ends it
	}
	status, statusErr := l.device.Status(context.Background())
	if statusErr != nil || status.Tape == nil {
		return nil
	}
	l.registry.note(l.drive, l.device, status, nil)
	l.see(func(s *seen) {
		if s.inside && s.cartridge == status.Tape.Cartridge {
			s.changing, s.volume = false, status.Tape.Volume.UUID
		}
	})
	return nil
}

func seenOf(row gen.DriveTape) seen {
	s := seen{known: true, used: row.Used != 0}
	if row.Cartridge != nil {
		s.inside, s.cartridge, s.changing = true, *row.Cartridge, row.Volume == nil
	}
	if row.Volume != nil {
		s.volume = *row.Volume
	}
	return s
}

func (r *Registry) saveSeen(serial string, s seen) error {
	if !s.known {
		return nil
	}
	row := gen.SetDriveTapeParams{Drive: serial}
	if s.inside {
		row.Cartridge = &s.cartridge
		if !s.changing {
			row.Volume = &s.volume
		}
	}
	if s.used {
		row.Used = 1
	}
	ctx := context.Background() // like save
	return r.store.WriteTx(ctx, func(q *gen.Queries) error { return q.SetDriveTape(ctx, row) })
}
