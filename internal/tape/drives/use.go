package drives

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// ErrGivenBack means that a tape.Drive from Use was called after Use had
// returned.
var ErrGivenBack = errors.New("the tape drive was given back")

// Use calls f with a drive that nobody else uses until f returns. This is the
// only way to get a drive, so nobody can forget to give one back: it happens
// when f returns, also after a panic, and a volume that is still mounted then is
// unmounted. The tape.Drive does not work any more afterwards.
//
// job is the number of the job that needs the drive. A job that waits for a
// person must return from f and look with Status, because nobody can eject a
// tape during f.
//
// f is not called if the drive cannot be used. The error is a fault.NotFound, a
// fault.DriveBusy while somebody else uses the drive, tape.ErrDriveGone if it is
// not connected, or the error of ctx. Otherwise Use returns the error of f. f
// must expect that the drive disappears: then its methods fail with
// tape.ErrDriveGone, and f returns.
func (r *Registry) Use(ctx context.Context, serial string, job int64, f func(tape.Drive) error) error {
	l, err := r.take(ctx, serial, user{job: job})
	if err != nil {
		return err
	}
	defer l.giveBack()
	return f(l)
}

// UseStay is Use for tapeshelf itself, for something short that is no job. stay is the Loaded.Stay of
// the tape that it is for: with another tape, the error is a fault.Conflict. doing is a sentence for
// everybody who wants the drive meanwhile.
func (r *Registry) UseStay(ctx context.Context, serial, stay, doing string, f func(tape.Drive) error) error {
	l, err := r.take(ctx, serial, user{doing: doing})
	if err != nil {
		return err
	}
	defer l.giveBack()
	if there, err := l.stays(ctx, stay); err != nil {
		return err
	} else if !there {
		return errAnotherTape
	}
	return f(l)
}

// stays asks the drive whether the tape is in it that was there during a stay. The registry looks
// only every few seconds, so it can be behind. It is false without an error if somebody has taken the
// tape out.
func (l *lease) stays(ctx context.Context, stay string) (bool, error) {
	status, err := l.Status(ctx)
	if err != nil {
		return false, err
	}
	l.registry.mu.Lock()
	now := l.drive.loaded
	l.registry.mu.Unlock()
	if now == nil && status.State != tape.StateMoving {
		return false, nil
	}
	if now == nil || now.Stay != stay {
		return false, errAnotherTape
	}
	return true, nil
}

var errAnotherTape = fault.New(fault.Conflict, "That is not the same tape any more, or the drive was away in the meantime. Nothing was done with it. Look at what is in the drive now.")

// ejectLimit is how long Eject waits. A healthy drive needs four minutes at most: up to a
// minute to rewind a tape, and up to 180 seconds to unload it (Quantum LTO-9 HH SAS User's
// Guide, 6-68132-04, table 1). LTO-5 takes two minutes.
const ejectLimit = 6 * time.Minute

// ErrStopping is the error of Eject when the application stops. Nobody knows then whether the
// tape has come out.
var ErrStopping = errors.New("tapeshelf stops while the drive ejects a tape; the drive finishes that by itself")

// Eject ejects the tape for a person. It returns when the tape is out, which can
// take some minutes; it cannot be interrupted. Without a tape it does nothing.
// While a job uses the drive it fails with fault.DriveBusy, and also while the drive
// calibrates a new tape, because that would begin again.
//
// It gives up waiting when the context of Run ends, so that a server can stop, and
// with tape.ErrDriveGone when the drive has not answered within ejectLimit. Nobody
// else gets the drive before it has answered.
func (r *Registry) Eject(ctx context.Context, serial string) error {
	return r.EjectStay(ctx, serial, "")
}

// EjectStay is Eject for somebody who has seen a certain tape: stay is its Loaded.Stay. If
// another tape is in the drive by now, the error is a fault.Conflict, and it stays in. With
// "", it ejects whatever is there.
func (r *Registry) EjectStay(ctx context.Context, serial, stay string) error {
	_, err := r.eject(ctx, nil, serial, stay, nil)
	return err
}

// EjectIf is EjectStay for tapeshelf itself. allow decides for the last time, when nobody else
// can get the drive any more: whoever wants it then waits until the tape is out. ejected is
// false if allow did not want it, or if somebody has taken the tape out before. It returns
// errors like EjectStay, those of allow, and ErrStopping also when ctx ends.
func (r *Registry) EjectIf(ctx context.Context, serial, stay string, allow func(context.Context) (bool, error)) (ejected bool, err error) {
	return r.eject(ctx, ctx.Done(), serial, stay, func() (bool, error) { return allow(ctx) })
}

