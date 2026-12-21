package library

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file is about the old tapes of a collection that has moved to new ones. "Old tapes after the
// replacement" in docs/product.md has the rules.
//
// An old tape can go on counting as an older copy: part_of names the tape that has everything that it
// has, and maybe more, such as other volumes or files that were added later. So it is no copy of a
// volume like the others. It keeps its volume, its name and its place, it gets no more files, and
// current, making and missing do not see it, because nobody makes such a tape again. Older copies
// that have everything together are as good as one more copy of the new tape, until that gets
// more files; see olderSets.

// older returns the tapes that count and have a part of what a tape has.
func (t *Tx) older(of *gen.Tape) (all []*gen.Tape) {
	for _, row := range t.tapes {
		if row.PartOf != nil && *row.PartOf == of.ID && Condition(row.Condition) == OK {
			all = append(all, row)
		}
	}
	return all
}

// span returns the first and the last volume on a tape.
func (t *Tx) span(row *gen.Tape) (first, last int64) {
	last = t.volume(row.VolumeID).Number
	if row.FirstVolume != nil {
		return *row.FirstVolume, last
	}
	return last, last
}

func (t *Tx) has(row *gen.Tape, volume int64) bool {
	first, last := t.span(row)
	return first <= volume && volume <= last
}

// reliable says whether a tape is a copy on which somebody can rely. Call prepare first.
func (t *Tx) reliable(row *gen.Tape) bool {
	return t.complete(row) && row.FullAt != nil && row.SuspectAt == nil && t.lacks[row.ID] == 0
}

// same says whether nothing was added to a tape since an older one had the same files.
func same(older, newer *gen.Tape) bool {
	return older.PartAt != nil && newer.WrittenAt != nil && *older.PartAt == *newer.WrittenAt
}

// olderSets returns how many whole copies of a tape its older copies make together. It is 0 as soon
// as files were added to the tape that none of them has. Call prepare first.
func (t *Tx) olderSets(of *gen.Tape) int {
	var good []*gen.Tape
	for _, row := range t.older(of) {
		if same(row, of) && t.reliable(row) {
			good = append(good, row)
		}
	}
	sets := len(good)
	first, last := t.span(of)
	for n := first; n <= last; n++ {
		having := 0
		for _, row := range good {
			if t.has(row, n) {
				having++
			}
		}
		sets = min(sets, having)
	}
	return sets
}

// equal says whether two tapes are for the same volumes.
func equal(a, b *gen.Tape) bool {
	return *a.VolumeID == *b.VolumeID && (a.FirstVolume == nil) == (b.FirstVolume == nil) && (a.FirstVolume == nil || *a.FirstVolume == *b.FirstVolume)
}

// covered returns the tapes with volumes that another tape has too, and that were not replaced: the
// first copies, whose place it takes, and the further and older ones.
func (t *Tx) covered(by *gen.Tape) (firsts, further []*gen.Tape) {
	from, to := t.span(by)
	for _, row := range t.tapes {
		if row == by || row.VolumeUuid == nil || row.VolumeID == nil || row.ReplacedBy != nil || equal(row, by) && row.Copy != by.Copy && by.Copy != 1 ||
			!slices.Contains([]Condition{OK, Lost, Damaged, Destroyed}, Condition(row.Condition)) {
			continue
		}
		switch v := t.volume(row.VolumeID); {
		case v.CollectionID != t.volume(by.VolumeID).CollectionID || v.Number < from || v.Number > to:
		case row.Copy == 1:
			firsts = append(firsts, row)
		default:
			further = append(further, row)
		}
	}
	return firsts, further
}

// coveredBy returns the tape with several volumes that has taken the place of a tape, or nil. It is
// for a tape that the catalog learns of only after that one. A tape with several volumes itself can
// only have given way to a first copy that was written after it: that of a later move.
func (t *Tx) coveredBy(row *gen.Tape) (found *gen.Tape) {
	v := t.volume(row.VolumeID)
	for _, by := range t.tapes {
		if by.FirstVolume != nil && by.VolumeUuid != nil && by != row && Condition(by.Condition) == OK && by.PartOf == nil &&
			(row.FirstVolume == nil || row.Copy == 1 && by.Copy == 1 && newer(by, row)) &&
			t.volume(by.VolumeID).CollectionID == v.CollectionID && t.has(by, v.Number) && (found == nil || by.Copy < found.Copy) {
			found = by
		}
	}
	return found
}

// newer says whether a tape was written after another one, by what both say: the last time that each
// was written, and then when each was formatted. A tape of a move was formatted after the old tapes
// were written the last time, and so is one that was made from it, so this is the order of the moves.
func newer(a, b *gen.Tape) bool {
	at := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	return cmp.Or(cmp.Compare(at(a.WrittenAt), at(b.WrittenAt)), cmp.Compare(at(a.FormattedAt), at(b.FormattedAt))) > 0
}

