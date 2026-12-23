package rebuilding

import (
	"cmp"
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file lets the new tapes of a collection take the place of the old ones, when the job that has
// written them is done. "Old tapes after the replacement" in docs/product.md has the rules.

// Replacement is what somebody has decided about the old tapes.
type Replacement struct {
	// Missing is how many files the user knows about that are on none of the new tapes, because
	// nobody had them.
	Missing int64
	// KeepNone means that no old first copy becomes another copy, although the collection wants more
	// than it has then. The other copies go on counting all the same.
	KeepNone bool
	// Left is how many files the user knows about that stay behind on damaged older copies, because the job does
	// not read those, and that nothing else has; see LeftByMove.
	Left int64
	// Unknown means that the user leaves such a tape behind although it can have files that the catalog does not
	// know. It allows nothing else.
	Unknown bool
}

// Replace lets all new tapes of the collection that a job has moved count instead of the old ones. It is
// one transaction: after a power cut all of it has happened, or nothing. It returns the new tapes and
// the old ones as they are now, by number.
//
// All new tapes of a collection take their place together, also those that an earlier job has left. So
// there is never a collection of which one half is here and the other half there.
func (k *Mover) Replace(ctx context.Context, id int64, r Replacement) (all []library.Tape, err error) {
	var committed func()
	err = k.Store.WriteTx(ctx, func(q *gen.Queries) error {
		committed, err = k.In(ctx, q, func(tx *library.Tx) error {
			all, err = replace(ctx, q, tx, id, r)
			return err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	committed()
	return all, nil
}

func replace(ctx context.Context, q *gen.Queries, tx *library.Tx, id int64, r Replacement) ([]library.Tape, error) {
	made, err := replacing(ctx, q, tx, id)
	if err != nil {
		return nil, err
	}
	old := map[string]bool{}
	missing := int64(0)
	for _, t := range made {
		missing += t.Missing
		firsts, further, err := tx.Covered(t.ID)
		if err != nil {
			return nil, err
		}
		for _, one := range slices.Concat(firsts, further) {
			old[one.ID] = true
		}
		if err := hasAll(catalog.In(ctx, q), t, slices.Concat(firsts, further)); err != nil {
			return nil, err
		}
	}
	if err := restsFrom(tx, made, old); err != nil {
		return nil, err
	}
	if missing != r.Missing {
		refused := fault.New(fault.Conflict, "%s missing on the new tapes, because nobody has them any more. Look at the list, and say that you know this number.", are(missing))
		if missing == 0 {
			refused = fault.New(fault.Conflict, "Nothing is missing on the new tapes now. Look at them again.")
		}
		refused.Details = map[string]any{"missing_files": missing}
		return nil, refused
	}
	if err := leaves(ctx, q, tx, made[0], r); err != nil {
		return nil, err
	}
	for _, t := range made {
		if err := tx.TakePlace(t.ID, !r.KeepNone); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(tx.Tapes(), func(t library.Tape) bool {
		return !old[t.ID] && !slices.ContainsFunc(made, func(one library.Tape) bool { return one.ID == t.ID })
	}), nil
}

// leaves makes sure that the user knows about everything that stays behind on damaged older copies. A move takes
// nothing from them, and this is the last moment before their volumes are on new tapes that do not have it.
func leaves(ctx context.Context, q *gen.Queries, tx *library.Tx, made library.Tape, r Replacement) error {
	left, err := leftByMove(tx, catalog.In(ctx, q), made.Collection, made.Generation)
	if err != nil {
		return err
	}
	files, on, unknown := int64(0), []string{}, []string{}
	for _, u := range left {
		if u.Files > 0 {
			files, on = files+u.Files, append(on, u.Tape.ID)
		}
		if u.Unknown {
			unknown = append(unknown, u.Tape.ID)
		}
	}
	const help = "because its job does not read an older copy that is marked as damaged. Restore what only it has first; a restore asks before it reads a damaged tape."
	var refused *fault.Error
	switch {
	case len(unknown) > 0 && !r.Unknown:
		on = unknown
		refused = fault.New(fault.Conflict, "%s can have files that the catalog does not know. The move leaves them behind, %s If you give up these files too, say so with give_up_unknown_files.", relay.Listed(on), help)
	case files == r.Left:
		return nil
	case files == 0:
		refused = fault.New(fault.Conflict, "The move leaves no file behind now that the catalog knows. Look at the tapes again.")
	default:
		refused = fault.New(fault.Conflict, "%s only on %s. The move leaves that behind, %s Or say with left_behind_files that you know this number.", are(files), relay.Listed(on), help)
	}
	refused.Details = map[string]any{"left_behind_files": files, "tapes": on}
	return refused
}

// replacing returns the new tapes that are going to take their place, or why they cannot.
func replacing(ctx context.Context, q *gen.Queries, tx *library.Tx, id int64) ([]library.Tape, error) {
	refuse := func(format string, args ...any) ([]library.Tape, error) {
		return nil, fault.New(fault.Conflict, format, args...)
	}
	kind, is, err := job.Ended(ctx, q, id)
	switch {
	case err != nil:
		return nil, err
	case kind != MoveName:
		return refuse("Job %d does not move a collection to new tapes.", id)
	case is == "":
		return refuse("Job %d has not read back everything on the new tapes yet. Until then, the old ones are the ones that count.", id)
	case is != job.Done:
		return refuse("Job %d was not done, so not everything is on new tapes. Move the collection again: the next job brings only the rest.", id)
	}
	all := tx.Tapes()
	i := slices.IndexFunc(all, func(t library.Tape) bool { return t.Condition == library.Standby && t.MovedBy == id })
	if i < 0 {
		return refuse("No tape that job %d has made waits for the place of an old one. Either it has that place already, or it was marked as damaged or destroyed.", id)
	}
	slug := all[i].Collection
	jobs, err := job.OfCollection(ctx, q, slug)
	if err != nil {
		return nil, err
	}
	if len(jobs) > 0 {
		return nil, works(jobs[0].ID)
	}
	var made []library.Tape
	for _, t := range all {
		if t.Collection == slug && t.Condition == library.Standby {
			if t.MovedBy <= 0 {
				return refuse("%s says itself that it never got everything that it was made for. Mark it as destroyed, and move the collection again.", t.ID)
			}
			made = append(made, t)
		}
	}
	// What was left out is still only on the old tapes: a new tape was marked as damaged since, or the
	// job could not move something.
	var left []string
	for _, t := range all {
		covered := slices.ContainsFunc(made, func(by library.Tape) bool {
			return cmp.Or(by.FirstVolume, by.Volume) <= cmp.Or(t.FirstVolume, t.Volume) && t.Volume <= by.Volume
		})
		// An older copy came along with its tape, unless that one is lost.
		older := slices.ContainsFunc(all, func(whole library.Tape) bool { return whole.ID == t.PartOf && whole.Condition == library.OK })
		if t.Collection == slug && t.Condition == library.OK && !older && t.WrittenAt != nil && t.Generation < made[0].Generation && !covered {
			left = append(left, t.ID)
		}
	}
	if len(left) > 0 {
		refused := fault.New(fault.Conflict, "What is on %s is on no new tape yet. Move the collection again: the next job brings only that.", relay.Listed(left))
		refused.Details = map[string]any{"tapes": left}
		return nil, refused
	}
	return made, nil
}

// hasAll makes sure that nothing is on an old tape that counts which the new one neither has, read back,
// nor is known to lack. Something can be added to an old tape after it was read, such as files that it
// was missing. A further or an older copy can have a file that the first one does not have.
func hasAll(files catalog.Tx, by library.Tape, all []library.Tape) error {
	for _, old := range all {
		if old.Condition != library.OK {
			continue
		}
		if old.Copy == 1 || old.PartOf != "" { // others go on counting beside the new tape
			if err := library.RefuseUnlisted([]library.Tape{old}, "So nobody can say that "+by.ID+" has everything."); err != nil {
				return err
			}
		}
		n, err := files.NotMoved(old.Row, by.Row)
		if err != nil {
			return err
		}
		if n > 0 {
			refused := fault.New(fault.Conflict, "%s has %s that %s does not have. Something was probably added after the tape was read. Mark %s as destroyed, and move the collection again.", old.ID, relay.Count(n, "file"), by.ID, by.ID)
			refused.Details = map[string]any{"tapes": []string{old.ID}}
			return refused
		}
	}
	return nil
}

// restsFrom makes sure that no job needs one of the tapes, also one that only reads, or one of another
// collection.
func restsFrom(tx *library.Tx, made []library.Tape, old map[string]bool) error {
	for _, t := range tx.Tapes() {
		if !old[t.ID] && !slices.ContainsFunc(made, func(one library.Tape) bool { return one.ID == t.ID }) {
			continue
		}
		if by, err := tx.JobOf(t.ID); err != nil {
			return err
		} else if by != 0 {
			return works(by)
		}
	}
	return nil
}

func works(id int64) error {
	refused := fault.New(fault.Conflict, "Job %d still works on the collection or with one of its tapes. Wait until it is done, or cancel it first.", id)
	refused.Details = map[string]any{"job": id}
	return refused
}
