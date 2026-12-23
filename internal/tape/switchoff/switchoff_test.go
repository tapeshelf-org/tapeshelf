package switchoff_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
)

// The drives: one is in the computer workshop, and one in the NAS.
const (
	there = "HU1"
	here  = "HU2"
	token = "Workshop drive"
)

// rig is a tapeshelf around a Switcher. Its computer is on, and nothing needs it.
type rig struct {
	t        *testing.T
	store    *store.Store
	bus      *events.Bus
	switcher *switchoff.Switcher

	mu       sync.Mutex
	minutes  int
	setUp    bool
	scanning bool
	scanAt   time.Time
	drives   []drives.Drive
	agent    remote.AgentState
	refuses  error
	asked    []time.Time // when it was asked to switch itself off
}

func (r *rig) List() []drives.Drive {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.drives)
}

func (r *rig) State() remote.HubState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return remote.HubState{Agents: []remote.AgentState{r.agent}}
}

func (r *rig) PowerOff(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name != token {
		r.t.Errorf("the computer %q was asked", name)
	}
	r.asked = append(r.asked, time.Now())
	return r.refuses
}

// with runs f in a bubble with a Switcher that switches off after 30 minutes. What before changes is
// so from the start; it can be nil.
func with(t *testing.T, before, f func(r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		info := func(serial, computer string) tape.DriveInfo {
			return tape.DriveInfo{Serial: serial, Generation: 5, Computer: computer}
		}
		r := &rig{t: t, store: storetest.New(t), bus: events.New(), minutes: 30, setUp: true,
			drives: []drives.Drive{
				{DriveInfo: info(there, "workshop"), Role: drives.RoleAll, State: drives.StateIdle},
				{DriveInfo: info(here, ""), Role: drives.RoleAll, State: drives.StateIdle},
			},
			agent: remote.AgentState{Name: token, Since: time.Now(), Computer: remote.Computer{Name: "workshop", Power: &remote.PowerState{}},
				Drives: []remote.OfferState{{Info: info(there, "workshop")}}},
		}
		r.switcher = switchoff.New(switchoff.Config{
			Log: slog.New(slog.DiscardHandler), Store: r.store, Bus: r.bus, Drives: r, Computers: r,
			Settings: func(context.Context) (config.Settings, error) {
				r.mu.Lock()
				defer r.mu.Unlock()
				var s config.Settings
				s.Drives.PowerOffAfterMinutes.Value = r.minutes
				return s, nil
			},
			Ready: func(context.Context) (bool, error) {
				r.mu.Lock()
				defer r.mu.Unlock()
				return r.setUp, nil
			},
			Scan: func(context.Context) (bool, *time.Time, error) {
				r.mu.Lock()
				defer r.mu.Unlock()
				if r.scanAt.IsZero() {
					return r.scanning, nil, nil
				}
				return r.scanning, new(r.scanAt), nil
			},
		})
		if before != nil {
			before(r)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.switcher.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()
		r.settle()
		f(r)
	})
}

// settle waits until the Switcher has looked.
func (r *rig) settle() { jobtest.Settle() }

// change changes something and tells it.
func (r *rig) change(e events.Event, f func()) {
	r.t.Helper()
	r.mu.Lock()
	f()
	r.mu.Unlock()
	if e != nil {
		r.bus.Publish(e)
	}
	r.settle()
}

func (r *rig) write(f func(ctx context.Context, q *gen.Queries) error) {
	r.t.Helper()
	ctx := r.t.Context()
	if err := r.store.WriteTx(ctx, func(q *gen.Queries) error { return f(ctx, q) }); err != nil {
		r.t.Fatal(err)
	}
	r.bus.Publish(events.QueueChanged{})
	r.settle()
}

// addJob adds a job that adds to a tape. at is for a scheduled one. drive is the one that it holds, or "".
func (r *rig) addJob(state, only, drive string, at time.Time) (id int64) {
	r.t.Helper()
	r.write(func(ctx context.Context, q *gen.Queries) (err error) {
		add := gen.AddJobParams{Kind: "write", Title: "Games", Tapes: `["T001"]`, Params: "{}", State: state, Rank: 1, Access: "append", OnlyDrive: only, CreatedAt: time.Now().Unix()}
		if !at.IsZero() {
			add.ScheduledAt = new(at.Unix())
		}
		if id, err = q.AddJob(ctx, add); err != nil || drive == "" {
			return err
		}
		return q.UpdateJob(ctx, gen.UpdateJobParams{State: state, Rank: 1, Drive: drive, HoldsDrive: 1, OnlyDrive: only, ID: id})
	})
	return id
}

func (r *rig) removeJob(id int64) {
	r.t.Helper()
	r.write(func(ctx context.Context, q *gen.Queries) error { return q.DeleteJob(ctx, id) })
}

