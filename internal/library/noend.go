package library

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape that has no end of data, as after a power cut while it was written; see
// tape.EndMissing. "A tape without an end of data" in docs/product.md has the rules.
//
// That is no condition but a fact beside it, which stays for good. The tape does not count from then on, and
// Tx.move never lets it count again: not after a check, and one that is found or kept is Damaged. Only erasing
// ends it, because the cartridge becomes another tape then.
//
// A tape that becomes or is Damaged this way gets a problem, problem.TapeNoEnd, in the same transaction. Where
// its files are takes too long to find out there, so CountNoEnd does that afterwards, and ends the problem when
// nothing is only on the tape.

// NoEnd records that a tape has no end of data. One that counts, is on Standby or is damaged is Damaged
// afterwards, if somebody may still need something on it, and Retired otherwise. Every other one keeps its
// condition. If it is known already, nothing changes.
func (t *Tx) NoEnd(id string) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	return t.noEnd(row)
}

func (t *Tx) noEnd(row *gen.Tape) error {
	if row.NoEndAt != nil {
		return nil
	}
	row.NoEndAt = new(t.now.Unix())
	if err := t.q.SetTapeNoEnd(t.ctx, gen.SetTapeNoEndParams{NoEndAt: row.NoEndAt, ID: row.ID}); err != nil {
		return err
	}
	if is := Condition(row.Condition); is == Damaged || inUse(row) {
		counted, err := t.everCounted(row)
		switch {
		case err != nil:
			return err
		case !counted:
			return t.move(retire, row)
		case is != Damaged:
			return t.move(damage, row)
		}
		if err := t.openNoEnd(row, problem.NoEndFacts{}); err != nil {
			return err
		}
	}
	row.Version++ // whoever has decided something about the tape has not seen this
	return t.save(row)
}

// everCounted says whether something on a tape has counted, or may have: the catalog need not know all of it.
// A tape that is made in place of others has not counted before it is complete, whatever was read back, and
// neither has a copy of a full tape, as long as that one still counts and so has everything that is on the copy.
func (t *Tx) everCounted(row *gen.Tape) (bool, error) {
	if t.isUnlisted(row) {
		return true, nil
	}
	if row.Replaces != nil || row.MovedBy != nil {
		return false, nil
	}
	if row.Copy > 1 && row.PartOf == nil && row.FullAt == nil && !t.isChain(t.volume(row.VolumeID)) {
		if first := t.current(*row.VolumeID, 1); first != nil && first.FullAt != nil {
			return false, nil
		}
	}
	return catalog.In(t.ctx, t.q).WasReadBack(row.ID)
}

