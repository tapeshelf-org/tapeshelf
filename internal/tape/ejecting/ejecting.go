// Package ejecting ejects a tape that no job needs any more, after a time that the user has
// set. Without that setting it does nothing, and a tape stays in the drive until somebody
// ejects it.
//
// # When a tape comes out
//
// Only a tape in a drive that gets jobs comes out, and only after the setup. The time begins
// when the tape is inserted, when the last job that needs it lets it go, when somebody changes
// the setting, and when tapeshelf starts, because nobody knows then how long the tape has been
// there. job.NeedsTape decides who needs it. A job that begins by itself within Ahead needs it
// too, so a snapshot of the next night finds its tape.
//
// # Who comes first
//
// The drive is reserved first, then everything is looked at once more, then the tape is
// ejected. Looking and storing is one transaction. So a job that was added before keeps its
// tape, and one that is added after that waits until the drive is empty and asks for its tape
// like any other job.
//
// # What is stored
//
// That somebody wants to keep a tape, and what has become of the last one. It is stored that a
// tape is about to leave before the drive gets the command, so the user is told about it also if
// tapeshelf stops meanwhile. A tape that the drive does not give out is told about once, and
// not tried again before another tape was in the drive.
package ejecting

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

const (
	// Ahead is how long before its time a scheduled job keeps its tape in the drive. With a
	// day, whoever leaves the tape in during the day has the snapshot of the next night.
	Ahead = 24 * time.Hour
	// retryAfter is when it looks again after an error of the database.
	retryAfter = time.Minute
	// idle is how long it rests if nothing happens. Every change that matters is an event.
	idle = 24 * time.Hour
)

// The states of a row in the table ejections.
const (
	kept    = "kept"
	leaving = "leaving"
	out     = "out"
	stuck   = "stuck"
)

// Config is what an Ejector needs.
type Config struct {
	Log      *slog.Logger
	Store    *store.Store
	Bus      *events.Bus
	Drives   Drives
	Settings func(context.Context) (config.Settings, error)
	// Ready reports whether the setup has ended. The first tape is in the drive before.
	Ready func(context.Context) (bool, error)
}

// Drives is what it needs from *drives.Registry.
type Drives interface {
	List() []drives.Drive
	Get(serial string) (drives.Drive, error)
	EjectIf(ctx context.Context, serial, stay string, allow func(context.Context) (bool, error)) (ejected bool, err error)
}

// Ejector ejects tapes. Run does the work.
type Ejector struct {
	Config
	wake chan struct{}
	// waits is for Run alone. It has the drives with a tape that nobody needs.
	waits map[string]wait

	mu    sync.Mutex // never held while waiting
	shown map[string]announced
}

// wait is how long a tape has not been needed.
type wait struct {
	stay  string
	after time.Duration // the setting
	since time.Time
}

// announced is what everybody sees about one stay of a tape.
type announced struct {
	stay string
	drives.Leaving
}

// New returns an ejector. Give its Leaving to drives.Registry.AnnounceEjects.
func New(c Config) *Ejector {
	return &Ejector{Config: c, wake: make(chan struct{}, 1), waits: map[string]wait{}, shown: map[string]announced{}}
}

// Leaving says what becomes of the tape in a drive.
func (e *Ejector) Leaving(serial, stay string) drives.Leaving {
	e.mu.Lock()
	defer e.mu.Unlock()
	if a := e.shown[serial]; stay != "" && a.stay == stay {
		return a.Leaving
	}
	return drives.Leaving{}
}

// show changes the answer of Leaving.
func (e *Ejector) show(serial string, a announced) {
	e.mu.Lock()
	before := e.shown[serial]
	e.shown[serial] = a
	e.mu.Unlock()
	// A new stay needs an event too: pages that were shown before this call have nothing about it.
	if before != a && (before.Leaving != drives.Leaving{} || a.Leaving != drives.Leaving{}) {
		e.Bus.Publish(events.DriveUpdated{Drive: serial})
	}
}

// Wake makes Run look at once. Call it when the settings have changed, because no event says so.
func (e *Ejector) Wake() {
	select {
	case e.wake <- struct{}{}:
	default: // it will already
	}
}