func (r *rig) times() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.asked)
}

// goesOffIn checks that the computer is asked after this time from now, once and not before. The clock
// of a test has gone on by a moment with each settle.
func (r *rig) goesOffIn(after time.Duration) {
	r.t.Helper()
	before := r.times()
	at := time.Now().Add(after)
	if got := r.switcher.Status(token).At; got.Sub(at).Abs() > time.Second {
		r.t.Errorf("it is to be switched off at %v, want %v", got, at)
	}
	time.Sleep(after - time.Second)
	r.settle()
	if r.times() != before {
		r.t.Error("it was switched off too early")
	}
	time.Sleep(time.Until(at) + time.Second)
	r.settle()
	if n := r.times(); n != before+1 {
		r.t.Errorf("it was asked %d times, want once", n-before)
	}
}

// staysOn checks that nothing happens for some hours.
func (r *rig) staysOn(hours int) {
	r.t.Helper()
	before := r.times()
	time.Sleep(time.Duration(hours) * time.Hour)
	r.settle()
	if n := r.times(); n != before {
		r.t.Errorf("it was switched off %v ago, after which it was asked %d times", time.Since(r.asked[before]), n-before)
	}
}

func TestSwitchedOffWhenNothingNeedsIt(t *testing.T) {
	t.Parallel()
	with(t, nil, func(r *rig) { r.goesOffIn(30 * time.Minute) })
}

// Each reason alone keeps the computer on for as long as it lasts, and the minutes count from its end.
func TestReasonsToStayOn(t *testing.T) {
	t.Parallel()
	type reason struct {
		begin, end func(r *rig)
		status     switchoff.Status
	}
	withJob := func(state, only, drive string) reason {
		var id int64
		return reason{func(r *rig) { id = r.addJob(state, only, drive, time.Time{}) }, func(r *rig) { r.removeJob(id) }, switchoff.Status{Job: 1}}
	}
	drive := func(change func(*drives.Drive)) func(r *rig) {
		return func(r *rig) { r.change(events.DriveUpdated{Drive: there}, func() { change(&r.drives[0]) }) }
	}
	var soon int64
	for name, tt := range map[string]reason{
		"a job runs":                     withJob("running", "", there),
		"a job is paused there":          withJob("paused", "", there),
		"a job waits there":              withJob("waiting", "", there),
		"a job has stopped":              withJob("stopped", "", ""),
		"a job is queued for any drive":  withJob("queued", "", ""),
		"a job is queued for this drive": withJob("queued", there, ""),
		"a job begins in less than 12 h": {func(r *rig) { soon = r.addJob("scheduled", "", "", time.Now().Add(11*time.Hour)) }, func(r *rig) { r.removeJob(soon) },
			switchoff.Status{Job: 1}},
		"a scan runs": {func(r *rig) { r.change(events.ScanProgress{}, func() { r.scanning = true }) },
			func(r *rig) { r.change(events.ScanDone{}, func() { r.scanning = false }) }, switchoff.Status{Scan: true}},
		"the nightly scan begins soon": {func(r *rig) { r.change(events.ScanDone{}, func() { r.scanAt = time.Now().Add(65 * time.Minute) }) },
			func(r *rig) { r.change(events.ScanDone{}, func() { r.scanAt = time.Now().Add(24 * time.Hour) }) }, switchoff.Status{Scan: true}},
		"the drive is busy":           {drive(func(d *drives.Drive) { d.State = drives.StateBusy }), drive(func(d *drives.Drive) { d.State = drives.StateIdle }), switchoff.Status{Busy: true}},
		"the drive says it has a job": {drive(func(d *drives.Drive) { d.Job = 7 }), drive(func(d *drives.Drive) { d.Job = 0 }), switchoff.Status{Busy: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, nil, func(r *rig) {
				time.Sleep(20 * time.Minute)
				tt.begin(r)
				if got := r.switcher.Status(token); got != tt.status {
					r.t.Errorf("the page says %+v, want %+v", got, tt.status)
				}
				r.staysOn(3)
				tt.end(r)
				r.goesOffIn(30 * time.Minute)
			})
		})
	}
}

// What does not concern the computer does not keep it on.
func TestNoReasonsToStayOn(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]func(r *rig){
		"a job runs in the drive of the NAS":  func(r *rig) { r.addJob("running", "", here, time.Time{}) },
		"a job is queued for that drive":      func(r *rig) { r.addJob("queued", here, "", time.Time{}) },
		"a job begins in some days":           func(r *rig) { r.addJob("scheduled", "", "", time.Now().Add(13*time.Hour)) },
		"the nightly scan begins in 2 h":      func(r *rig) { r.scanAt = time.Now().Add(2 * time.Hour) },
		"the drive of the NAS is busy":        func(r *rig) { r.drives[1].State = drives.StateBusy },
		"a tape is in the drive, not mounted": func(r *rig) { r.drives[0].Loaded = &drives.Loaded{Tape: "T001", Stay: "1"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, before, func(r *rig) { r.goesOffIn(30 * time.Minute) })
		})
	}
}

