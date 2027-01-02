// Package jobtest has what tests need to run jobs without a real kind or a
// registry of drives.
package jobtest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Kind is a kind of job that is made of functions. The zero value is a job with
// one step that does nothing.
type Kind struct {
	// OnDescribe is optional, as are the others. Without it, the job has Steps.
	OnDescribe func(params json.RawMessage) (job.Description, error)
	Steps      []string // default: write
	OnStep     func(ctx context.Context, run *job.Run) (job.Outcome, error)
	OnResume   func(ctx context.Context, run *job.Run) (job.Outcome, error)
	OnLook     func(r job.Record, status tape.Status) (job.Sight, error)
	OnCleanup  func(r job.Record) error
	// OnFollow says what is left for a job that has not begun with its items.
	OnFollow func(params json.RawMessage) (job.Description, error)
	// OnLookAtBoth and OnAlone are for jobs with a job.Pair.
	OnLookAtBoth func(r job.Record, writes, reads job.InDrive) (job.Sight, error)
	OnAlone      func(r job.Record) (bool, error)
}

// Presenter is a Kind that says which tapes its jobs use.
type Presenter struct {
	*Kind
	OnPresent func(r job.Record, tapes []string, two bool) ([]string, error)
}

// Present implements job.Presenter.
func (p Presenter) Present(r job.Record, tapes []string, two bool) ([]string, error) {
	return p.OnPresent(r, tapes, two)
}

var (
	_ job.Kind     = (*Kind)(nil)
	_ job.Follower = (*Kind)(nil)
	_ job.Pairer   = (*Kind)(nil)

	_ job.Presenter = Presenter{}
)

// LookAtBoth implements job.Pairer. By default, the job waits for ever.
func (k *Kind) LookAtBoth(_ context.Context, r job.Record, writes, reads job.InDrive) (job.Sight, error) {
	if k.OnLookAtBoth != nil {
		return k.OnLookAtBoth(r, writes, reads)
	}
	return job.NotYet, nil
}

// Alone implements job.Pairer. By default, the job needs both drives.
func (k *Kind) Alone(_ context.Context, r job.Record) (bool, error) {
	if k.OnAlone != nil {
		return k.OnAlone(r)
	}
	return false, nil
}

// Follow implements job.Follower. By default, it is Describe.
func (k *Kind) Follow(ctx context.Context, r job.Record) (job.Description, error) {
	var params json.RawMessage
	if err := r.Params(&params); err != nil {
		return job.Description{}, err
	}
	if k.OnFollow != nil {
		return k.OnFollow(params)
	}
	return k.Describe(ctx, params)
}

// Describe implements job.Kind.
func (k *Kind) Describe(_ context.Context, params json.RawMessage) (job.Description, error) {
	if k.OnDescribe != nil {
		return k.OnDescribe(params)
	}
	steps := k.Steps
	if steps == nil {
		steps = []string{job.StepWrite}
	}
	return job.Description{Title: "Test", Access: job.ReadTape, Steps: steps}, nil
}

// Step implements job.Kind. By default, the step is over at once.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if k.OnStep != nil {
		return k.OnStep(ctx, run)
	}
	return job.End(), nil
}

// Resume implements job.Kind. By default, it lets Step continue.
func (k *Kind) Resume(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if k.OnResume != nil {
		return k.OnResume(ctx, run)
	}
	return job.Continue(), nil
}

// Look implements job.Kind. By default, the job waits for ever.
func (k *Kind) Look(_ context.Context, r job.Record, _ tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if k.OnLook != nil {
		return k.OnLook(r, status)
	}
	return job.NotYet, nil
}

// Cleanup implements job.Kind.
func (k *Kind) Cleanup(_ context.Context, r job.Record) error {
	if k.OnCleanup != nil {
		return k.OnCleanup(r)
	}
	return nil
}

// Settle waits in a bubble of testing/synctest until the engine has nothing more
// to do for now. synctest.Wait alone is not enough: when a read meets a write,
// SQLite sleeps for some microseconds, and in a bubble that looks like a
// goroutine with nothing to do. So Settle lets a moment of fake time pass.
func Settle() {
	synctest.Wait()
	time.Sleep(10 * time.Millisecond)
	synctest.Wait()
}

// Drives takes the place of the registry. Unlike the registry, it asks a drive at
// once and not every two seconds. It is safe for concurrent use.
type Drives struct {
	mu    sync.Mutex
	list  []tape.Drive
	roles map[string]drives.Role
	users map[string]int64
}

var _ job.Drives = (*Drives)(nil)

// Set replaces the drives.
func (d *Drives) Set(list ...tape.Drive) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = list
}

