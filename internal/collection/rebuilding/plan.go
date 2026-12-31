package rebuilding

import (
	"context"
	"errors"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Plan is what a rebuild would be at this moment.
type Plan struct {
	Tape library.Tape // the old one
	// Adds means that the tape counts and lacks files. It gets them, and there is no new tape.
	Adds bool
	To   string // the number of the new tape, if no other job takes it first
	// Total is how much the job reads at first.
	Total job.Amount
	// Drive is the only one that can do it, or "" if every one can that writes tapes.
	Drive string
	// Needed is how much the staging folder must have free, and Free how much it has. HasRoom
	// means that this is enough.
	Needed, Free int64
	HasRoom      bool

	refused error
}

// Refused returns why there can be no job for the plan, or nil. The room in the staging folder is
// for NoRoom.
func (p *Plan) Refused() error { return p.refused }

// Plan says what a job for a tape would do. An unknown tape is a fault.NotFound.
func (k *Kind) Plan(ctx context.Context, number string) (p *Plan, err error) {
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		p, err = k.plan(ctx, q, number)
		return err
	})
	return p, err
}

func (k *Kind) plan(ctx context.Context, q *gen.Queries, number string) (*Plan, error) {
	refuse := func(p *Plan, format string, args ...any) (*Plan, error) {
		p.refused = fault.New(fault.Conflict, format, args...)
		return p, nil
	}
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	t, err := tx.Tape(number)
	if err != nil {
		return nil, err
	}
	files := catalog.In(ctx, q)
	collections, err := files.Collections()
	if err != nil {
		return nil, err
	}
	p := &Plan{Tape: t, Adds: t.Condition == library.OK && !t.Suspect && t.Missing > 0}
	v, err := tx.VolumeOf(t)
	if err != nil {
		return nil, err
	}
	now := inItsPlace(v, t)
	switch {
	case collection.Kind(relay.CollectionOf(collections, t).Kind) == collection.Snapshot:
		return refuse(p, "%s is a tape of snapshots, and these are not rebuilt. What is on the NAS goes on a tape with the next snapshot, and the older ones can be restored from every tape that still has them.", t.ID)
	case t.WrittenAt == nil:
		return refuse(p, "Nothing was written to %s yet, so there is nothing to rebuild.", t.ID)
	case t.Condition == library.Standby:
		return refuse(p, "%s has not taken the place of the old tapes yet, and these have everything that is on it. If something is wrong with it, mark it as damaged and move the collection again.", t.ID)
	case t.CanRebuildNewer():
		return refuse(p, "%s is an older copy of %s, and older copies are not rebuilt. %s is %s, so rebuild that one.", t.ID, t.PartOf, t.PartOf, t.PartOfIs)
	case t.Kept():
		return refuse(p, "%s is an older copy of %s, and older copies are not rebuilt. The catalog does not have every file of %s on %s, so it is still needed.", t.ID, t.PartOf, t.ID, t.PartOf)
	case t.PartOf != "":
		return refuse(p, "%s is an older copy of %s, and older copies are not rebuilt. If the collection needs another copy, copy %s when it is full.", t.ID, t.PartOf, t.PartOf)
	case t.ReplacedBy != "":
		return refuse(p, "%s has taken the place of %s already.", t.ReplacedBy, t.ID)
	case t.Condition == library.Replaced || t.Condition == library.Retired:
		return refuse(p, "%s is %s, so nobody misses it.", t.ID, t.Condition)
	case t.Replaces != "":
		return refuse(p, "%s was never completed, so it has nothing that could be rebuilt. Rebuild %s.", t.ID, t.Replaces)
	case now != nil:
		return refuse(p, "%s is already copy %d of %s.", now.Tape, t.Copy, t.Name)
	case t.Condition == library.OK && t.Unlisted:
		p.refused = library.RefuseUnlisted([]library.Tape{t}, "They would not be on the new tape.")
		return p, nil
	case t.Condition == library.OK && !t.Suspect && !p.Adds:
		return refuse(p, "%s counts, and nothing is missing on it, so there is nothing to rebuild. Check it if you do not trust it.", t.ID)
	}

	best, drive, err := k.driveFor(ctx, q, tx, t, p.Adds)
	if err != nil {
		return nil, err
	}
	if best == nil {
		return refuse(p, "No drive here can write the tape.")
	}
	p.Drive = drive
	used := t.Usage.Used()
	if p.Adds {
		sum, err := files.SumMissing(t.Row, catalog.MissingWanted)
		if err != nil {
			return nil, err
		}
		p.To, p.Total, used = t.ID, job.Amount{Files: sum.Files, Bytes: sum.Bytes}, sum.Bytes
		if sum.Bytes > t.Usage.Free {
			return refuse(p, "%s lacks %s, and it has room for %s.", t.ID, words.Size(sum.Bytes), words.Size(t.Usage.Free))
		}
	} else {
		sum, err := files.SumToCheck(t.Row)
		if err != nil {
			return nil, err
		}
		p.Total = job.Amount{Files: sum.Files, Bytes: sum.Bytes}
		if p.To, err = tx.Preview(library.Target{Collection: t.Collection, Volume: t.Volume, Copy: t.Copy}); err != nil {
			return nil, err
		}
		if room := k.RoomOn(best.Generation); used > room {
			return refuse(p, "%s has %s on it, and a tape that this drive writes has room for %s. A volume is always on one tape.", t.ID, words.Size(used), words.Size(room))
		}
	}
	p.Needed = relay.Needs(used)
	if p.Free, err = k.FreeRoom(); err != nil {
		p.Free = 0 // nothing can be written there, and the message names the folder
	}
	p.HasRoom = p.Free >= p.Needed
	return p, nil
}