// Only a computer that allows it is ever asked, and only if the user has chosen that.
func TestNeverSwitchedOff(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]func(r *rig){
		"by default":                func(r *rig) { r.minutes = 0 },
		"during the setup":          func(r *rig) { r.setUp = false },
		"it does not allow it":      func(r *rig) { r.agent.Computer.Power = nil },
		"it cannot":                 func(r *rig) { r.agent.Computer.Power = &remote.PowerState{Broken: "the folder is missing"} },
		"it does so already":        func(r *rig) { r.agent.Computer.Power = &remote.PowerState{Off: true} },
		"it has not said who it is": func(r *rig) { r.agent.Connecting = true },
		"it has failed to do so once": func(r *rig) {
			r.agent.Computer.Power = &remote.PowerState{Failed: "Nothing has taken the request.", FailedAt: time.Now()}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, before, func(r *rig) {
				r.staysOn(30)
				if got := r.switcher.Status(token); got != (switchoff.Status{}) {
					r.t.Errorf("the page says %+v", got)
				}
			})
		})
	}
}

// Somebody is there, so the minutes begin again.
func TestAPersonHasTime(t *testing.T) {
	t.Parallel()
	for name, does := range map[string]func(r *rig){
		"looks at the page": func(r *rig) { r.switcher.Used(); r.settle() },
		"inserts a tape": func(r *rig) {
			r.change(events.DriveUpdated{}, func() { r.drives[0].Loaded = &drives.Loaded{Blank: true} })
		},
		"changes the time": func(r *rig) {
			r.change(events.SettingsUpdated{}, func() { r.minutes = 15 })
			r.change(events.SettingsUpdated{}, func() { r.minutes = 30 })
		},
		"starts the agent anew": func(r *rig) { r.change(events.DriveUpdated{}, func() { r.agent.Since = time.Now() }) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, nil, func(r *rig) {
				time.Sleep(25 * time.Minute)
				does(r)
				if r.times() != 0 {
					r.t.Error("it was switched off at once")
				}
				r.goesOffIn(30 * time.Minute)
			})
		})
	}
}

// The computer decides itself. After its refusal, the minutes begin again, and the page says why.
func TestTheComputerRefuses(t *testing.T) {
	t.Parallel()
	with(t, func(r *rig) { r.refuses = fmt.Errorf("files wait in the spool: %w", tape.ErrBusy) }, func(r *rig) {
		r.goesOffIn(30 * time.Minute)
		if got := r.switcher.Status(token); got.Refused != "files wait in the spool: "+tape.ErrBusy.Error() || time.Since(got.RefusedAt) > 2*time.Second {
			t.Errorf("the page says %+v", got)
		}
		time.Sleep(30 * time.Minute)
		r.settle()
		if r.times() != 2 {
			t.Errorf("it was asked %d times", r.times())
		}
		// A job makes that old news.
		id := r.addJob("queued", "", "", time.Time{})
		r.removeJob(id)
		if got := r.switcher.Status(token); got.Refused != "" || got.At.IsZero() {
			t.Errorf("after a job, the page says %+v", got)
		}
	})
}

// A call that fails otherwise, such as at the end of the connection, is not repeated at once either.
func TestTheCallFails(t *testing.T) {
	t.Parallel()
	with(t, func(r *rig) { r.refuses = errors.New("no answer") }, func(r *rig) {
		r.goesOffIn(30 * time.Minute)
		if got := r.switcher.Status(token); got.Refused != "" {
			t.Errorf("the page says %+v", got)
		}
		time.Sleep(29 * time.Minute)
		if r.times() != 1 {
			t.Errorf("it was asked %d times", r.times())
		}
	})
}

// It was asked, and is still on: something is wrong with it, so it is not asked every half an hour.
func TestStillOnAfterwards(t *testing.T) {
	t.Parallel()
	with(t, nil, func(r *rig) {
		r.goesOffIn(30 * time.Minute)
		r.change(events.DriveUpdated{}, func() { r.agent.Computer.Power = &remote.PowerState{Off: true} })
		time.Sleep(5 * time.Minute)
		// The clock of the computer is wrong, which must not matter.
		r.change(events.DriveUpdated{}, func() {
			r.agent.Computer.Power = &remote.PowerState{Failed: "It is still on.", FailedAt: time.Now().Add(24 * time.Hour)}
		})
		r.staysOn(10)
		id := r.addJob("queued", "", "", time.Time{})
		r.removeJob(id)
		r.goesOffIn(30 * time.Minute)
	})
}
