package rebuilding

import (
	"cmp"
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// This file is for the pages before a job. A job does not ask for a tape because of a file that the last
// check could not read there; see lacks. If nothing else has that file, somebody has to know it before the
// job, because a check of that tape often reads it after all.

// Unread is a tape for which a job would not ask because of some files, although nothing else has them.
type Unread struct {
	Tape  library.Tape
	Files int64
	Job   int64 // the unfinished job that needs the tape, or 0
	// Without is the tape that a rebuild is about if it is not gone, or "". It may still have the files.
	Without string
	// Unknown means that the tape can have files that the catalog does not know. Only LeftByMove sets it.
	Unknown bool
}

// unreadable is what a search for such files needs.
type unreadable struct {
	tx      *library.Tx
	files   catalog.Tx
	all     []library.Tape
	sources []int64 // the tapes from which a job would read, by their numbers in the table
	bad     []int64 // those of them with a file that the last check could not read
}

// unreadable returns nil if there is nothing to look for, which is so nearly always. Without a tape, that one
// is no source.
func (k *Kind) unreadable(ctx context.Context, q *gen.Queries, without string) (*unreadable, error) {
	u := &unreadable{files: catalog.In(ctx, q)}
	bad, err := u.files.TapesWithUnreadable()
	if err != nil || len(bad) == 0 {
		return nil, err
	}
	if u.tx, err = k.Library.In(ctx, q); err != nil {
		return nil, err
	}
	u.all = u.tx.Tapes()
	here := k.Drives.List()
	for _, t := range u.all {
		if t.ID == without || t.Condition != library.OK && t.Condition != library.Damaged || drives.NoneReads(here, t.Generation) {
			continue
		}
		u.sources = append(u.sources, t.Row)
		if slices.Contains(bad, t.Row) {
			u.bad = append(u.bad, t.Row)
		}
	}
	if len(u.bad) == 0 {
		return nil, nil
	}
	return u, nil
}

// named returns the tapes behind counts, by number.
func (u *unreadable) named(counts map[int64]int64) (all []Unread, err error) {
	for _, t := range u.all {
		if files := counts[t.Row]; files > 0 {
			job, err := u.tx.JobOf(t.ID)
			if err != nil {
				return nil, err
			}
			all = append(all, Unread{Tape: t, Files: files, Job: job})
		}
	}
	slices.SortFunc(all, func(a, b Unread) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
	return all, nil
}

// UnreadForRebuild returns the tapes for which a rebuild of a tape would not ask because of some of its files,
// although nothing else has them. With gone, it is as if the tape were lost already. An older copy is not
// rebuilt, so for one it returns the tape itself, with what is left only there. An unknown tape is a
// fault.NotFound.
func (k *Kind) UnreadForRebuild(ctx context.Context, number string, gone bool) (all []Unread, err error) {
	without := ""
	if gone {
		without = number
	}
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		u, err := k.unreadable(ctx, q, without)
		if u == nil || err != nil {
			return err
		}
		t, err := u.tx.Tape(number)
		if err != nil {
			return err
		}
		collections, err := u.files.Collections()
		if err != nil {
			return err
		}
		if t.UUID == "" || t.WrittenAt == nil || t.Replaces != "" || t.ReplacedBy != "" || t.Condition == library.Standby || t.Condition == library.Replaced || t.Condition == library.Retired ||
			collection.Kind(relay.CollectionOf(collections, t).Kind) == collection.Snapshot {
			return nil // nobody rebuilds it
		}
		w := catalog.Wanted{On: []int64{t.Row}, Sources: u.sources}
		if t.PartOf != "" {
			if gone || !slices.Contains(u.bad, t.Row) {
				return nil
			}
			w.Unread = []int64{t.Row}
		} else {
			v, err := u.tx.VolumeOf(t)
			if err != nil {
				return err
			}
			if inItsPlace(v, t) != nil {
				return nil
			}
			w.Unread = slices.DeleteFunc(u.bad, func(row int64) bool { return row == t.Row }) // the job reads all of it
			if t.Condition != library.OK || t.Suspect {
				w.Partly = t.Row // nobody knows what it still has where no check has read it since
			}
		}
		counts, err := u.files.LeftUnreadable(w)
		if err != nil {
			return err
		}
		all, err = u.named(counts)
		if t.PartOf == "" && (t.Condition == library.Damaged || t.Condition == library.OK && (gone || t.Suspect)) {
			for i := range all {
				all[i].Without = t.ID
			}
		}
		return err
	})
	return all, err
}

