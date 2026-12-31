package library

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Cartridge is what the library knows about a tape that is in a drive, before somebody may
// erase it.
type Cartridge struct {
	// Tape is the last one that was on the cartridge, or nil if the library has never had
	// one there.
	Tape *Tape
	// Keep says in a sentence why the cartridge must not be erased. It is "" if the library
	// does not count on it.
	Keep string
	// Loss is empty if Keep is set.
	Loss
}

// Loss is what may be gone for good when a tape is erased, as far as anybody knows. Whoever asks the user says
// all of it.
type Loss struct {
	// Nowhere are the files that exist nowhere else.
	Nowhere catalog.Amount
	// NotSeen are those that count as on the NAS, although no scan has seen them there since the catalog came
	// back from the tapes.
	NotSeen catalog.Amount
	// Unknown means that the tape can have files that the catalog does not know; see GivingUp.Unknown.
	Unknown bool
}

// MoreThan says whether something in l is not in what somebody was told.
func (l Loss) MoreThan(told Loss) bool {
	return l.Nowhere.Files > told.Nowhere.Files || l.NotSeen.Files > told.NotSeen.Files || l.Unknown && !told.Unknown
}

// ErrMoreLost means that more would be lost with a tape than the user was told.
var ErrMoreLost = errors.New("more would be lost with the tape than the question has said")

// Cartridge returns what is known about the tape in a drive.
func (l *Library) Cartridge(ctx context.Context, loaded tape.Tape) (Cartridge, error) {
	return query(ctx, l, func(t *Tx) (Cartridge, error) {
		c := t.Cartridge(loaded)
		if c.Tape == nil || c.Keep != "" {
			return c, nil
		}
		var err error
		c.Loss, err = t.loss(*c.Tape)
		return c, err
	})
}

func (t *Tx) loss(of Tape) (Loss, error) {
	e, err := catalog.In(t.ctx, t.q).Elsewhere(of.Row)
	return Loss{Nowhere: e.Nowhere, NotSeen: e.NotSeen, Unknown: notAllKnown(of, e)}, err
}

// Cartridge is the method of Library in this transaction, without the Loss.
//
// A tape is found by its cartridge and by the UUID of its volume, and one of them is
// enough: a chip can be exchanged, and a volume can be copied. Whatever counts, counts on
// both. Only a tape that the user has marked as destroyed or retired may go. A lost or
// damaged one may still have the only copy of a file, and a replaced one can become a copy
// again; see Keep.
func (t *Tx) Cartridge(loaded tape.Tape) Cartridge {
	var c Cartridge
	for _, row := range t.known(loaded) {
		if c.Keep = whyKeep(row); c.Keep != "" {
			c.Tape = new(t.view(row))
			return c
		}
		c.Tape = new(t.view(row)) // the last one wins
	}
	return c
}

func (t *Tx) known(loaded tape.Tape) (rows []*gen.Tape) {
	for _, row := range t.tapes {
		if row.VolumeUuid != nil && (loaded.Cartridge != "" && row.Cartridge == loaded.Cartridge ||
			loaded.Volume.UUID != "" && *row.VolumeUuid == loaded.Volume.UUID) {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b *gen.Tape) int { return cmp.Compare(a.ID, b.ID) })
	return rows
}

// whyKeep says why a tape must not be erased, or "".
func whyKeep(row *gen.Tape) string {
	number := number(row)
	switch Condition(row.Condition) {
	case Destroyed, Retired:
		return ""
	case Lost:
		return "This is " + number + ", which is marked as lost. Mark it as found on its page."
	case Damaged:
		return "This is " + number + ", which is marked as damaged. Some of its files may still be readable. If nobody needs it any more, mark it as destroyed first."
	case Standby:
		return "This is " + number + ", to which a collection moves. If nobody needs it any more, mark it as destroyed first."
	case Replaced:
		return "This is " + number + ". Another tape has taken its place, but it still has its files. If nobody needs it any more, say so on the page Tapes first, and insert it again."
	}
	return "This is " + number + ", and the catalog counts on it."
}

// Erase notes that the tape in a drive is going to be erased, as the user has confirmed.
// Commit it before the drive begins. It is refused if the library counts on the tape. told is
// what the question has said. If more would be lost now, the result is ErrMoreLost, and the user
// has to be asked again: days can lie between a question and its answer.
//
// A tape that was in the library counts as a blank one again, as Formatted has taken it out
// of their number. That happens once, also if the drive has to be asked twice. For any other
// tape nothing changes: nobody knows whether the user has counted it.
func (t *Tx) Erase(loaded tape.Tape, told Loss) error {
	c := t.Cartridge(loaded)
	if c.Keep != "" {
		return fault.New(fault.Conflict, "%s", c.Keep)
	}
	if c.Tape != nil {
		if now, err := t.loss(*c.Tape); err != nil {
			return err
		} else if now.MoreThan(told) {
			return ErrMoreLost
		}
	}
	var last *gen.Tape
	for _, row := range t.known(loaded) {
		if Condition(row.Condition) != Destroyed {
			if err := t.move(destroy, row); err != nil {
				return err
			}
		}
		if row.Cartridge == loaded.Cartridge {
			last = row
		}
	}
	if last == nil || last.ErasedAt != nil {
		return nil
	}
	last.ErasedAt = new(t.now.Unix())
	if err := t.q.SetTapeErased(t.ctx, gen.SetTapeErasedParams{ErasedAt: last.ErasedAt, ID: last.ID}); err != nil {
		return err
	}
	n, err := t.q.ReturnBlankTape(t.ctx, maxBlank)
	t.changedBlank = t.changedBlank || n > 0
	return err
}
