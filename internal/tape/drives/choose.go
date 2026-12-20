package drives

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Change is a drive that gets the jobs in place of others.
type Change struct {
	To Drive
	// From are the drives that got the jobs until now. There is one at most, unless somebody
	// has changed the database.
	From []Drive
}

// Nothing says that the drive gets the jobs already, and no other one does.
func (c Change) Nothing() bool { return c.To.Chosen() && len(c.From) == 0 }

// ChangeTo returns what Choose would do, or its error. The tapes in the drives have no
// numbers.
func (r *Registry) ChangeTo(serial string) (c Change, err error) {
	if c.To, err = r.get(serial); err != nil {
		return c, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, known := range slices.SortedFunc(maps.Values(r.drives), byAge) {
		// A simulated drive never takes the place of a real one. One that is not connected
		// counts, too, although no list has it.
		if d := known.drive(); d.Serial != serial && d.Chosen() && d.Simulated == c.To.Simulated {
			c.From = append(c.From, d)
		}
	}
	if !c.Nothing() && c.To.State == StateGone {
		return c, tape.ErrDriveGone
	}
	return c, nil
}

// Store writes who gets the jobs, in the transaction of somebody else.
type Store = func(context.Context, *gen.Queries) error

// Choose gives the jobs to a drive and takes them from every other one. The others stay in
// the list, and get nothing until somebody chooses them again. It fails with
// tape.ErrDriveGone if the drive is not connected, and does nothing if there is nothing to
// change.
//
// commit carries out everything that belongs to the change in one transaction, and calls
// store in it as the last thing. Whoever decides in a later transaction which job a drive
// gets sees the new roles. If commit returns an error, nothing has changed.
func (r *Registry) Choose(serial string, commit func(c Change, store Store) error) (Change, error) {
	r.changing <- struct{}{}
	defer func() { <-r.changing }()
	c, err := r.ChangeTo(serial)
	if err != nil || c.Nothing() {
		return c, err
	}
	var roles []RoleOf
	for _, d := range c.From {
		roles = append(roles, RoleOf{Serial: d.Serial})
	}
	roles = append(roles, RoleOf{serial, RoleAll})
	if err := r.setRoles(roles, func(store Store) error { return commit(c, store) }); err != nil {
		return c, err
	}
	r.log.Info("another tape drive gets the jobs", "serial", serial)
	if c.To, err = r.get(serial); err != nil {
		return c, err
	}
	return c, nil
}

// RoleOf is the role that a drive gets. Without one, it gets no jobs.
type RoleOf struct {
	Serial string
	Role   Role
}

// setRoles stores roles with everything that commit does, as Choose describes it. The caller has
// Registry.changing.
func (r *Registry) setRoles(roles []RoleOf, commit func(Store) error) error {
	type next struct {
		*drive
		role   *string
		before gen.Drive
	}
	var all []next
	for _, one := range roles {
		n := next{drive: r.find(one.Serial)}
		n.before = n.row
		if one.Role != "" {
			n.role = new(string(one.Role))
		}
		all = append(all, n)
	}
	err := commit(func(ctx context.Context, q *gen.Queries) error {
		for _, d := range all {
			if err := q.SetDriveRole(ctx, gen.SetDriveRoleParams{Role: d.role, Serial: d.serial}); err != nil {
				return fmt.Errorf("store which drive gets the jobs: %w", err)
			}
		}
		// Before the end of the transaction, so that nobody can decide in between.
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, d := range all {
			d.row.Role, d.row.Dismissed, d.row.Version = d.role, 0, d.before.Version+1
		}
		return nil
	})
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, d := range all {
			d.row.Role, d.row.Dismissed, d.row.Version = d.before.Role, d.before.Dismissed, d.before.Version
		}
		return err
	}
	for _, d := range all {
		d.stored.Role, d.stored.Dismissed, d.stored.Version = d.row.Role, d.row.Dismissed, d.row.Version
		r.bus.Publish(events.DriveUpdated{Drive: d.serial})
	}
	return nil
}