// eject waits for the tape until stop, which may be nil. allow may be nil too.
func (r *Registry) eject(ctx context.Context, stop <-chan struct{}, serial, stay string, allow func() (bool, error)) (bool, error) {
	if d, err := r.get(serial); err == nil && d.Job == 0 && !d.Calibrating.IsZero() {
		return false, fault.New(fault.DriveBusy, "%s", Calibration(d.Generation))
	}
	l, err := r.take(ctx, serial, user{})
	if err != nil {
		return false, err
	}
	type result struct {
		ejected bool
		err     error
	}
	ended, left := make(chan result), make(chan struct{})
	defer close(left)
	go func() {
		ejected, err := l.ejectAndGiveBack(stay, allow)
		select {
		case ended <- result{ejected, err}:
		case <-left:
			if err != nil {
				r.log.Error("a tape that nobody waited for any more was not ejected", "serial", serial, "err", err)
			}
		}
	}()
	select {
	case r := <-ended:
		return r.ejected, r.err
	case <-r.stopping:
		return false, ErrStopping
	case <-stop:
		return false, ErrStopping
	case <-time.After(ejectLimit):
		return false, fmt.Errorf("the drive did not eject the tape within %v: %w", ejectLimit, tape.ErrDriveGone)
	}
}

// Calibration says what is going on while a drive measures a new tape, for a message.
func Calibration(g tape.Generation) string {
	_, longest := g.Calibration()
	return fmt.Sprintf("The drive is calibrating a new %s tape. That is normal, happens once for each new tape and can take up to %.0f hours. "+
		"Do not take the tape out and do not switch the drive off, or it begins again.", g.Printed(), longest.Hours())
}

// ejectAndGiveBack runs on a goroutine of its own, where a panic would end the
// process and with it the jobs of all other drives.
func (l *lease) ejectAndGiveBack(stay string, allow func() (bool, error)) (ejected bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	defer l.giveBack()
	if stay != "" {
		if there, err := l.stays(context.Background(), stay); !there || err != nil {
			return false, err
		}
	}
	if allow != nil {
		if ok, err := allow(); !ok || err != nil {
			return false, err
		}
	}
	err = l.Eject()
	return err == nil, err
}

// refusal is the error for everybody else who wants the drive.
func (u user) refusal() error {
	if u.doing != "" {
		return fault.New(fault.DriveBusy, "%s", u.doing)
	}
	if u.job == 0 {
		return fault.New(fault.DriveBusy, "The drive is ejecting a tape already.")
	}
	f := fault.New(fault.DriveBusy, "Job %d is using the drive. Wait until it is done, or cancel it.", u.job)
	f.Details = map[string]any{"job": u.job}
	return f
}

// take reserves a drive. The caller must give the lease back.
func (r *Registry) take(ctx context.Context, serial string, u user) (*lease, error) {
	d := r.find(serial)
	if d == nil {
		return nil, unknown(serial)
	}
	l := &lease{registry: r, drive: d, user: u}
	err := r.change(d, func(f *facts) error {
		switch _, exists := f.view(); {
		case !exists:
			return unknown(serial)
		case f.user != nil:
			return f.user.refusal()
		case f.device == nil:
			return tape.ErrDriveGone
		}
		f.user, l.device = &u, f.device
		return nil
	})
	if err != nil {
		return nil, err
	}
	// No poll starts from now on, but one may be running.
	r.mu.Lock()
	p := d.asking
	r.mu.Unlock()
	if p != nil {
		p.cancel()
		select {
		case <-p.done:
		case <-ctx.Done():
			l.giveBack()
			return nil, ctx.Err()
		}
	}
	return l, nil
}

// lease is a drive in the hands of one user. After everything that can change
// what the registry shows, it asks the drive for its state, because nobody else
// may do so.
type lease struct {
	registry *Registry
	drive    *drive
	user     user
	device   tape.Drive
	over     atomic.Bool

	mu     sync.Mutex
	volume tape.Volume // the last one that was mounted, or nil
	// failed is how many files a reader of this lease did not get as they were written.
	failed int64
	// corrected is the number of corrected read errors before the first tape was mounted.
	corrected *int64
}

var _ tape.Drive = (*lease)(nil)

