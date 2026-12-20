package copying

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Plan is what a copy of a tape would be at this moment.
type Plan struct {
	From library.Tape
	// Block says why the tape cannot be copied at all. Nothing below it is set then.
	Block Block
	Copy  int
	// Wanted means that the collection keeps this copy. Otherwise it is one more.
	Wanted bool
	// Has is how many copies the volume has, also if this is not set because of Block, and Keeps
	// how many the collection wants.
	Has, Keeps int
	// To is the number that the copy gets, if no other job takes it first. GoesOn means that the
	// tape is there already: a job has ended before the copy was complete.
	To     string
	GoesOn bool
	// Leaves is a tape that a job has begun and this drive cannot write, or "". The job retires
	// it and takes a new one.
	Leaves string
	// Place is the id of the place where the copy belongs, or "". PlaceIsSet means that it comes
	// from the settings of the collection.
	Place      string
	PlaceIsSet bool
	// Job makes this copy already, or 0.
	Job int64

	// Drive is the only drive that can do it, or "" if every one can that writes tapes.
	// NoDrive means that none can.
	Drive   string
	NoDrive bool
	writes  tape.Generation // of the best drive
	// Room is how much a new tape has room for, and TooSmall means that this is not enough.
	Room     int64
	TooSmall bool
	// Needed is how much the staging folder must have free, and Free how much it has. HasRoom
	// means that this is enough.
	Needed, Free int64
	HasRoom      bool
}

// Block is a reason why a tape cannot be copied. The words are those of app.TapeCopyBlock.
type Block string

const (
	BlockOpen       Block = "open"        // more files go on it
	BlockSnapshot   Block = "snapshot"    // its copies come from the NAS
	BlockNotCounted Block = "not_counted" // it is lost, damaged, destroyed, replaced or retired
	BlockEnough     Block = "enough"      // the volume has all copies that it can have
	BlockSuspect    Block = "suspect"     // it has to be checked first
)

// Needs returns how much room the staging folder must have for a tape on which that much is used.
// A write job collects files there too, at most 100 GB, and has to find some room meanwhile. But
// it can do without, so a small tape is not refused because of that.
func Needs(used int64) int64 { return used + min(used/10, 100e9) + 1e9 }

// Plan says what a job for a request would do. A Request without a Copy means the first one that
// is missing, or one more than the collection wants. An unknown tape is a fault.NotFound.
func (k *Kind) Plan(ctx context.Context, r Request) (p *Plan, err error) {
	if r.Copy != 0 && (r.Copy < 2 || r.Copy > library.MaxCopies) {
		return nil, fault.Invalid("copy", "must be 2 or 3.")
	}
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		tx, err := k.Library.In(ctx, q)
		if err != nil {
			return err
		}
		from, err := tx.Tape(r.Tape)
		if err != nil {
			return err
		}
		all, err := catalog.In(ctx, q).Collections()
		if err != nil {
			return err
		}
		p, err = k.plan(tx, of(all, from), from, r)
		return err
	})
	return p, err
}

func (k *Kind) plan(tx *library.Tx, c catalog.Collection, from library.Tape, r Request) (*Plan, error) {
	p := &Plan{From: from, Keeps: c.Copies}
	v, err := tx.VolumeOf(from)
	if err != nil {
		return nil, err
	}
	for _, one := range v.Copies {
		if one.State == library.CopyWritten && !one.Incomplete {
			p.Has++
		}
	}
	if p.Copy = r.Copy; p.Copy == 0 {
		if p.Copy, err = next(tx, v); err != nil {
			return nil, err
		}
	}
	switch {
	case from.Condition != library.OK:
		p.Block = BlockNotCounted
	case collection.Kind(c.Kind) == collection.Snapshot:
		p.Block = BlockSnapshot
	case !from.Full:
		p.Block = BlockOpen
	case from.Suspect:
		p.Block = BlockSuspect
	case p.Copy > library.MaxCopies:
		p.Block = BlockEnough
	}
	if p.Block != "" {
		return p, nil
	}

	one := p.of()
	p.Wanted = p.Copy <= p.Keeps
	if p.Place, err = tx.PlaceOfCopy(one); err != nil {
		return nil, err
	}
	p.PlaceIsSet = p.Place != ""
	if r.Place != "" {
		if err := tx.HasPlace(r.Place); err != nil {
			return nil, err
		}
		p.Place, p.PlaceIsSet = r.Place, r.Place == p.Place
	}
	k.drive(p)
	begun, err := tx.Begun(one)
	if err != nil {
		return nil, err
	}
	if begun != nil {
		p.To, p.GoesOn = begun.ID, begun.UUID != ""
		if p.Job, err = tx.JobOf(begun.ID); err != nil {
			return nil, err
		}
		if p.GoesOn && !p.NoDrive && !p.writes.Writes(begun.Generation) {
			p.Leaves, p.GoesOn = begun.ID, false
		}
	}
	if begun == nil || p.Leaves != "" {
		if p.To, err = tx.Preview(library.Target{Collection: one.Collection, Volume: one.Volume, Copy: one.Copy}); err != nil {
			return nil, err
		}
	}
	p.TooSmall = !p.NoDrive && !p.GoesOn && p.From.Usage.Used() > p.Room
	p.Needed = Needs(from.Usage.Used())
	if p.Free, err = k.free(); err != nil {
		p.Free = 0 // nothing can be written there, and the message names the folder
	}
	p.HasRoom = p.Free >= p.Needed
	return p, nil
}

