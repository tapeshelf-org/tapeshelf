package library

import (
	"cmp"
	"errors"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file decides what the tapes of the same volumes are when the catalog has learned about one of them
// from the tape itself. "Recovering the catalog" in docs/product.md has the rules.
//
// Tapes say which volumes and which copy they are, but not what has become of them since. Somebody may
// read them in any order, and some never. So settleDescribed asks only what the tapes and their files say,
// and never which one the catalog had first: the same tapes always give the same library.
//
//   - A tape gives way only to one that has everything that the catalog knows on it. So what is on a tape
//     that was read is always on one that counts. A list of files that is damaged, or files that the new
//     tape never got, keep an old tape.
//   - A tape that can have files of which the catalog does not know never gives way, because nobody can say
//     that another one has them: its list is damaged, or it was not read. Those are in recovery_tapes. It
//     becomes an older copy, and if it is lost or damaged, it stays that.
//   - A first copy gives way to any tape with more volumes, and each copy to a newer one of the same
//     volumes with the same number.
//   - What cannot give way is an older copy of the tape that has its place, see older.go. A first copy keeps
//     its number then, so that a tape that is read later still finds out what it was.
//   - Copies 2 and 3 go on counting.
//   - A tape without an end of data never counts, so nothing gives way to it. It gives way to one that has
//     everything that is on it, and otherwise it stays damaged, as an older copy if another tape has its place.
//
// A chain of snapshots is not here, also one on several tapes: each of them has its own volume, no tape has
// several volumes of it, and none is ever made again.

// newer says whether a tape was written after another one, by what both say: the last time that each
// was written, and then when each was formatted. A tape of a move was formatted after the old tapes
// were written the last time, and so is one that was made from it, so this is the order of the moves.
// The numbers decide if both are the same.
func newer(a, b *gen.Tape) bool {
	at := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	return cmp.Or(cmp.Compare(at(a.WrittenAt), at(b.WrittenAt)), cmp.Compare(at(a.FormattedAt), at(b.FormattedAt)),
		cmp.Compare(a.Number, b.Number), cmp.Compare(a.Prefix, b.Prefix)) > 0
}

// byAge is for sorting: the older tape comes first.
func byAge(a, b *gen.Tape) int {
	switch {
	case newer(a, b):
		return 1
	case newer(b, a):
		return -1
	}
	return 0
}

// contains says whether a tape has every volume of another one. wider says that it has more. Volumes
// are never divided among tapes, so two tapes never have only some volumes in common.
func (t *Tx) contains(by, row *gen.Tape) (contains, wider bool) {
	if by.VolumeUuid == nil || row.VolumeUuid == nil || by.VolumeID == nil || row.VolumeID == nil || t.volume(by.VolumeID).CollectionID != t.volume(row.VolumeID).CollectionID {
		return false, false
	}
	from, to := t.span(by)
	first, last := t.span(row)
	return from <= first && last <= to, from <= first && last <= to && to-from > last-first
}

// hasAll says whether a tape has everything that the catalog knows on another one, and was read back. That
// somebody knows what it lacks is not enough: the file is only on the other one then.
func (t *Tx) hasAll(by, row *gen.Tape) (bool, error) {
	files := catalog.In(t.ctx, t.q)
	if n, err := files.NotMoved(row.ID, by.ID); err != nil || n > 0 {
		return false, err
	}
	n, err := files.OnlyThere(row.ID, by.ID)
	return n == 0, err
}

// counted says whether a tape counts, once a new one has every file that belongs to it.
func counted(row *gen.Tape) bool { return Condition(row.Condition) == OK && row.Replaces == nil }

// settleDescribed decides what a tape is that was just described, and every other one of its volumes.
// In the database, the tape has no place yet; see Describe.
func (t *Tx) settleDescribed(row *gen.Tape) error {
	if Condition(row.Condition) == Standby {
		// The files are on both for a moment, so none of them begins to wait. The job that would have
		// asked before it takes the place of others is gone with the catalog.
		if err := catalog.In(t.ctx, t.q).SetReadable(row.ID, true); err != nil {
			return err
		}
	}
	if !damagedNoEnd(row) {
		row.Condition = string(OK)
	}
	row.Replaces = nil
	if err := t.loadUnlisted(); err != nil { // the recovery has just changed it
		return err
	}
	var all []*gen.Tape
	for _, one := range t.tapes {
		if in, _ := t.contains(row, one); in && Condition(one.Condition) != Standby && one.Replaces == nil {
			all = append(all, one)
		}
	}
	// What a tape is depends only on those before it: the ones with more volumes, then the first copies, then
	// the newer ones.
	slices.SortFunc(all, func(a, b *gen.Tape) int {
		width := func(row *gen.Tape) int64 { first, last := t.span(row); return last - first }
		return cmp.Or(cmp.Compare(width(b), width(a)), cmp.Compare(a.Copy, b.Copy), byAge(b, a))
	})
	for _, one := range all {
		if err := t.settleOne(one, row); err != nil {
			return err
		}
	}
	// Only now nobody else has its place in the database.
	if row.MovedBy != nil {
		if row.MovedBy = nil; Condition(row.Condition) == OK {
			row.Version++
		}
		if err := t.q.SetTapeInPlace(t.ctx, gen.SetTapeInPlaceParams{ID: row.ID}); err != nil {
			return err
		}
	}
	return t.save(row)
}

// settleOne decides what one tape is, after described was described.
func (t *Tx) settleOne(row, described *gen.Tape) error {
	var takers []*gen.Tape // that can take its place, the best first
	for _, by := range t.tapes {
		in, wider := t.contains(by, row)
		switch {
		case !in || by == row || !counted(by) && Condition(by.Condition) != Replaced:
		case wider && (row.Copy == 1 || row.FullAt == nil || Condition(row.Condition) != OK),
			!wider && by.Copy == row.Copy && (newer(by, row) || !slices.Contains([]Condition{OK, Replaced}, Condition(row.Condition))):
			takers = append(takers, by)
		}
	}
	// The note on an old tape names the one that has really taken its place, if that was read: the first copy
	// that was written next.
	slices.SortFunc(takers, func(a, b *gen.Tape) int {
		return cmp.Or(cmp.Compare(min(a.Copy, 2), min(b.Copy, 2)), byAge(a, b), cmp.Compare(a.Copy, b.Copy))
	})
	switch is := Condition(row.Condition); {
	case t.isUnlisted(row) && slices.Contains([]Condition{OK, Lost, Damaged}, is):
		return t.settleOlder(row)
	case is == OK, damagedNoEnd(row): // what only a damaged tape has can still come back
		var by *gen.Tape
		held := false
		for _, one := range takers {
			if held && by != nil {
				break
			}
			has, err := t.hasAll(one, row)
			if err != nil {
				return err
			}
			if has && by == nil {
				by = one
			}
			held = held || has && counted(one)
		}
		if held {
			return t.gaveWay(row, by)
		}
		return t.settleOlder(row)
	case is == Replaced:
		// The catalog may know another one only because this was not read then.
		i, now := slices.Index(takers, described), slices.IndexFunc(takers, func(by *gen.Tape) bool { return row.ReplacedBy != nil && by.ID == *row.ReplacedBy })
		if i < 0 || now < 0 || now <= i {
			return nil
		}
		if has, err := t.hasAll(described, row); err != nil || !has {
			return err
		}
		return t.gaveWay(row, described)
	case slices.Contains([]Condition{Lost, Damaged, Destroyed}, is):
		// It counts for nothing already, and somebody can still keep it if it is found.
		if i := slices.IndexFunc(takers, counted); i >= 0 && row.ReplacedBy == nil {
			return t.gaveWay(row, takers[i])
		}
	}
	return nil
}

// gaveWay records that another tape has the place of one. Nobody knows which files it had then.
func (t *Tx) gaveWay(row, by *gen.Tape) error {
	before := Condition(row.Condition)
	row.ReplacedBy, row.PartOf, row.PartAt = &by.ID, nil, nil
	switch before {
	case Destroyed:
		return t.save(row)
	case Replaced:
		row.Version++
		return errors.Join(t.save(row), t.newMark(row))
	case Damaged:
		if err := t.suspect(row); err != nil { // see giveWay
			return err
		}
	}
	return errors.Join(t.move(replace, row), t.newMark(row))
}

// settleOlder decides whether a tape is an older copy of another one, when that one has not taken its place.
// The tape counts, or it is lost or damaged and nobody knows everything that is on it. An older copy after a
// recovery is never a whole one: nobody knows what was added to the other tape since.
func (t *Tx) settleOlder(row *gen.Tape) error {
	var main *gen.Tape
	better := func(by *gen.Tape) bool {
		return main == nil || cmp.Or(cmp.Compare(by.Copy, main.Copy), byAge(main, by)) < 0
	}
	whole := true
	for _, by := range t.tapes {
		in, wider := t.contains(by, row)
		if !in || by == row || !counted(by) || by.PartOf != nil {
			continue
		}
		sameCopy := !wider && by.Copy == row.Copy && (newer(by, row) || Condition(row.Condition) != OK)
		whole = whole && !wider && !sameCopy
		if (by.Copy == 1 && (row.Copy > 1 || wider || sameCopy) || by.Copy > 1 && row.Copy > 1 && (wider || sameCopy)) && better(by) {
			main = by
		}
	}
	if main == nil || row.PartOf != nil && *row.PartOf == main.ID && row.FullAt != nil {
		return nil
	}
	if whole && row.FullAt != nil {
		// Both have the same volumes. It is no copy of the other one if it lacks something and will never get it.
		whole = main.FullAt != nil
		if whole && t.lacks[row.ID] == 0 {
			var err error
			if whole, err = t.hasAll(row, main); err != nil {
				return err
			}
		}
	}
	if whole && row.PartOf == nil {
		return nil
	}
	if row.PartOf, row.PartAt = &main.ID, nil; whole {
		row.PartOf = nil
	} else if row.FullAt == nil {
		row.FullAt = cmp.Or(row.WrittenAt, new(t.now.Unix())) // it gets no more files
	}
	row.Version++
	return t.save(row)
}