// FoundNoEnd records NoEnd for the tape in a drive, if it is one of the library. It returns the number of the
// tape if it has just recorded that, and "" if it was known already or the tape is none of the library. The
// tape is recognised by its volume, and its cartridge must not be another one, because a volume can be copied.
// A chip that cannot be read says nothing about that.
func (l *Library) FoundNoEnd(ctx context.Context, loaded tape.Tape) (id string, err error) {
	// Most of the time there is nothing to write.
	err = l.read(ctx, func(t *Tx) error {
		if row := t.withoutEnd(loaded); row != nil {
			id = number(row)
		}
		return nil
	})
	if err != nil || id == "" {
		return "", err
	}
	err = l.Change(ctx, func(t *Tx) error {
		row := t.withoutEnd(loaded)
		if row == nil {
			id = "" // somebody was faster
			return nil
		}
		return t.noEnd(row)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// withoutEnd returns the tape in a drive if it is one of the library and nobody has recorded yet that it has no
// end, or nil.
func (t *Tx) withoutEnd(loaded tape.Tape) *gen.Tape {
	row := t.byUUID(loaded.Volume.UUID)
	if loaded.End != tape.EndMissing || row == nil || row.NoEndAt != nil ||
		row.Cartridge != "" && loaded.Cartridge != "" && row.Cartridge != loaded.Cartridge {
		return nil
	}
	return row
}

// openNoEnd opens the problem of a damaged tape without an end of data, unless it is open.
func (t *Tx) openNoEnd(row *gen.Tape, f problem.NoEndFacts) error {
	p, err := problem.OfTape(t.ctx, t.q, problem.TapeNoEnd, number(row))
	if err != nil || p != nil {
		return err
	}
	opened, err := problem.Open(t.ctx, t.q, 0, newNoEnd(row, f), t.now)
	if err != nil {
		return err
	}
	t.openedProblems = append(t.openedProblems, opened)
	return nil
}

func (t *Tx) endNoEnd(number string) error { return t.endProblemOf(problem.TapeNoEnd, number) }

func newNoEnd(row *gen.Tape, f problem.NoEndFacts) problem.New {
	f.FoundAt = time.Unix(*row.NoEndAt, 0).UTC()
	text := number(row) + " has no end of data, because the power was gone while it was written. tapeshelf writes nothing to it any more, and its files do not count as archived."
	switch {
	case !f.Counted:
	case f.OnlyFiles == 1:
		text += " 1 file exists nowhere else."
	case f.OnlyFiles > 1:
		text += fmt.Sprintf(" %d files exist nowhere else.", f.OnlyFiles)
	}
	return problem.New{Kind: problem.TapeNoEnd, Tape: number(row), Message: text, Facts: f}
}

// CountNoEnd looks where the files of every damaged tape without an end of data are now, and stores that in the
// problem of the tape. The problem ends when nothing is only on the tape any more, and there is a new one if
// that changes, as when somebody deletes files from the NAS. Without a change, it writes nothing. It can take
// some seconds for each tape.
func (l *Library) CountNoEnd(ctx context.Context) error {
	all, err := l.Tapes(ctx)
	if err != nil {
		return err
	}
	for _, one := range all {
		if one.Condition != Damaged || one.NoEndAt == nil {
			continue
		}
		var facts problem.NoEndFacts
		changed := false
		err := l.read(ctx, func(t *Tx) (err error) {
			if facts, err = t.countNoEnd(one); err != nil {
				return err
			}
			changed, err = t.storeNoEnd(one.ID, facts, false)
			return err
		})
		if err == nil && changed { // most of the time there is nothing to write
			err = l.Change(ctx, func(t *Tx) error {
				if now, err := t.Tape(one.ID); err != nil || now.Version != one.Version {
					return err // an event says so, and then somebody counts again
				}
				_, err := t.storeNoEnd(one.ID, facts, true)
				return err
			})
		}
		if err != nil {
			return fmt.Errorf("count the files of %s: %w", one.ID, err)
		}
	}
	return nil
}

func (t *Tx) countNoEnd(of Tape) (problem.NoEndFacts, error) {
	files := catalog.In(t.ctx, t.q)
	e, err := files.Elsewhere(of.Row)
	if err != nil {
		return problem.NoEndFacts{}, err
	}
	f := problem.NoEndFacts{
		Counted: true, Files: e.Files.Files, Bytes: e.Files.Bytes, OnNASFiles: e.OnNAS.Files, OnNASBytes: e.OnNAS.Bytes, OnTapesFiles: e.OnTapes.Files, OnTapesBytes: e.OnTapes.Bytes,
		OnlyFiles: e.Nowhere.Files, OnlyBytes: e.Nowhere.Bytes, NotSeenFiles: e.NotSeen.Files, NotSeenBytes: e.NotSeen.Bytes, Unknown: notAllKnown(of, e),
	}
	if f.OnlyFiles > 0 && f.OnlyFiles <= problem.NoEndListed {
		only, err := files.VersionsNowhereElse(of.Row)
		if err != nil {
			return f, err
		}
		for _, one := range only {
			f.Only = append(f.Only, problem.FileVersion(one))
		}
	}
	return f, nil
}

// storeNoEnd says whether the problem of a tape has to begin, change or end for these numbers, and does it if
// write is set.
func (t *Tx) storeNoEnd(id string, f problem.NoEndFacts, write bool) (changed bool, err error) {
	row, err := t.tape(id)
	if err != nil {
		return false, err
	}
	if Condition(row.Condition) != Damaged || row.NoEndAt == nil {
		return false, nil
	}
	p, err := problem.OfTape(t.ctx, t.q, problem.TapeNoEnd, id)
	if err != nil {
		return false, err
	}
	needed := f.OnlyFiles > 0 || f.NotSeenFiles > 0 || f.Unknown
	next := newNoEnd(row, f)
	switch {
	case p == nil && !needed:
		return false, nil
	case p != nil && needed:
		var known problem.NoEndFacts
		if err := p.Facts(&known); err != nil {
			return false, err
		}
		if reflect.DeepEqual(known, next.Facts) {
			return false, nil
		}
	}
	if !write {
		return true, nil
	}
	if !slices.Contains(t.changedTapes, id) {
		t.changedTapes = append(t.changedTapes, id) // the pages with the numbers listen to this
	}
	switch {
	case p == nil:
		return true, t.openNoEnd(row, f)
	case !needed:
		return true, t.endNoEnd(id)
	}
	return true, problem.Update(t.ctx, t.q, p.ID, next)
}

// MountToRead mounts the tape in a drive for a job that only reads it. in is what the drive says about the tape,
// and noEnd whether the library knows that it has no end of data. Then nobody is asked for its write-protect tab,
// also if the drive cannot say that the end is missing.
//
// If the library learns it only here, it records that and mounts nothing: learned is true, and the tape does not
// count any more, so the job decides again what it reads. An error of the library is a NotRecorded.
func (l *Library) MountToRead(ctx context.Context, drive tape.Drive, in tape.Tape, noEnd bool) (v tape.Volume, learned bool, err error) {
	if in.End != tape.EndMissing {
		mode := tape.ReadOnly
		if noEnd {
			mode = tape.ReadNoEnd
		}
		if v, err = drive.Mount(ctx, mode); !errors.Is(err, tape.ErrNoEnd) {
			return v, false, err
		}
		in.End = tape.EndMissing // LTFS has found that out
	}
	id, err := l.FoundNoEnd(ctx, in)
	switch {
	case err != nil:
		return nil, false, NotRecorded{err}
	case id != "":
		return nil, true, nil
	}
	v, err = drive.Mount(ctx, tape.ReadNoEnd)
	return v, false, err
}

// NotRecorded is an error of MountToRead that says nothing about the tape or the drive.
type NotRecorded struct{ error }

func (e NotRecorded) Unwrap() error { return e.error }