func (l *lease) giveBack() {
	l.mu.Lock()
	volume := l.volume
	l.mu.Unlock()
	if volume != nil {
		// It does nothing if the volume is unmounted already, which is the rule.
		if err := volume.Unmount(); err != nil {
			l.registry.log.Error("a job left its tape mounted, and it cannot be unmounted", "serial", l.drive.serial, "err", err)
		}
		l.noteReads()
	}
	l.tapeInUse(false)
	l.over.Store(true)
	l.registry.change(l.drive, func(f *facts) error {
		f.user = nil
		return nil
	})
	l.drive.poke()
}

// tapeInUse says what Registry.TapesInUse has to know, and returns what it was before.
func (l *lease) tapeInUse(now bool) (before bool) {
	l.registry.mu.Lock()
	defer l.registry.mu.Unlock()
	before, l.drive.tapeInUse = l.drive.tapeInUse, now
	return before
}

// do calls f, which is a method of the drive, and takes over what it changed.
func (l *lease) do(ctx context.Context, f func() error) error {
	if l.over.Load() {
		return ErrGivenBack
	}
	err := f()
	status, statusErr := l.device.Status(ctx)
	l.registry.note(l.drive, l.device, status, statusErr)
	return err
}

func (l *lease) Info() tape.DriveInfo { return l.device.Info() }

func (l *lease) Status(ctx context.Context) (tape.Status, error) {
	if l.over.Load() {
		return tape.Status{}, ErrGivenBack
	}
	status, err := l.device.Status(ctx)
	l.registry.note(l.drive, l.device, status, err)
	return status, err
}

func (l *lease) Load(ctx context.Context) error {
	// It can take hours, see tape.Status.Calibrating, so the registry goes on looking.
	looking, stop := context.WithCancel(ctx)
	var looks sync.WaitGroup
	looks.Go(func() {
		for {
			select {
			case <-looking.Done():
				return
			case <-time.After(pollEvery):
			}
			status, err := l.device.Status(looking)
			l.registry.note(l.drive, l.device, status, err)
		}
	})
	return l.do(ctx, func() error {
		defer looks.Wait()
		defer stop()
		return l.device.Load(ctx)
	})
}

func (l *lease) Eject() error {
	return l.do(context.Background(), l.device.Eject)
}

func (l *lease) Format(ctx context.Context, opts tape.FormatOptions) error {
	return l.do(ctx, func() error { return l.changing(func() error { return l.device.Format(ctx, opts) }) })
}

func (l *lease) Erase(ctx context.Context, cartridge string) error {
	return l.do(ctx, func() error { return l.changing(func() error { return l.device.Erase(ctx, cartridge) }) })
}

// Boot implements tape.Booted, for a drive in another computer.
func (l *lease) Boot() string { return tape.BootOf(l.device, "") }

// WriteChip implements tape.ChipWriter.
func (l *lease) WriteChip(ctx context.Context, cartridge, text string) error {
	return l.do(ctx, func() error { return tape.WriteChip(ctx, l.device, cartridge, text) })
}

// listenEvery is how often the registry asks a drive in use while a volume is mounted. The answer
// brings the temperature and the TapeAlert flags, as far as the backend can read them then without
// disturbing what runs; the rest comes from its memory. A drive gets warmer over many minutes, so
// more often would tell nobody more.
const listenEvery = time.Minute

// listen asks the drive again and again, until the returned function is called. That one returns
// when no question is open any more. An error is left to the job, which uses the drive itself: a
// question that fails here says nothing new about the tape.
func (l *lease) listen() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var listening sync.WaitGroup
	listening.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(listenEvery):
			}
			if status, err := l.device.Status(ctx); err == nil {
				l.registry.note(l.drive, l.device, status, nil)
			}
		}
	})
	return func() { cancel(); listening.Wait() }
}

func (l *lease) Mount(ctx context.Context, mode tape.MountMode) (volume tape.Volume, err error) {
	if mode == tape.ReadWrite {
		l.Uses() // only a job that knows its tape mounts it like that
	}
	err = l.do(ctx, func() error {
		// The last answer is enough: nothing was read since.
		l.registry.mu.Lock()
		corrected := l.drive.status.CorrectedReads
		l.registry.mu.Unlock()
		before := l.tapeInUse(true)
		mounted, err := l.device.Mount(ctx, mode)
		if err != nil {
			l.tapeInUse(before)
			return err
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.volume == nil {
			l.corrected = corrected
		}
		w := &watched{Volume: mounted, lease: l, listening: l.listen()}
		if d, ok := tape.As[tape.Digester](mounted); ok {
			volume = watchedDigester{w, d}
		} else {
			volume = w
		}
		l.volume = volume
		return nil
	})
	return volume, err
}