// SetRole changes the role of a drive. It is drives.RoleAll at first.
func (d *Drives) SetRole(serial string, role drives.Role) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.roles == nil {
		d.roles = map[string]drives.Role{}
	}
	d.roles[serial] = role
}

// List implements job.Drives.
func (d *Drives) List() []drives.Drive {
	d.mu.Lock()
	defer d.mu.Unlock()
	var list []drives.Drive
	for _, drive := range d.list {
		info := drive.Info()
		role, ok := d.roles[info.Serial]
		if !ok {
			role = drives.RoleAll
		}
		list = append(list, drives.Drive{DriveInfo: info, Role: role, Job: d.users[info.Serial]})
	}
	return list
}

// Get is for a kind that asks about the tape in its own drive. The name of the stay is made
// of everything that the registry looks at, so it changes at the same moments.
func (d *Drives) Get(serial string) (drives.Drive, error) {
	d.mu.Lock()
	list, job, role := d.list, d.users[serial], d.roles[serial]
	d.mu.Unlock()
	i := slices.IndexFunc(list, func(one tape.Drive) bool { return one.Info().Serial == serial })
	if i < 0 {
		return drives.Drive{}, tape.ErrDriveGone
	}
	one := drives.Drive{DriveInfo: list[i].Info(), Role: cmp.Or(role, drives.RoleAll), Job: job, State: drives.StateIdle}
	status, err := list[i].Status(context.Background())
	switch {
	case errors.Is(err, tape.ErrDriveGone):
		one.State = drives.StateGone
		return one, nil
	case err != nil:
		return one, err
	case job != 0:
		one.State = drives.StateBusy
	}
	one.Alerts, one.AlertsKnown, one.CleanedAt, one.Loads = status.Alerts, status.AlertsKnown, status.CleanedAt, status.Loads
	if t := status.Tape; t != nil {
		one.Loaded = &drives.Loaded{
			Blank: t.Content == tape.ContentBlank, WriteProtected: t.WriteProtected, LTFS: t.Content == tape.ContentVolume, Foreign: t.Content != tape.ContentBlank,
			Cartridge: *t, Stay: fmt.Sprint(*status.Loads, t.Cartridge, t.Content, t.Volume.UUID, t.WriteProtected),
		}
	}
	return one, nil
}

// Seeing lists its drives with what is in them, as the registry does.
type Seeing struct {
	*Drives
	// Library knows the numbers of the tapes, if it is not nil.
	Library *library.Library
}

// List implements job.Drives.
func (s Seeing) List() []drives.Drive {
	all := s.Drives.List()
	for i, d := range all {
		now, err := s.Get(d.Serial)
		if err != nil {
			continue
		}
		if s.Library != nil && now.Loaded != nil && now.Loaded.Cartridge.KnownUUID() != "" {
			uuid := now.Loaded.Cartridge.KnownUUID()
			numbers, _ := s.Library.Numbers(context.Background(), []string{uuid})
			now.Loaded.Tape = numbers[uuid]
		}
		all[i] = now
	}
	return all
}

// NoBackups stands for the copies of the catalog on a tape, which would take most of the time of a test.
type NoBackups struct{}

// StartAfterTape implements ontape.Backups, as does Export.
func (NoBackups) StartAfterTape() {}

func (NoBackups) Export(_ context.Context, w io.Writer) error {
	_, err := w.Write(make([]byte, 5_000))
	return err
}

// find returns a drive if nobody uses it.
func (d *Drives) find(serial string) (tape.Drive, error) {
	if job := d.users[serial]; job != 0 {
		return nil, fmt.Errorf("%w: job %d uses the drive", tape.ErrBusy, job)
	}
	for _, drive := range d.list {
		if drive.Info().Serial == serial {
			return drive, nil
		}
	}
	return nil, tape.ErrDriveGone
}

// Status implements job.Drives.
func (d *Drives) Status(serial string) (tape.Status, error) {
	d.mu.Lock()
	drive, err := d.find(serial)
	d.mu.Unlock()
	if err != nil {
		return tape.Status{}, err
	}
	return drive.Status(context.Background())
}

// TapesInUse implements job.Drives. It never names a tape, so an engine that stops waits as briefly as
// for steps without one. The registry does it right.
func (d *Drives) TapesInUse() []string { return nil }

// Use implements job.Drives.
func (d *Drives) Use(_ context.Context, serial string, job int64, f func(tape.Drive) error) error {
	d.mu.Lock()
	drive, err := d.find(serial)
	if err == nil {
		if d.users == nil {
			d.users = map[string]int64{}
		}
		d.users[serial] = job
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.users, serial)
	}()
	return f(drive)
}
