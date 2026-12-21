package cleaning_test

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/cleaning"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// watch starts a watcher, as the server does.
func (r *rig) watch() (stop func()) {
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	w := &cleaning.Watcher{Log: slog.New(slog.DiscardHandler), Store: r.store, Bus: r.bus, Drives: r.registry}
	go func() { defer close(done); w.Run(ctx) }()
	r.wait(time.Second)
	return func() { cancel(); <-done }
}

// wantProblems compares how many problems there have been and how many are open, and returns
// the newest one.
func (r *rig) wantProblems(when string, all, open int) problem.Problem {
	r.t.Helper()
	page, err := problem.List(r.t.Context(), r.store.Read(), false, paging.Request{Limit: 100})
	r.must(err)
	still := 0
	for _, p := range page.Items {
		if p.ResolvedAt == nil {
			still++
		}
		if p.Kind != problem.DriveDirty || p.Drive != serial || p.Job != 0 || p.Action != "" || p.Message == "" {
			r.t.Errorf("%s: a problem is %+v", when, p)
		}
	}
	if len(page.Items) != all || still != open {
		r.t.Fatalf("%s: there are %d problems and %d are open, want %d and %d", when, len(page.Items), still, all, open)
	}
	if all == 0 {
		return problem.Problem{}
	}
	return page.Items[0]
}

func TestADirtyDriveIsStored(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		changes := r.bus.Subscribe()
		defer changes.Close()
		stop := r.watch()
		r.wantProblems("a clean drive", 0, 0)

		r.drive.RaiseAlert(tape.AlertCleanNow)
		r.wait(time.Minute)
		began := time.Now()
		first := r.wantProblems("a dirty drive", 1, 1)
		if began.Sub(first.OpenedAt) > time.Minute {
			t.Errorf("it was opened at %v", first.OpenedAt)
		}

		// It stays the same one after a restart and while the drive is switched off.
		stop()
		r.drive.PowerOff()
		r.wait(time.Minute)
		defer r.watch()()
		r.wait(time.Hour)
		r.drive.PowerOn()
		r.drive.RaiseAlert(tape.AlertCleanNow) // a drive forgets its alerts without power
		r.wait(time.Minute)
		if p := r.wantProblems("after a restart", 1, 1); p.ID != first.ID || !p.OpenedAt.Equal(first.OpenedAt) {
			t.Errorf("the problem is %+v, and was %+v", p, first)
		}

		r.insert(fake.TapeOptions{Cleaning: true, UsedUp: true})
		var facts problem.DirtyFacts
		if p := r.wantProblems("after a used up cartridge", 1, 1); p.Facts(&facts) != nil || !facts.Expired || p.Message == first.Message {
			t.Errorf("the problem is %+v with %+v", p, facts)
		}
		// Nobody has started a job for that.
		r.insert(fake.TapeOptions{Cleaning: true})
		r.wait(10 * time.Minute)
		r.wantProblems("after the cleaning", 1, 0)

		r.drive.RaiseAlert(tape.AlertCleanPeriodic)
		r.wait(time.Minute)
		if p := r.wantProblems("once more", 2, 1); p.ID == first.ID {
			t.Error("the old problem is open again")
		}
		opened, resolved := 0, 0
		for len(changes.C) > 0 {
			switch (<-changes.C).Event.(type) {
			case events.ProblemOpened:
				opened++
			case events.ProblemResolved:
				resolved++
			}
		}
		if opened != 2 || resolved != 1 {
			t.Errorf("%d events say that a problem was opened, and %d that one was resolved", opened, resolved)
		}
	})
}

// listed is the registry with the role of the drive taken away.
type listed struct {
	*drives.Registry
	replaced atomic.Bool
}

func (l *listed) List() []drives.Drive {
	all := l.Registry.List()
	if l.replaced.Load() {
		all[0].Role, all[0].State = "", drives.StateNew
	}
	return all
}

// Nobody has to clean a drive that gets no jobs any more.
func TestADirtyDriveIsReplaced(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		list := &listed{Registry: r.registry}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		w := &cleaning.Watcher{Log: slog.New(slog.DiscardHandler), Store: r.store, Bus: r.bus, Drives: list}
		go func() { defer close(done); w.Run(ctx) }()
		defer func() { cancel(); <-done }()
		r.drive.RaiseAlert(tape.AlertCleanNow)
		r.wait(time.Minute)
		r.wantProblems("a dirty drive", 1, 1)
		list.replaced.Store(true)
		r.bus.Publish(events.DriveUpdated{Drive: serial})
		r.wait(time.Minute)
		r.wantProblems("after another one was chosen", 1, 0)
	})
}

// A drive waits for a cleaning cartridge, and another one gets its jobs. Nobody is asked any more to
// clean the old one: its cleaning is cancelled, and its problem is over. docs/product.md, "Another
// drive takes over", has the rule.
func TestAnotherDriveTakesOverACleaning(t *testing.T) {
	t.Parallel()
	with(t, func(t *testing.T, r *rig) {
		defer r.watch()()
		r.drive.RaiseAlert(tape.AlertCleanNow)
		r.wait(time.Minute)
		r.wantProblems("a dirty drive", 1, 1)
		id := r.queue(cleaning.Spec(serial))
		r.want(id, "waiting cleaning", "Insert a cleaning cartridge.")

		next, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5})
		r.must(err)
		r.next.Store(next)
		r.wait(10 * time.Second)
		_, err = r.registry.Choose("HU2", func(c drives.Change, store func(context.Context, *gen.Queries) error) error {
			return r.engine.TakeOver(t.Context(), c, func(ctx context.Context, q *gen.Queries) (func(), error) { return nil, store(ctx, q) })
		})
		r.must(err)
		r.wait(time.Minute)
		if j := r.want(id, "cancelled", ""); j.Wait != nil || j.Problem != nil {
			t.Errorf("the cleaning still waits for %+v, with the problem %v", j.Wait, j.Problem)
		}
		r.wantProblems("after another drive was chosen", 1, 0)
	})
}
