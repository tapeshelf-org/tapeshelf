package recovery

import (
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file decides whether a tape belongs to the same library as another one, or as the catalog in use.
//
// A list of files does not say to which library its tape belongs. A copy of the catalog does: it has the name
// of the library, a random one, and the UUID of every tape, which is random too. So this is evidence that two
// tapes belong together:
//
//   - Their copies have a name of the library in common.
//   - The copy on one of them knows the other one, by its UUID and its number.
//
// The names alone are not enough. A library that comes back from lists of files gets a new name, and later its
// tapes have copies with the new one, and those from before with the old one. So whoever finds out that two names
// are of the same library records that, in library_names.
//
// Nothing of this proves anything against somebody who has read one of the tapes and wants to deceive: they can
// write the same name or UUID on another tape. All that such a tape can do is to say that files are on it.

// bond says whether something belongs to a library.
type bond int

const (
	unclear bond = iota // nothing says it
	ours
	theirs
)

// has says whether the copy of the catalog on a tape knows another tape.
func (c *collected) has(o *collected) bool { return c.knows(o.Info.VolumeUUID, o.Info.Tape) }

func (c *collected) knows(uuid, number string) bool { return uuid != "" && c.Knows[uuid] == number }

// names returns every name of its library that the copy on a tape has.
func (c *collected) names() []string {
	if c.Library == "" {
		return nil
	}
	return append([]string{c.Library}, c.Names...)
}

func inCommon(a, b []string) bool {
	return slices.ContainsFunc(a, func(name string) bool { return name != "" && slices.Contains(b, name) })
}

// denies says whether the copy of the catalog on a tape would know another one if that was of the same library:
// it has another tape with that number, or the other one was written before.
func (c *collected) denies(o *collected) bool {
	if c.Knows == nil || c.has(o) {
		return false
	}
	for _, number := range c.Knows {
		if number == o.Info.Tape {
			return true
		}
	}
	return o.Info.WrittenAt.Before(c.Info.WrittenAt)
}

// bondOf compares two tapes.
func bondOf(a, b *collected) bond {
	switch {
	case inCommon(a.names(), b.names()) || a.has(b) || b.has(a):
		return ours
	case a.Library != "" && b.Library != "" || a.denies(b) || b.denies(a):
		return theirs
	}
	return unclear
}

// linked returns a tape with all others that belong to its library, also because of a third one.
func linked(all []*collected, from *collected) (found []*collected) {
	if from == nil {
		return nil
	}
	found = []*collected{from}
	for i := 0; i < len(found); i++ {
		for _, c := range all {
			if !slices.Contains(found, c) && bondOf(found[i], c) == ours {
				found = append(found, c)
			}
		}
	}
	return found
}

// belongs compares a tape with those that were read before, or with the catalog in use. Before the end of the
// setup, a tape about which nothing is known counts as one of the same library: a tape that has only its list can
// never prove it, and the catalog is not in use yet.
func (w *work) belongs(ctx context.Context, c *collected) (bond, error) {
	p, _, err := w.phase(ctx)
	if err != nil {
		return unclear, err
	}
	if p == inUse {
		return w.belongsHere(ctx, c)
	}
	w.mu.Lock()
	all, err := w.collected()
	w.mu.Unlock()
	if err != nil {
		return unclear, err
	}
	// That the tape was read before says nothing.
	all = slices.DeleteFunc(all, func(one *collected) bool { return one.Info.VolumeUUID == c.Info.VolumeUUID })
	is := unclear
	for _, one := range all {
		switch bondOf(one, c) {
		case ours:
			return ours, nil
		case theirs:
			is = theirs
		}
	}
	if is == theirs {
		return theirs, nil
	}
	if len(all) > 0 {
		w.Log.WarnContext(ctx, "nothing says whether a tape is of the same library as those that were read before", "job", w.run.ID, "tape", c.Info.Tape)
	}
	return ours, nil
}

// belongsHere is belongs for a catalog in use.
func (w *work) belongsHere(ctx context.Context, c *collected) (is bond, err error) {
	err = w.Store.ReadTx(ctx, func(q *gen.Queries) error {
		mine, err := q.GetCatalogBackup(ctx)
		if err != nil {
			return err
		}
		names, err := q.ListLibraryNames(ctx)
		if err != nil {
			return err
		}
		tapes, err := library.Tapes(ctx, q)
		if err != nil {
			return err
		}
		is = unclear
		if inCommon(append(names, mine.Owner), c.names()) {
			is = ours
		}
		for _, t := range tapes {
			if t.UUID == c.Info.VolumeUUID || c.knows(t.UUID, t.ID) {
				is = ours // and Describe compares the rest
			}
		}
		if is == ours {
			return nil
		}
		for _, t := range tapes {
			here := &collected{}
			here.Info.VolumeUUID, here.Info.Tape = t.UUID, t.ID
			if here.Info.WrittenAt = t.FormattedAt; t.WrittenAt != nil {
				here.Info.WrittenAt = *t.WrittenAt
			}
			if t.ID == c.Info.Tape || c.denies(here) {
				is = theirs
			}
		}
		if c.Library == "" { // the list of its files is all there is, and no other tape can change that. whyNot does not call it proven
			is = theirs
		}
		return nil
	})
	return is, err
}

// addNames records that the copy on a tape of this library has another name of it.
func addNames(ctx context.Context, q *gen.Queries, c *collected) error {
	for _, name := range c.names() {
		if err := q.AddLibraryName(ctx, name); err != nil {
			return err
		}
	}
	return nil
}
