// Package switchoff switches off a computer with tape drives that nothing needs any more, after a
// time that the user has set. Without that setting it does nothing. It is only for a computer with a
// drive agent that allows it, never for the one on which tapeshelf runs. Nobody can switch it on
// again from here, so it is careful: a computer that stays on for too long costs a little power, and
// one that is off too early stops a backup until somebody gets up.
//
// # What needs a computer
//
//   - A job that keeps one of its drives, or that one of them may run next. It does not matter
//     whether the job runs, is in the queue, is paused, or waits for a tape or an answer.
//   - A job that begins by itself within Ahead. That is half a day, so a computer that somebody has
//     switched on in the evening is still on for the snapshot of that night.
//   - A scan that runs, because it adds jobs for what it finds, or one that begins by itself within
//     ScanAhead. That is short on purpose: there is a scan every night, and most find nothing for a
//     tape. With half a day, the computer would stay on every evening.
//   - A drive that is busy with something else, such as a tape that somebody ejects.
//
// # When the minutes begin
//
// They count from the last moment at which something needed the computer. For a person who is there,
// these count too: the computer has connected, there is another tape in a drive or none any more,
// somebody has used a drive or opened its page (see Used), or has changed the setting. So does the
// start of tapeshelf, because nobody knows what was before.
//
// # Who decides
//
// Here is only what tapeshelf knows. The agent looks at its drives and its spool, and can refuse; see
// docs/drive-agent.md. Then the minutes begin again. If the computer was asked to switch itself
// off and is still on, something is wrong with it. It is not asked again until something has used it.
//
// Nothing is stored. After a restart, everything counts anew.
package switchoff

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
)

const (
	// Ahead is how long before its time a scheduled job keeps the computer on.
	Ahead = 12 * time.Hour
	// ScanAhead is the same for the nightly scan.
	ScanAhead = time.Hour
	// lookAgain is how long it rests at most while it follows a computer. Every change that matters
	// is an event, except that a time comes closer.
	lookAgain = 10 * time.Minute
	// retryAfter is when it looks again after an error of the database.
	retryAfter = time.Minute
	// idle is how long it rests without a computer or without the setting.
	idle = 24 * time.Hour
)

// Config is what a Switcher needs.
type Config struct {
	Log       *slog.Logger
	Store     *store.Store
	Bus       *events.Bus
	Drives    interface{ List() []drives.Drive }
	Computers Computers
	Settings  func(context.Context) (config.Settings, error)
	// Ready reports whether the setup has ended.
	Ready func(context.Context) (bool, error)
	// Scan says whether a scan runs, and when the next one begins by itself. The time is nil if
	// none does.
	Scan func(context.Context) (runs bool, next *time.Time, err error)
}

// Computers is what it needs from *remote.Hub.
type Computers interface {
	State() remote.HubState
	PowerOff(ctx context.Context, token string) error
}

// Switcher switches computers off. Run does the work.
type Switcher struct {
	Config
	wake chan struct{}
	// These are for Run alone.
	follows map[string]*follow // by the name of the token
	after   time.Duration      // the setting at the last look

	mu    sync.Mutex // never held while waiting
	used  time.Time  // see Used
	shown map[string]Status
}

// follow is a connected computer that allows it.
type follow struct {
	since  time.Time // of its connection
	used   time.Time // the last moment at which something needed it, as far as Run has seen
	begins time.Time // the minutes count from here, or from used if that is later
	tapes  map[string]string
	// failedAt is remote.PowerState.FailedAt of the try that was noticed at gaveUp.
	failedAt, gaveUp time.Time
}

// Status is what will become of a computer. Its zero value means that nothing happens by itself.
type Status struct {
	// At is when it is switched off if nothing needs it until then, or zero.
	At time.Time
	// Job is an unfinished job that needs it, or 0. Scan says that a scan does, and Busy that a drive
	// is busy with something else.
	Job        int64
	Scan, Busy bool
	// Refused is why the computer has stayed on at RefusedAt, although nothing has needed it. It is
	// a sentence, or "".
	Refused   string
	RefusedAt time.Time
}