// copyNumber returns the first number from 2 on that no tape has that is a copy of the same volume,
// or was one and could be again. It is 0 if there is none.
func (t *Tx) copyNumber(row *gen.Tape) int64 {
	for n := int64(2); n <= MaxCopies; n++ {
		if t.current(*row.VolumeID, n) == nil && t.making(*row.VolumeID, n) == nil && t.missing(*row.VolumeID, n) == nil &&
			!slices.ContainsFunc(t.tapes, func(other *gen.Tape) bool {
				return other != row && other.PartOf != nil && isCopy(other, *row.VolumeID, n) && exists(other)
			}) {
			return n
		}
	}
	return 0
}

// follow lets the older copies of a tape be those of the one that has taken its place.
func (t *Tx) follow(old, by *gen.Tape) error {
	for _, row := range t.tapes {
		if row.PartOf == nil || *row.PartOf != old.ID || row == by {
			continue
		}
		known := same(row, old) && !t.recovering
		if row.PartOf, row.PartAt = &by.ID, nil; known {
			row.PartAt = by.WrittenAt
		}
		if err := t.save(row); err != nil {
			return err
		}
	}
	return nil
}

// settle decides what becomes of the old tapes when another one has taken the place of the first
// copies. The further copies go on counting, so nothing is ever less safe than before. With keep, a
// first copy does too, if the collection wants more copies of its volume than there are. All others
// are Replaced. complete are the tapes that had everything.
func (t *Tx) settle(by *gen.Tape, firsts, further []*gen.Tape, complete map[int64]bool, keep bool) error {
	for _, row := range further {
		counts := Condition(row.Condition) == OK
		switch {
		case row.PartOf == nil && equal(row, by) && (!counts || complete[row.ID] && by.FullAt != nil):
			continue // what it was for the old tape, it is for the new one
		case !counts || !complete[row.ID]:
			if err := t.giveWay(row, by); err != nil {
				return err
			}
			continue
		}
		// One that was an older copy already may lack what was added since.
		before := t.row(row.PartOf)
		if err := t.setOlder(row, by, row.FullAt != nil && (before == nil || same(row, before))); err != nil {
			return err
		}
	}
	for _, row := range firsts {
		if n := t.copyNumber(row); keep && n != 0 && complete[row.ID] && row.SuspectAt == nil && t.lacks[row.ID] == 0 && t.wants(row, by, further) {
			row.Copy = n
			if err := errors.Join(t.Fill(number(row)), t.setOlder(row, by, true), t.newMark(row)); err != nil {
				return err
			}
		} else if err := t.giveWay(row, by); err != nil {
			return err
		}
	}
	return nil
}

// Fate is what becomes of an old tape when a tape on Standby takes its place.
type Fate struct {
	Tape Tape // as it is then
	// Copy is the copy that it is afterwards, or 0 if it does not count then.
	Copy int
}

// Fates says what TakePlace would do with the old tapes of tapes on Standby, one after the other in
// this order, with the same keep. It changes nothing: it does what TakePlace does, looks, and rolls it
// back, because each old tape changes what the next one becomes. The first copies of each new tape come
// first, in the order of their volumes. A tape that is not on Standby has none.
func (l *Library) Fates(ctx context.Context, keep bool, ids ...string) (all []Fate, err error) {
	err = l.store.WriteTx(ctx, func(q *gen.Queries) error {
		t, err := l.In(ctx, q)
		if err != nil {
			return err
		}
		for _, id := range ids {
			some, err := t.fates(id, keep)
			if err != nil {
				return err
			}
			all = append(all, some...)
		}
		return errOnlyLooking
	})
	if errors.Is(err, errOnlyLooking) {
		err = nil
	}
	return all, err
}

var errOnlyLooking = errors.New("only looking: roll back")

// fates changes the transaction as TakePlace does; see Fates.
func (t *Tx) fates(id string, keep bool) ([]Fate, error) {
	by, err := t.tape(id)
	if err != nil {
		return nil, err
	}
	if Condition(by.Condition) != Standby {
		return nil, nil
	}
	if err := t.prepare(); err != nil {
		return nil, err
	}
	firsts, further := t.covered(by)
	if err := t.TakePlace(id, keep); err != nil {
		return nil, err
	}
	var all []Fate
	for _, row := range slices.Concat(firsts, further) {
		one := Fate{Tape: t.view(row)}
		if Condition(row.Condition) == OK {
			one.Copy = int(row.Copy)
		}
		all = append(all, one)
	}
	slices.SortStableFunc(all[:len(firsts)], func(a, b Fate) int { return a.Tape.Volume - b.Tape.Volume })
	return all, nil
}

// giveWay replaces an old tape by another one. A damaged one stays Suspect, because nothing else says
// later that nobody should write to it or rely on it.
func (t *Tx) giveWay(row, by *gen.Tape) error {
	if Condition(row.Condition) == Damaged {
		if err := t.suspect(row); err != nil {
			return err
		}
	}
	if err := t.Replace(number(row), number(by)); err != nil || Condition(row.Condition) == Destroyed {
		return err
	}
	return t.newMark(row)
}