// Run looks whenever something has changed, and when a tape is due. It returns soon after ctx
// has ended.
func (e *Ejector) Run(ctx context.Context) {
	// Before the first look, so that nothing that happens after it is missed.
	sub := e.Bus.Subscribe()
	listening := make(chan struct{})
	go func() {
		defer close(listening)
		e.listen(ctx, sub)
	}()
	defer func() { <-listening }()
	for ctx.Err() == nil {
		// This clock does not jump when the time of the computer is set.
		timer := time.NewTimer(e.look(ctx))
		select {
		case <-ctx.Done():
		case <-e.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (e *Ejector) listen(ctx context.Context, sub *events.Subscription) {
	defer func() { sub.Close() }()
	for {
		select {
		case <-ctx.Done():
			return
		case m, open := <-sub.C:
			if !open { // it was too slow, so it has missed something
				sub = e.Bus.Subscribe()
				e.Wake()
				continue
			}
			switch m.Event.(type) {
			case events.DriveUpdated, events.JobUpdated, events.QueueChanged, events.SetupUpdated:
				e.Wake()
			}
		}
	}
}

// after returns the setting, or 0 if nothing is ejected now.
func (e *Ejector) after(ctx context.Context) (time.Duration, error) {
	if ready, err := e.Ready(ctx); err != nil || !ready {
		return 0, err
	}
	s, err := e.Settings(ctx)
	return s.Drives.EjectAfter(), err
}

// look looks at all drives, ejects what is due, and returns when to look again.
func (e *Ejector) look(ctx context.Context) time.Duration {
	next := idle
	after, err := e.after(ctx)
	if err == nil {
		for _, d := range e.Drives.List() {
			pause, failed := e.follow(ctx, d, after)
			next, err = min(next, pause), errors.Join(err, failed)
		}
	}
	if err != nil && ctx.Err() == nil {
		e.Log.ErrorContext(ctx, "cannot find out whether a job still needs the tape in a drive", "err", err)
		next = min(next, retryAfter)
	}
	return next
}

// follow looks at one drive.
func (e *Ejector) follow(ctx context.Context, d drives.Drive, after time.Duration) (time.Duration, error) {
	// Nothing is known about a drive that is busy or gone, and one without jobs is left alone.
	settled := d.State == drives.StateIdle || d.State == drives.StateNeedsCleaning
	if l := d.Loaded; l != nil && l.Stay == "" {
		settled = false
	}
	row, err := get(ctx, e.Store.Read(), d.Serial)
	if err != nil {
		return idle, err
	}
	if row != nil && settled {
		if row, err = e.update(ctx, d, row, after); err != nil {
			return idle, err
		}
	}
	nothing := func() (time.Duration, error) {
		delete(e.waits, d.Serial)
		e.show(d.Serial, announced{})
		return idle, nil
	}
	if after == 0 || !settled || d.Loaded == nil {
		return nothing()
	}
	stay := d.Loaded.Stay
	if row != nil { // it is kept or stuck
		delete(e.waits, d.Serial)
		e.show(d.Serial, announced{stay, drives.Leaving{Kept: row.State == kept, Stuck: row.State == stuck}})
		return idle, nil
	}
	w, waits := e.waits[d.Serial]
	now := time.Now()
	if !waits || w.stay != stay || w.after != after {
		w = wait{stay, after, now}
	}
	due := w.since.Add(after)
	needed, err := job.NeedsTape(ctx, e.Store.Read(), e.Drives.List(), d, due.Add(Ahead))
	if err != nil {
		return idle, err
	}
	if needed != 0 {
		return nothing()
	}
	if now.Before(due) {
		e.waits[d.Serial] = w
		e.show(d.Serial, announced{stay, drives.Leaving{At: due}})
		return due.Sub(now), nil
	}
	// Whatever comes of it, the time begins again.
	delete(e.waits, d.Serial)
	return 0, e.eject(ctx, d, after)
}

// update brings a row up to date with the drive, and returns it if it is about the tape that is
// in there now.
func (e *Ejector) update(ctx context.Context, d drives.Drive, row *gen.Ejection, after time.Duration) (*gen.Ejection, error) {
	in := d.Loaded
	same := in != nil && (row.Stay == in.Stay || row.Cartridge != "" && row.Cartridge == in.Cartridge.Cartridge)
	switch {
	case in == nil && row.State == leaving:
		// Nobody has waited for the drive, because tapeshelf was stopped.
		return nil, e.setOut(ctx, *row)
	case in == nil && row.State == out, same && after > 0 && (row.State == kept || row.State == stuck):
		return row, nil
	}
	// A tape that was about to leave and is still there begins anew.
	return nil, e.Store.WriteTx(ctx, func(q *gen.Queries) error { return q.DeleteEjection(ctx, d.Serial) })
}

// eject ejects a tape whose time has come, if nothing has changed until then.
func (e *Ejector) eject(ctx context.Context, d drives.Drive, after time.Duration) error {
	row := rowOf(d, leaving)
	begun := false
	ejected, err := e.Drives.EjectIf(ctx, d.Serial, d.Loaded.Stay, func(ctx context.Context) (bool, error) {
		if now, err := e.after(ctx); err != nil || now != after {
			return false, err
		}
		allowed := false
		err := e.Store.WriteTx(ctx, func(q *gen.Queries) error {
			allowed = false
			before, err := get(ctx, q, d.Serial)
			if err != nil || before != nil && before.State != out {
				return err // somebody has just said that it stays in
			}
			needed, err := job.NeedsTape(ctx, q, e.Drives.List(), d, time.Now().Add(Ahead))
			if err != nil || needed != 0 {
				return err
			}
			allowed = true
			return q.SetEjection(ctx, row)
		})
		begun = err == nil && allowed
		return begun, err
	})
	if ejected {
		e.Log.InfoContext(ctx, "ejected a tape that no job needs", "serial", d.Serial, "tape", row.Tape)
		return e.setOut(ctx, gen.Ejection(row))
	}
	_, refused := errors.AsType[*fault.Error](err)
	switch {
	case ctx.Err() != nil, errors.Is(err, drives.ErrStopping):
		return nil // the next start looks what has become of it
	case err == nil, refused:
		return nil // somebody was faster, and an event says so
	case !begun:
		return err
	}
	e.Log.ErrorContext(ctx, "a drive did not give out the tape that no job needs", "serial", d.Serial, "err", err)
	row.State = stuck
	return e.store(ctx, row)
}

func (e *Ejector) setOut(ctx context.Context, row gen.Ejection) error {
	row.State = out
	return e.store(ctx, gen.SetEjectionParams(row))
}

// store stores a row also while the server stops, and then tells everybody.
func (e *Ejector) store(ctx context.Context, row gen.SetEjectionParams) error {
	ctx = context.WithoutCancel(ctx)
	row.At = time.Now().Unix()
	if err := e.Store.WriteTx(ctx, func(q *gen.Queries) error { return q.SetEjection(ctx, row) }); err != nil {
		return fmt.Errorf("store what has become of the tape in the drive %s: %w", row.Drive, err)
	}
	e.Bus.Publish(events.DriveUpdated{Drive: row.Drive})
	return nil
}

// rowOf describes the tape in a drive.
func rowOf(d drives.Drive, state string) gen.SetEjectionParams {
	in := d.Loaded
	row := gen.SetEjectionParams{
		Drive: d.Serial, State: state, Stay: in.Stay, Cartridge: in.Cartridge.Cartridge, Tape: in.Tape, Name: in.Cartridge.KnownAs(), At: time.Now().Unix(),
	}
	if in.Blank {
		row.Blank = 1
	}
	return row
}

func get(ctx context.Context, q *gen.Queries, serial string) (*gen.Ejection, error) {
	row, err := q.GetEjection(ctx, serial)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read what becomes of the tape in the drive %s: %w", serial, err)
	}
	return &row, nil
}

// Keep leaves a tape in the drive until somebody takes it out. stay is its drives.Loaded.Stay,
// or "" for whatever tape is there.
func (e *Ejector) Keep(ctx context.Context, serial, stay string) error {
	d, err := e.Drives.Get(serial)
	if err != nil {
		return err
	}
	after, err := e.after(ctx)
	switch {
	case err != nil:
		return err
	case after == 0:
		return fault.New(fault.Conflict, "Tapeshelf does not eject tapes by itself now, so the tape stays in anyway.")
	case d.Loaded == nil || d.Loaded.Stay == "":
		return fault.New(fault.Conflict, "There is no tape in the drive, or tapeshelf is still looking at it.")
	case stay != "" && d.Loaded.Stay != stay:
		return fault.New(fault.Conflict, "That is not the same tape any more, or the drive was away in the meantime. Look at what is in the drive now.")
	}
	err = e.Store.WriteTx(ctx, func(q *gen.Queries) error {
		row, err := get(ctx, q, serial)
		if err != nil {
			return err
		}
		if row != nil && row.State == leaving {
			return fault.New(fault.DriveBusy, "The drive is ejecting the tape already.")
		}
		return q.SetEjection(ctx, rowOf(d, kept))
	})
	if err != nil {
		return err
	}
	e.show(serial, announced{d.Loaded.Stay, drives.Leaving{Kept: true}})
	e.Wake()
	return nil
}

// Ejection is a tape that tapeshelf has ejected, or wanted to.
type Ejection struct {
	Drive string // serial number
	Tape  string // its number, or "" if it is not in the library
	// Name is what the user may know a tape without a number by, or "".
	Name  string
	Blank bool
	// Stuck means that the drive did not give it out.
	Stuck bool
	At    time.Time
}

// Ejections returns what the user has to know: one for each drive in which no other tape was
// since.
func Ejections(ctx context.Context, q *gen.Queries) (all []Ejection, err error) {
	rows, err := q.ListEjections(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the tapes that were ejected: %w", err)
	}
	for _, r := range rows {
		if r.State == out || r.State == stuck {
			all = append(all, Ejection{r.Drive, r.Tape, r.Name, r.Blank == 1, r.State == stuck, time.Unix(r.At, 0)})
		}
	}
	return all, nil
}
