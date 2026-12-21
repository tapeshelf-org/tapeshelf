package collection

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// This file stores what somebody has chosen for the move to another generation of tapes. "Drive changes
// and migration" in docs/product.md has the rules, and app.PlanMigration says what follows from them.
//
// There are only two marks, and every plan of a collection follows them: a tape that is Leaving, and
// a collection whose next volume starts now. Everything else comes from the roles of the drives.

// GenerationFacts is what the choices are based on.
type GenerationFacts struct {
	// Version stands for the collections, the tapes, the drives and the choices. It does not change
	// when a job writes or when a scan finds something, as long as the same choices are possible.
	Version string
	Applied *library.GenerationPlan // the last plan that was applied, or nil
	// StartNow has the generation of each collection whose next volume begins however little waits.
	StartNow map[string]tape.Generation
}

// GenerationFacts returns them for the drives as they are now.
func (c *Collections) GenerationFacts(ctx context.Context, all []drives.Drive) (f GenerationFacts, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		f, err = generationFacts(ctx, q, all)
		return err
	})
	return f, err
}

// GoneOnTape returns, by slug, how many files of each collection are gone from the NAS while a tape
// that counts has a version of them, read back. A move to new tapes keeps those and no others. A
// collection without such a file is missing.
func (c *Collections) GoneOnTape(ctx context.Context) (map[string]int64, error) {
	kept := map[string]int64{}
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		rows, err := tx.Collections()
		for _, row := range rows {
			n, err := tx.GoneOnTape(row.ID)
			if err != nil {
				return err
			}
			if n > 0 {
				kept[row.Slug] = n
			}
		}
		return err
	})
	return kept, err
}

func generationFacts(ctx context.Context, q *gen.Queries, all []drives.Drive) (f GenerationFacts, err error) {
	rows, err := catalog.In(ctx, q).Collections()
	if err != nil {
		return f, err
	}
	tapes, err := library.Tapes(ctx, q)
	if err != nil {
		return f, err
	}
	if f.Applied, err = library.AppliedPlan(ctx, q); err != nil {
		return f, err
	}
	sum := sha256.New()
	f.StartNow = map[string]tape.Generation{}
	for _, row := range rows {
		f.StartNow[row.Slug] = tape.Generation(row.StartOn)
		fmt.Fprintln(sum, "collection", row.ID, row.Kind, row.State, row.Copies, row.StartOn)
	}
	for _, t := range tapes {
		fmt.Fprintln(sum, "tape", t.ID, t.Generation, t.Collection, t.Volume, t.Copy, t.Condition, t.Full, t.Suspect, t.Leaving)
	}
	sorted := slices.SortedFunc(slices.Values(all), func(a, b drives.Drive) int { return cmp.Compare(a.Serial, b.Serial) })
	for _, d := range sorted {
		fmt.Fprintln(sum, "drive", d.Serial, d.Generation, d.Role, d.State == drives.StateGone)
	}
	if f.Applied != nil {
		fmt.Fprintln(sum, "applied", f.Applied.Generation)
	}
	f.Version = fmt.Sprintf("%x", sum.Sum(nil)[:8])
	return f, nil
}

// GenerationChoices is what somebody has chosen.
type GenerationChoices struct {
	Generation tape.Generation
	Version    string // GenerationFacts.Version of what was seen
	// Leaving has open tapes by their numbers, and StartNow collections by their slugs. Everything
	// that is not there stays as it is.
	Leaving, StartNow map[string]bool
}

// ChoicesWrite stores choices in the transaction in which the drives get their roles, so that there
// is either all of it or nothing.
type ChoicesWrite struct {
	c         *Collections
	lib       *library.Library
	drives    func() []drives.Drive
	set       GenerationChoices
	committed func()
}

// Choosing prepares to store choices. all returns the drives as they are at that moment.
func (c *Collections) Choosing(lib *library.Library, all func() []drives.Drive, set GenerationChoices) *ChoicesWrite {
	return &ChoicesWrite{c: c, lib: lib, drives: all, set: set}
}

// Alone stores the choices if no drive gets another role.
func (w *ChoicesWrite) Alone(ctx context.Context) error {
	store := w.Before(func(context.Context, *gen.Queries) error { return nil })
	return w.c.store.WriteTx(ctx, func(q *gen.Queries) error { return store(ctx, q) })
}

// Before returns a function for a transaction of somebody else: it refuses what was chosen for
// another state of the library, and stores the choices before next. Call Publish afterwards.
func (w *ChoicesWrite) Before(next drives.Store) drives.Store {
	return func(ctx context.Context, q *gen.Queries) error {
		if err := w.check(ctx, q); err != nil {
			return err
		}
		return w.Stored(next)(ctx, q)
	}
}

// Checked is for a transaction that changes tapes itself before it stores the choices with Stored.
func (w *ChoicesWrite) Checked(next func(context.Context, *gen.Queries) (func(), error)) func(context.Context, *gen.Queries) (func(), error) {
	return func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := w.check(ctx, q); err != nil {
			return nil, err
		}
		return next(ctx, q)
	}
}

// ErrGenerationChanged says that a plan was made for another state of the library than the current one.
func ErrGenerationChanged(version string) error {
	stale := fault.New(fault.Conflict, "The tapes, the collections or the drives have changed in the meantime. Load the plan again and look at it.")
	stale.Details = map[string]any{"version": version}
	return stale
}

func (w *ChoicesWrite) check(ctx context.Context, q *gen.Queries) error {
	now, err := generationFacts(ctx, q, w.drives())
	switch {
	case err != nil:
		return err
	case w.set.Version == "":
		return fault.Invalid("version", "is required. Send the version that you read.")
	case w.set.Version != now.Version:
		return ErrGenerationChanged(now.Version)
	}
	return nil
}

// Stored stores the choices before next.
func (w *ChoicesWrite) Stored(next drives.Store) drives.Store {
	return func(ctx context.Context, q *gen.Queries) error {
		tx, err := w.lib.In(ctx, q)
		if err != nil {
			return err
		}
		for _, id := range slices.Sorted(maps.Keys(w.set.Leaving)) {
			if err := tx.Leave(id, w.set.Leaving[id]); err != nil {
				return err
			}
		}
		if err := tx.PlanApplied(w.set.Generation); err != nil {
			return err
		}
		changed, err := startNow(catalog.In(ctx, q), w.set.Generation, w.set.StartNow)
		if err != nil {
			return err
		}
		w.committed = func() {
			w.lib.Publish(tx)
			w.c.publish(changed...)
		}
		return next(ctx, q)
	}
}

// Publish tells everybody what has changed. Call it after the transaction. It returns false if there
// was none, because the drive had its role already.
func (w *ChoicesWrite) Publish() bool {
	if w.committed == nil {
		return false
	}
	w.committed()
	return true
}

func startNow(tx catalog.Tx, g tape.Generation, chosen map[string]bool) (changed []string, err error) {
	rows, err := tx.Collections()
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		now, ok := chosen[row.Slug]
		start := 0
		if now {
			start = int(g)
		}
		if !ok || row.StartOn == start {
			continue
		}
		changed = append(changed, row.Slug)
		if err := tx.StartOn(row.ID, start); err != nil {
			return nil, err
		}
		if now { // somebody wants it, whatever has become of the last job
			if err := tx.DropHold(row.ID); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}

// VolumeBegan is for the transaction in which a new tape of a collection was formatted: enough has
// to wait for the volume after it, as always.
func (c *Collections) VolumeBegan(ctx context.Context, q *gen.Queries, id string) error {
	_, err := startNow(catalog.In(ctx, q), 0, map[string]bool{id: false})
	return err
}