// inItsPlace returns the same copy of the volume on another tape, or nil.
func inItsPlace(v library.Volume, t library.Tape) *library.Copy {
	i := slices.IndexFunc(v.Copies, func(c library.Copy) bool {
		return c.Number == t.Copy && c.State == library.CopyWritten && c.Tape != t.ID
	})
	if i < 0 {
		return nil
	}
	return &v.Copies[i]
}

// driveFor chooses the drive for a job about a tape. best is nil if none can do it, and only is the
// serial number if it has to be that one.
func (k *Kind) driveFor(ctx context.Context, q *gen.Queries, tx *library.Tx, t library.Tape, adds bool) (best *drives.Drive, only string, err error) {
	// The job can do without the old tape, but not without one that gets files.
	best, must := k.ChooseDrive(func(g tape.Generation) bool {
		return g.Reads(t.Generation) && (!adds || g.Writes(t.Generation))
	})
	if best == nil && !adds {
		best, must = k.ChooseDrive(func(tape.Generation) bool { return true })
	}
	if best == nil {
		return nil, "", nil
	}
	if must {
		only = best.Serial
	}
	if adds {
		by, err := k.givers(ctx, q, tx, t)
		if err != nil {
			return nil, "", err
		}
		if len(by) > 0 {
			only = by[0].drive.Serial // nobody has to move that tape to another drive
		}
	}
	return best, only, nil
}

// Fits implements job.Chooser.
func (k *Kind) Fits(role drives.Role) bool { return role.Allows(drives.Copies) }

// Choose implements job.Chooser.
func (k *Kind) Choose(ctx context.Context, q *gen.Queries, j job.Record) (*job.Choice, error) {
	var r Request
	var c checkpoint
	if err := errors.Join(j.Params(&r), j.Load(&c)); err != nil {
		return nil, err
	}
	if r.Adds && c.Session != nil || !r.Adds && c.Cartridge != "" {
		return nil, nil
	}
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	t, err := tx.Tape(r.Tape)
	if err != nil {
		return nil, nil // its collection is gone
	}
	best, only, err := k.driveFor(ctx, q, tx, t, r.Adds)
	if err != nil {
		return nil, err
	}
	if best == nil || !r.Adds && t.Usage.Used() > k.RoomOn(best.Generation) {
		return nil, job.ErrNoDrive
	}
	return &job.Choice{Drive: only}, nil
}

// NoRoom returns why the staging folder cannot take the files, or nil. Another job can have files
// there that are gone before this one begins, which only Describe takes into account.
func (p *Plan) NoRoom() error {
	if p.HasRoom {
		return nil
	}
	f := fault.New(fault.Conflict, "All files go through the staging folder. For %s, with some room for other jobs, that needs %s, and it has %s free. Make room there, or give tapeshelf a larger one.", p.Tape.ID, words.Size(p.Needed), words.Size(p.Free))
	f.Details = map[string]any{"needed_bytes": p.Needed, "free_bytes": p.Free}
	return f
}