// Addition is a drive that gets jobs next to others.
type Addition struct {
	To Drive
	// With are the others that get jobs, as they are before.
	With []Drive
	// Roles are those that change. There are none if the drive gets jobs already.
	Roles []RoleOf
}

// AddTo returns what Add would do, or its error.
func (r *Registry) AddTo(serial string) (a Addition, err error) {
	c, err := r.ChangeTo(serial)
	a.To, a.With = c.To, c.From
	if err != nil || c.To.Chosen() {
		return a, err
	}
	a.Roles = RolesTogether(a.To, a.With)
	return a, nil
}

// RolesTogether returns the roles that change when a drive gets jobs next to others, its own last. Add
// says why.
func RolesTogether(to Drive, with []Drive) (roles []RoleOf) {
	role := RoleAll
	for _, d := range with {
		switch {
		case d.Generation > to.Generation && d.Role.Allows(NewVolumes):
			role = RoleFinishVolumes
		case d.Generation < to.Generation && d.Role == RoleAll:
			roles = append(roles, RoleOf{d.Serial, RoleFinishVolumes})
		}
	}
	return append(roles, RoleOf{to.Serial, role})
}

// Add gives jobs to a drive next to those that get some already. The newest generation begins the
// new volumes from then on, and an older one only finishes what it can; two of the same generation
// do the same. A role that somebody has chosen stays. Nothing happens to a drive that gets jobs
// already. commit and the errors are as for Choose.
func (r *Registry) Add(serial string, commit func(a Addition, store Store) error) (Addition, error) {
	r.changing <- struct{}{}
	defer func() { <-r.changing }()
	a, err := r.AddTo(serial)
	if err != nil || len(a.Roles) == 0 {
		return a, err
	}
	if err := r.setRoles(a.Roles, func(store Store) error { return commit(a, store) }); err != nil {
		return a, err
	}
	r.log.Info("one more tape drive gets jobs", "serial", serial)
	a.To, err = r.get(serial)
	return a, err
}

// SetRole changes the role of a drive that gets jobs. version is the one that the caller has seen,
// see fault.CheckVersion. A job that holds the drive goes on as before, so the role counts for the
// next one. commit is as for Choose.
func (r *Registry) SetRole(serial string, version int64, role Role, commit func(store Store) error) (Drive, error) {
	r.changing <- struct{}{}
	defer func() { <-r.changing }()
	d, err := r.get(serial)
	if err != nil {
		return d, err
	}
	if !slices.Contains(Roles(), role) {
		return d, fault.Invalid("role", "must be all, new_volumes, finish_volumes or read_only.")
	}
	if err := fault.CheckVersion(d.Version, version); err != nil {
		return d, err
	}
	if !d.Chosen() {
		return d, fault.New(fault.Conflict, "The drive %s gets no jobs, so it has no role. Choose it first.", serial)
	}
	if d.Role == role {
		return d, nil
	}
	if err := r.setRoles([]RoleOf{{serial, role}}, commit); err != nil {
		return d, err
	}
	r.log.Info("a tape drive has another role", "serial", serial, "role", role)
	return r.get(serial)
}

// Dismiss notes that nobody wants to be asked about a drive that gets no jobs. It can still be
// chosen. Doing it twice changes nothing more.
func (r *Registry) Dismiss(ctx context.Context, serial string) (Drive, error) {
	r.changing <- struct{}{}
	defer func() { <-r.changing }()
	d, err := r.get(serial)
	if err != nil || d.Dismissed {
		return d, err
	}
	if d.Chosen() {
		return d, fault.New(fault.Conflict, "The drive %s gets jobs already, so there is no question about it.", serial)
	}
	err = r.store.WriteTx(ctx, func(q *gen.Queries) error { return q.DismissDrive(ctx, serial) })
	if err != nil {
		return d, fmt.Errorf("store that nobody asks about a drive: %w", err)
	}
	one := r.find(serial)
	r.mu.Lock()
	one.row.Dismissed = 1 // the version stays, because it says whether the drive ever had a role
	r.mu.Unlock()
	one.stored.Dismissed = 1
	r.bus.Publish(events.DriveUpdated{Drive: serial})
	return r.get(serial)
}
