package library

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape that has no end of data, as after a power cut while it was written; see
// tape.EndMissing. "A tape without an end of data" in docs/product.md has the rules.
//
// That is no condition but a fact beside it, which stays for good. The tape does not count from then on, and
// Tx.move never lets it count again: not after a check, and one that is found or kept is Damaged. Only erasing
// ends it, because the cartridge becomes another tape then.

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
