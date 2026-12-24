package recovery

import (
	"context"
	"fmt"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape whose list of files is whole, and still not complete. A tape that ends earlier
// than it says can have no room for a new description. Then it keeps the one from before the job, and only
// the catalog knows its newest files. The same goes for a job that was stopped before it had described its
// tape. Nothing in the old description says that, so the recovery compares it with what is on the tape. It
// must not take the old list for everything.
//
// A copy of the catalog from a tape that was written later knows these files. So the places of the last ones
// are looked up in the catalog, and it lacks something only if they are not there.

// lastOnes is how many places a collected keeps. If a catalog has the last files of a tape, it has the ones
// before them.
const lastOnes = 1000

// lookForUnlisted compares the list, which was kept already, with the tape.
func (c *collected) lookForUnlisted(ctx context.Context, v tape.Volume) error {
	folder, err := ontape.Kept(ctx, c.dir)
	if err != nil {
		return err
	}
	files, err := folder.Unlisted(ctx, v)
	if err != nil {
		return err
	}
	c.Unlisted = len(files)
	for _, f := range files[max(0, len(files)-lastOnes):] {
		c.Last = append(c.Last, f.Position)
	}
	return nil
}

// unknownTo says whether a catalog lacks files on the tape that the tape itself does not list.
func (c *collected) unknownTo(ctx context.Context, q *gen.Queries, t library.Tape) (bool, error) {
	for _, at := range c.Last {
		n, err := q.CountRecordedAt(ctx, gen.CountRecordedAtParams{Tape: t.Row, Partition: at.Partition, StartBlock: at.Block})
		if err != nil || n == 0 {
			return err == nil, err
		}
	}
	return false, nil
}

// noteUnlisted records the tapes with files that neither their lists nor the catalog has. The others are
// those that add has not looked at: the source of the catalog, and the tapes for which it had asked. What
// the catalog says about any other tape was written after the tape was full.
func (p plan) noteUnlisted(ctx context.Context, q *gen.Queries) error {
	tapes, err := library.Tapes(ctx, q)
	if err != nil {
		return err
	}
	all := p.answers
	if p.base != nil {
		all = append([]*collected{p.base}, all...)
	}
	for _, c := range all {
		for _, t := range tapes {
			if t.UUID != c.Info.VolumeUUID {
				continue
			}
			unknown, err := c.unknownTo(ctx, q, t)
			if err != nil {
				return err
			}
			if !unknown {
				continue
			}
			since := gen.SetRecoveryTapeParams{VolumeUuid: t.UUID, State: string(Damaged), Since: c.Info.WrittenAt.Unix()}
			if err := q.SetRecoveryTape(ctx, since); err != nil {
				return err
			}
		}
	}
	return nil
}

// incomplete is the message about a tape with files that neither its list nor the catalog has.
func (c *collected) incomplete() string {
	files, them := "files", "them"
	if c.Unlisted == 1 {
		files, them = "file", "it"
	}
	return strings.ReplaceAll(fmt.Sprintf("TAPE has %d %s that the list on it does not have, and the catalog does not know %s. "+
		"That happens if TAPE had no more room for a new list, or if tapeshelf was stopped before it could write one. "+
		"If another tape was written after TAPE, read that one too, because its copy of the catalog knows %s. "+
		"Otherwise, a check of TAPE finds %s. Nothing more is written to TAPE.", c.Unlisted, files, them, them, them), "TAPE", c.Info.Tape)
}

// goesOn is the hint about a tape that was full in the middle of a snapshot, if nothing newer was read.
func (c *collected) goesOn() string {
	return "While a snapshot was written, " + c.Info.Tape + " was full. The next tape of the chain has that snapshot, if it was finished. If you have that tape, read it too."
}
