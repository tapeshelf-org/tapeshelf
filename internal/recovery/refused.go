package recovery

import (
	"context"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// This file says why the files on a tape were not added to the catalog. A tape is refused for several reasons,
// and only one of them has to do with another tapeshelf.

const (
	// readByHand is what can always be done. No copy of the catalog and no number is needed for it.
	readByHand = " They can be read without tapeshelf: /_tapeshelf/README.txt on the tape says how."

	otherLibrary = "This tape belongs to another tapeshelf, or to a catalog that was lost: nothing connects the catalog on it with the one here. Its files were not added." + readByHand
	noEvidence   = "Nothing says whether this tape belongs to this library, so its files were not added. If it does, read a tape of this library first that was written later: its catalog knows both."
	onlyItsList  = "Nothing says whether this tape belongs to this library, because its copy of the catalog cannot be read, and the catalog here does not know the tape. Its files were not added."
	// readLater helps only before the end of the setup. After it, no other tape can speak for one without a copy.
	readLater = " If it is yours, read another tape first that was written after it, and then this one again."
)

// refusal says why a tape was not added.
type refusal struct {
	why     string
	another bool // it belongs to another library than this one, or to a catalog that was lost
}

// whyNot says why a tape is not added to the catalog. is says what is known about where it belongs.
func (w *work) whyNot(ctx context.Context, c *collected, is bond) (refusal, error) {
	p, _, err := w.phase(ctx)
	if err != nil {
		return refusal{}, err
	}
	tapes, err := w.known(ctx, p)
	if err != nil {
		return refusal{}, err
	}
	if p == inUse && is == ours {
		id, err := w.Library.NumberKeptFor(ctx, c.Info.Tape)
		if err != nil {
			return refusal{}, err
		}
		if id != 0 {
			return refusal{why: fmt.Sprintf("This tape is of this library, but job #%d keeps the number %s for a new tape. Its files were not added. Cancel that job, read this tape again, and then start the job again: its tape gets another number.", id, c.Info.Tape)}, nil
		}
	}
	return refusalOf(c, is, tapes, p == inUse), nil
}

// known returns the tapes of the catalog in use, or of the one that was made last.
func (w *work) known(ctx context.Context, p phase) (all []library.Tape, err error) {
	if p == inUse {
		return w.Library.Tapes(ctx)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	made, err := w.prepared()
	if err != nil || made == nil {
		return nil, err
	}
	for _, t := range made.Tapes {
		all = append(all, t.Tape)
	}
	return all, nil
}

func refusalOf(c *collected, is bond, tapes []library.Tape, inUse bool) refusal {
	if is == theirs && c.Library != "" { // its catalog proves it, whatever its number is
		return refusal{otherLibrary, true}
	}
	number := c.Info.Tape
	for _, t := range tapes {
		if t.ID != number || t.UUID == c.Info.VolumeUUID {
			continue
		}
		other := "another tape here"
		if t.Name != "" {
			other += ", " + t.Name
		}
		if is == ours {
			return refusal{why: "This tape is of this library, but the number " + number + " belongs to " + other + ". Its files were not added." + readByHand}
		}
		return refusal{why: "The number " + number + " belongs to " + other + ", and nothing says whether this tape is of this library. Its files were not added." + readByHand}
	}
	switch {
	case is == ours:
		return refusal{why: "What this tape says about itself does not fit to what the catalog knows about " + number + " or its volume. Its files were not added." + readByHand}
	case c.Library != "":
		return refusal{why: noEvidence}
	case inUse:
		return refusal{why: onlyItsList + readByHand}
	}
	return refusal{why: onlyItsList + readLater}
}