// free returns the room in the staging folder. The first job that needs the folder makes it.
func (k *Kind) free() (int64, error) {
	dir := k.StagingDir
	for {
		free, err := k.Free(dir)
		if up := filepath.Dir(dir); errors.Is(err, fs.ErrNotExist) && up != dir {
			dir = up
			continue
		}
		return free, err
	}
}

// of returns the collection of a tape.
func of(all []catalog.Collection, t library.Tape) catalog.Collection {
	i := slices.IndexFunc(all, func(c catalog.Collection) bool { return c.Slug == t.Collection })
	if i < 0 {
		return catalog.Collection{Slug: t.Collection, Name: t.Collection}
	}
	return all[i]
}

// of says which copy the plan is about.
func (p *Plan) of() library.CopyOf {
	return library.CopyOf{Collection: p.From.Collection, Volume: p.From.Volume, Copy: p.Copy}
}

// next returns the first copy that is missing or not complete and that no job makes. If jobs make
// all of them, it returns the first one, so that nobody gets one too many by asking twice. If
// nothing is missing, it is one that the collection does not ask for. The first copy of a volume
// is none of them: a tape that takes its place is a matter for a rebuild.
func next(tx *library.Tx, v library.Volume) (int, error) {
	underWay := 0
	for _, c := range v.Copies {
		if c.Number == 1 || c.State == library.CopyWritten && !c.Incomplete {
			continue
		}
		begun, err := tx.Begun(library.CopyOf{Collection: v.Collection, Volume: v.Number, Copy: c.Number})
		if err != nil {
			return 0, err
		}
		if begun == nil {
			return c.Number, nil
		}
		if by, err := tx.JobOf(begun.ID); by == 0 || err != nil {
			return c.Number, err
		}
		underWay = cmp.Or(underWay, c.Number)
	}
	return cmp.Or(underWay, len(v.Copies)+1), nil
}

// drive finds out which drive can read the original and write the copy. With one drive it has to
// be the same one. One that is switched off counts only if there is no other.
func (k *Kind) drive(p *Plan) {
	var can []drives.Drive
	writers := 0
	for _, gone := range []bool{false, true} {
		for _, d := range k.Drives.List() {
			if d.Role != drives.RoleAll || d.Refusal() != "" || (d.State == drives.StateGone) != gone {
				continue
			}
			if writers++; d.Generation.Reads(p.From.Generation) {
				can = append(can, d)
			}
		}
		if len(can) > 0 {
			break
		}
	}
	if p.NoDrive = len(can) == 0; p.NoDrive {
		return
	}
	best := slices.MaxFunc(can, func(a, b drives.Drive) int { return cmp.Compare(a.Generation, b.Generation) })
	same := slices.IndexFunc(can, func(d drives.Drive) bool { return d.Generation != best.Generation }) < 0
	if len(can) < writers || !same {
		p.Drive = best.Serial
	}
	p.writes = best.Generation
	p.Room = k.roomOn(best.Generation)
}

// Refused returns why there can be no job for the plan, or nil. The room in the staging folder is
// for noRoom.
func (p *Plan) Refused() error {
	refuse := func(format string, args ...any) error { return fault.New(fault.Conflict, format, args...) }
	id := p.From.ID
	switch p.Block {
	case BlockNotCounted:
		return refuse("%s is %s, so it cannot be copied.", id, p.From.Condition)
	case BlockSnapshot:
		return refuse("%s is a tape of snapshots. Each copy of them is written from the NAS, so a tape cannot be copied.", id)
	case BlockOpen:
		return refuse("%s is still open: more files go on it. It can be copied when it is full.", id)
	case BlockSuspect:
		return refuse("%s is suspect, so it has to be checked first.", id)
	case BlockEnough:
		return refuse("%s has %d copies, and a volume cannot have more.", p.From.Name, library.MaxCopies)
	}
	if err := checking.Check(p.From, nil); err != nil {
		return err
	}
	switch {
	case p.Job != 0:
		return beingMade(p, p.Job)
	case p.NoDrive:
		return refuse("No drive here can read %s and write its copy. Both happen in the same drive.", id)
	case p.TooSmall:
		return refuse("%s has %s on it, and a tape that this drive writes has room for %s. A copy is always on one tape.", id, size(p.From.Usage.Used()), size(p.Room))
	}
	return nil
}

// noRoom returns why the staging folder cannot take the files, or nil.
func (p *Plan) noRoom() error {
	if p.HasRoom {
		return nil
	}
	f := fault.New(fault.Conflict, "The staging folder must take everything that is on %s. With some room for other jobs, that needs %s, and it has %s free. Make room there, or give tapeshelf a larger one.", p.From.ID, size(p.Needed), size(p.Free))
	f.Details = map[string]any{"needed_bytes": p.Needed, "free_bytes": p.Free}
	return f
}