// setOlder makes a tape an older copy of another one, or an ordinary copy if both have the same
// volumes and get no more files. known says that it has every file that the other one has of them.
func (t *Tx) setOlder(row, by *gen.Tape, known bool) error {
	row.Replaces, row.ReplacedBy, row.PartOf, row.PartAt = nil, nil, nil, nil
	if !equal(row, by) || by.FullAt == nil || !known {
		row.PartOf = &by.ID
		if known && !t.recovering {
			row.PartAt = by.WrittenAt
		}
	}
	row.Version++
	return t.save(row)
}

// wants says whether a collection wants more copies of something on an old first copy than it has
// with the new tape and the further copies.
func (t *Tx) wants(row, by *gen.Tape, further []*gen.Tape) bool {
	i := slices.IndexFunc(t.collections, func(c collection) bool { return c.ID == t.volume(row.VolumeID).CollectionID })
	first, last := t.span(row)
	for n := first; i >= 0 && n <= last; n++ {
		have := int64(1) // the new tape
		for _, other := range further {
			if t.has(other, n) && t.reliable(other) {
				have++
			}
		}
		if have < t.collections[i].Copies {
			return true
		}
	}
	return false
}

// Disposition is what somebody decides about an old tape after another one has taken its place.
type Disposition string

const (
	Keep    Disposition = "keep"    // it goes on counting, or does again
	Later   Disposition = "later"   // nobody inserts it only for its note
	Discard Disposition = "discard" // nobody needs it any more
)

// Decide does what somebody has decided about an old tape. Nothing is erased. stay is that of the tape
// if it is in a drive now, or "". nowhere is for Discard.
func (l *Library) Decide(ctx context.Context, id string, d Disposition, stay string, nowhere, version int64) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) {
		switch d {
		case Keep:
			if row, err := t.old(id, version); err != nil || Condition(row.Condition) == OK {
				if err != nil {
					return Tape{}, err
				}
				return t.view(row), nil // it counts
			}
			return t.KeepReplaced(id, version)
		case Later:
			return t.MarkLater(id, stay, version)
		case Discard:
			return t.Discard(id, Discarded{Version: version, Nowhere: nowhere})
		}
		return Tape{}, fault.Invalid("disposition", "must be keep, later or discard.")
	})
}

// Discarded is what Discard needs to know from the user.
type Discarded struct {
	Version int64 // of the tape, as for MarkAs
	// Nowhere is how many files the user knows about that exist on no other tape that counts and not
	// on the NAS.
	Nowhere int64
}

// Discard says that nobody needs an old tape any more, so that its cartridge can be used again. It
// erases nothing. Only a tape in whose place there is another one can be given up in this way.
func (t *Tx) Discard(id string, d Discarded) (Tape, error) {
	row, err := t.old(id, d.Version)
	if err != nil {
		return Tape{}, err
	}
	if use := t.facts.inUse[id]; use.Job != 0 {
		refused := fault.New(fault.Conflict, "%s is needed by job #%d. Cancel the job first, or wait until it is done.", id, use.Job)
		refused.Details = map[string]any{"job": use.Job}
		return Tape{}, refused
	}
	e, err := catalog.In(t.ctx, t.q).Elsewhere(row.ID)
	if err != nil {
		return Tape{}, err
	}
	if n := e.Nowhere.Files; n != d.Nowhere {
		refused := fault.New(fault.Conflict, "Files on %s that are neither on the NAS nor on another tape that counts: %d. Keep the tape, or say that you know this number.", id, n)
		if n == 0 {
			refused = fault.New(fault.Conflict, "Every file on %s is on the NAS or on another tape that counts now. Look at the tape again.", id)
		}
		refused.Details = map[string]any{"missing_files": n}
		return Tape{}, refused
	}
	if row.PartOf != nil {
		row.ReplacedBy, row.PartOf = row.PartOf, nil
	}
	if err := t.move(retire, row); err != nil {
		return Tape{}, err
	}
	if err := t.newMark(row); err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}

// old returns the row of a tape in whose place there is another one now.
func (t *Tx) old(id string, version int64) (*gen.Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return nil, err
	}
	if version != 0 {
		if err := fault.CheckVersion(row.Version, version); err != nil {
			return nil, err
		}
	}
	if _, marked := t.marks[row.ID]; !marked && Condition(row.Condition) != Replaced && (Condition(row.Condition) != OK || row.PartOf == nil) {
		refused := fault.New(fault.Conflict, "No other tape has taken the place of %s, so it cannot be retired.", id)
		refused.Details = map[string]any{"state": string(t.state(row))}
		return nil, refused
	}
	return row, t.prepare()
}

// MarkLater says that nobody wants to insert an old tape only for its note. It gets the note when it
// is in a drive the next time anyway. stay is that of the tape if it is in one now, or "".
func (t *Tx) MarkLater(id, stay string, version int64) (Tape, error) {
	row, err := t.old(id, version)
	if err != nil {
		return Tape{}, err
	}
	if m, ok := t.marks[row.ID]; ok && MarkState(m.State) != MarkWaiting {
		return t.view(row), nil // it has the note, or gets it right now
	}
	if err := t.setMark(row, MarkLater, "", stay); err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}