// New returns a Switcher.
func New(c Config) *Switcher {
	return &Switcher{Config: c, wake: make(chan struct{}, 1), follows: map[string]*follow{}, shown: map[string]Status{}}
}

// Status returns what will become of the computer with a token of this name.
func (s *Switcher) Status(token string) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown[token]
}

// Used says that a person has just used a drive or looked at its page, so the minutes begin again.
func (s *Switcher) Used() {
	s.mu.Lock()
	s.used = time.Now()
	s.mu.Unlock()
	s.Wake()
}

// Wake makes Run look at once.
func (s *Switcher) Wake() {
	select {
	case s.wake <- struct{}{}:
	default: // it will already
	}
}

// Run looks whenever something has changed, and when the time of a computer has come. It returns
// soon after ctx has ended.
func (s *Switcher) Run(ctx context.Context) {
	// Before the first look, so that nothing that happens after it is missed.
	sub := s.Bus.Subscribe()
	listening := make(chan struct{})
	go func() {
		defer close(listening)
		s.listen(ctx, sub)
	}()
	defer func() { <-listening }()
	for ctx.Err() == nil {
		// This clock does not jump when the time of the computer is set.
		timer := time.NewTimer(s.look(ctx))
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (s *Switcher) listen(ctx context.Context, sub *events.Subscription) {
	defer func() { sub.Close() }()
	for {
		select {
		case <-ctx.Done():
			return
		case m, open := <-sub.C:
			if !open { // it was too slow, so it has missed something
				sub = s.Bus.Subscribe()
				s.Wake()
				continue
			}
			switch m.Event.(type) {
			case events.DriveUpdated, events.JobUpdated, events.QueueChanged, events.ScanProgress, events.ScanDone, events.SettingsUpdated, events.SetupUpdated:
				s.Wake()
			}
		}
	}
}

// look looks at all computers, switches off those whose time has come, and returns when to look again.
func (s *Switcher) look(ctx context.Context) time.Duration {
	next, shown := idle, map[string]Status{}
	after, err := s.setting(ctx)
	if err != nil {
		s.failed(ctx, err)
		return retryAfter
	}
	changed := after != s.after
	s.after = after
	follows := map[string]*follow{}
	for _, a := range s.Computers.State().Agents {
		if a.Connecting || a.Computer.Power == nil || a.Computer.Power.Off || after == 0 {
			continue
		}
		f := s.follows[a.Name]
		if f == nil || !f.since.Equal(a.Since) {
			f = &follow{since: a.Since, used: time.Now(), tapes: map[string]string{}}
		}
		if changed {
			f.used = time.Now()
		}
		follows[a.Name] = f
		status, err := s.follow(ctx, a, f, after)
		if err != nil {
			s.failed(ctx, err)
			next = min(next, retryAfter)
			continue
		}
		shown[a.Name] = status
		next = min(next, lookAgain)
		if !status.At.IsZero() {
			next = min(next, time.Until(status.At))
		}
	}
	s.follows = follows
	s.show(shown)
	return max(next, 0)
}

func (s *Switcher) failed(ctx context.Context, err error) {
	if ctx.Err() == nil {
		s.Log.ErrorContext(ctx, "cannot find out whether something still needs a computer with tape drives", "err", err)
	}
}

// setting returns after how long a computer is switched off, or 0 if none is now.
func (s *Switcher) setting(ctx context.Context) (time.Duration, error) {
	if ready, err := s.Ready(ctx); err != nil || !ready {
		return 0, err
	}
	now, err := s.Settings(ctx)
	return now.Drives.PowerOffAfter(), err
}

// show changes the answer of Status, and tells the pages.
func (s *Switcher) show(shown map[string]Status) {
	s.mu.Lock()
	same := len(shown) == len(s.shown)
	for name, status := range shown {
		same = same && s.shown[name] == status
	}
	s.shown = shown
	s.mu.Unlock()
	if !same {
		s.Bus.Publish(events.DriveUpdated{})
	}
}

// follow looks at one computer, and switches it off if its time has come.
func (s *Switcher) follow(ctx context.Context, a remote.AgentState, f *follow, after time.Duration) (Status, error) {
	now := time.Now()
	s.mu.Lock()
	before := s.shown[a.Name]
	if s.used.After(f.used) {
		f.used = s.used
	}
	s.mu.Unlock()
	status := Status{Refused: before.Refused, RefusedAt: before.RefusedAt}

	all := s.Drives.List()
	serials := drivesOf(a, all)
	if f.changed(all, serials) {
		f.used = now
	}
	due := func() time.Time {
		if f.begins.After(f.used) {
			return f.begins.Add(after)
		}
		return f.used.Add(after)
	}
	needs, err := s.needs(ctx, all, serials, due())
	if err != nil {
		return Status{}, err
	}
	if needs != (Status{}) {
		f.used = now
		return needs, nil // what a refusal has said before is over
	}
	if p := a.Computer.Power; p.Failed != "" && !p.FailedAt.Equal(f.failedAt) {
		// The clock of that computer can be wrong, so only this one counts.
		f.failedAt, f.gaveUp = p.FailedAt, now
	}
	if !f.gaveUp.IsZero() && !f.used.After(f.gaveUp) || a.Computer.Power.Broken != "" {
		return status, nil // the page says what is wrong
	}
	if now.Before(due()) {
		status.At = due()
		return status, nil
	}

	err = s.Computers.PowerOff(ctx, a.Name)
	f.begins = time.Now() // whatever comes of it
	switch {
	case err == nil:
		s.Log.InfoContext(ctx, "switched off a computer with tape drives that nothing has needed", "computer", a.Computer.Name, "token", a.Name, "minutes", after.Minutes())
		return Status{}, nil
	case ctx.Err() != nil:
		return Status{}, nil
	case errors.Is(err, tape.ErrBusy):
		s.Log.InfoContext(ctx, "a computer with tape drives stays on, although no job needs it", "computer", a.Computer.Name, "token", a.Name, "reason", err)
		return Status{At: due(), Refused: err.Error(), RefusedAt: f.begins}, nil
	default:
		s.Log.WarnContext(ctx, "cannot switch off a computer with tape drives", "computer", a.Computer.Name, "token", a.Name, "err", err)
		return Status{At: due()}, nil
	}
}

// needs says what needs a computer that would be switched off at due, if anything does.
func (s *Switcher) needs(ctx context.Context, all []drives.Drive, serials []string, due time.Time) (Status, error) {
	if len(serials) > 0 {
		id, err := job.NeedsOne(ctx, s.Store.Read(), all, serials, due.Add(Ahead))
		if err != nil || id != 0 {
			return Status{Job: id}, err
		}
	}
	for _, d := range all {
		if slices.Contains(serials, d.Serial) && (d.State == drives.StateBusy || d.Job != 0) {
			return Status{Busy: true}, nil
		}
	}
	runs, next, err := s.Scan(ctx)
	if err != nil || runs || next != nil && next.Before(due.Add(ScanAhead)) {
		return Status{Scan: err == nil}, err
	}
	return Status{}, nil
}

// drivesOf returns the serial numbers of the drives of a computer, also of one that the registry does
// not have yet.
func drivesOf(a remote.AgentState, all []drives.Drive) (serials []string) {
	for _, o := range a.Drives {
		i := slices.IndexFunc(all, func(d drives.Drive) bool { return d.Serial == o.Info.Serial })
		// Another computer, or this one, can have a drive with the same number, and that one counts.
		if i < 0 || all[i].Computer == o.Info.Computer {
			serials = append(serials, o.Info.Serial)
		}
	}
	return serials
}

// changed notes which tapes are in the drives, and says whether that was different before. The first
// time is no change.
func (f *follow) changed(all []drives.Drive, serials []string) (changed bool) {
	for _, d := range all {
		if !slices.Contains(serials, d.Serial) || d.State == drives.StateGone || d.State == drives.StateBusy {
			continue
		}
		in := "nothing"
		if l := d.Loaded; l != nil {
			in = "tape " + l.Cartridge.Cartridge + " " + l.Cartridge.Volume.UUID
		}
		before, known := f.tapes[d.Serial]
		f.tapes[d.Serial] = in
		changed = changed || known && before != in
	}
	return changed
}