// LeftByMove returns the damaged older copies beside the tapes from which a collection moves to a generation, or
// beside the new tapes that wait. The job reads only those that count, and nothing else brings the files of such a
// tape to a new one. Files are those that only this tape has; there can also be none, if the catalog may not know
// all of them. Replace asks about the same tapes.
func (k *Mover) LeftByMove(ctx context.Context, slug string, to tape.Generation) (left []Unread, err error) {
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		tx, err := k.Library.In(ctx, q)
		if err != nil {
			return err
		}
		left, err = leftByMove(tx, catalog.In(ctx, q), slug, to)
		return err
	})
	return left, err
}

func leftByMove(tx *library.Tx, files catalog.Tx, slug string, to tape.Generation) (left []Unread, err error) {
	all, waiting := tx.Tapes(), tx.Standby(slug)
	var made []int64
	for _, t := range waiting {
		made = append(made, t.Row)
	}
	// An old tape can be lost after the job has read it. Then only the new one has its volumes and its files.
	for _, from := range slices.Concat(library.Sources(all, slug, to), waiting) {
		for _, t := range library.LeftAt(all, from) {
			if slices.ContainsFunc(left, func(u Unread) bool { return u.Tape.ID == t.ID }) {
				continue
			}
			e, err := files.Elsewhere(t.Row)
			if err != nil {
				return nil, err
			}
			only := e.Nowhere.Files
			if only > 0 && len(made) > 0 {
				if only, err = files.NowhereBut(t.Row, made); err != nil {
					return nil, err
				}
			}
			unknown := library.GivingUp{Tape: t, Elsewhere: e}.Unknown()
			if only == 0 && !unknown {
				continue
			}
			job, err := tx.JobOf(t.ID)
			if err != nil {
				return nil, err
			}
			left = append(left, Unread{Tape: t, Files: only, Job: job, Unknown: unknown})
		}
	}
	slices.SortFunc(left, func(a, b Unread) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
	return left, nil
}

// UnreadForMove returns the tapes for which a move of a collection to a generation would not ask because of some
// files, although nothing else has them. A plan can be for a drive that gets no jobs yet. The job reads the tapes from which it moves as a whole, so none of them is
// there.
func (k *Mover) UnreadForMove(ctx context.Context, slug string, to tape.Generation) (all []Unread, err error) {
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		u, err := k.unreadable(ctx, q, "")
		if u == nil || err != nil {
			return err
		}
		collections, err := u.files.Collections()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(collections, func(c catalog.Collection) bool { return c.Slug == slug })
		if i < 0 || collection.Kind(collections[i].Kind) == collection.Snapshot {
			return nil
		}
		old, _, err := oldTapes(u.tx, slug)
		if err != nil {
			return err
		}
		from := library.Sources(old, slug, to)
		unread := slices.DeleteFunc(u.bad, func(row int64) bool {
			return slices.ContainsFunc(from, func(t library.Tape) bool { return t.Row == row })
		})
		counts := map[int64]int64{}
		for _, t := range from {
			w := catalog.Wanted{On: []int64{t.Row}, Unread: unread, Sources: u.sources}
			for _, one := range library.Beside(u.all, t) {
				w.Beside = append(w.Beside, one.Row)
			}
			some, err := u.files.LeftUnreadable(w)
			if err != nil {
				return err
			}
			for row, files := range some {
				counts[row] += files
			}
		}
		all, err = u.named(counts)
		return err
	})
	return all, err
}
