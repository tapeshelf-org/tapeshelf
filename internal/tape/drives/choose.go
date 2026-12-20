package drives

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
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
	type next struct {
		*drive
		role   *string
		before gen.Drive
	}
	var all []next
	for _, d := range c.From {
		all = append(all, next{drive: r.find(d.Serial)})
	}
	all = append(all, next{drive: r.find(serial), role: new(string(RoleAll))})
	for i := range all {
		all[i].before = all[i].row
	}
	err = commit(c, func(ctx context.Context, q *gen.Queries) error {
		for _, d := range all {
			if err := q.SetDriveRole(ctx, gen.SetDriveRoleParams{Role: d.role, Serial: d.serial}); err != nil {
				return fmt.Errorf("store which drive gets the jobs: %w", err)
			}
		}
		// Before the end of the transaction, so that nobody can decide in between.
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, d := range all {
			d.row.Role, d.row.Version = d.role, d.before.Version+1
		}
		return nil
	})
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, d := range all {
			d.row.Role, d.row.Version = d.before.Role, d.before.Version
		}
		return c, err
	}
	for _, d := range all {
		d.stored.Role, d.stored.Version = d.row.Role, d.row.Version
		r.bus.Publish(events.DriveUpdated{Drive: d.serial})
	}
	r.log.Info("another tape drive gets the jobs", "serial", serial)
	if c.To, err = r.get(serial); err != nil {
		return c, err
	}
	return c, nil
}
