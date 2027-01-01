package copying

import (
	"cmp"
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
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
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
	// from the settings of the collection. A copy that a job makes or has begun keeps its place,
	// whatever the request says.
	Place      string
	PlaceIsSet bool
	// Job makes this copy already, or 0.
	Job int64
	// cutOff is the tape that was this copy until it lost its end of data, or "". A job that has made it goes on with
	// another one.
	cutOff string

	// Drive is the only drive that can do it, or "" if every one can that writes tapes, or if one
	// has to read and another one to write. NoDrive means that nobody can.
	Drive   string
	NoDrive bool
	alone   bool            // and there is only one that gets jobs
	writes  tape.Generation // of the best drive
	// Room is how much a new tape has room for, and TooSmall means that this is not enough.
	Room     int64
	TooSmall bool
	// Needed is how much the staging folder must have free, and Free how much it has. HasRoom
	// means that this is enough.
	Needed, Free int64
	HasRoom      bool
	// Pair is set if two drives can do it together, straight from one tape to the other. Then the
	// job needs no room in the staging folder, and HasRoom is true.
	Pair *job.Pair
}

// Block is a reason why a tape cannot be copied. The words are those of app.TapeCopyBlock.
type Block string

const (
	BlockOpen       Block = "open"        // more files go on it
	BlockSnapshot   Block = "snapshot"    // its copies come from the NAS
	BlockNotCounted Block = "not_counted" // it is lost, damaged, destroyed, replaced or retired
	BlockEnough     Block = "enough"      // the volume has all copies that it can have
	BlockSuspect    Block = "suspect"     // it has to be checked first, also if it is library.Tape.Unlisted
	BlockOlder      Block = "older"       // copies are made only of the newer tape, library.Tape.PartOf
)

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
		p, err = k.plan(tx, relay.CollectionOf(all, from), from, r)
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
	case from.PartOf != "":
		p.Block = BlockOlder
	case !from.Full:
		p.Block = BlockOpen
	case from.Suspect, from.Unlisted:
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
		writable := !p.NoDrive && p.writes.Writes(begun.Generation) || k.couple(from, begun, false) != nil
		if p.GoesOn && !writable && (!p.NoDrive || k.couple(from, nil, false) != nil) {
			p.Leaves, p.GoesOn = begun.ID, false
		}
	}
	if begun != nil && p.Leaves == "" {
		set, err := tx.PlaceOfCopy(one)
		if err != nil {
			return nil, err
		}
		if p.Place, err = tx.PlaceOfTape(begun.ID); err != nil {
			return nil, err
		}
		p.PlaceIsSet = set != "" && p.Place == set
	}
	if begun == nil {
		if p.cutOff, err = tx.WithoutEnd(one); err != nil {
			return nil, err
		}
	}
	if begun == nil || p.Leaves != "" {
		if p.To, err = tx.Preview(library.Target{Collection: one.Collection, Volume: one.Volume, Copy: one.Copy}); err != nil {
			return nil, err
		}
	}
	p.TooSmall = !p.NoDrive && !p.GoesOn && p.From.Usage.Used() > p.Room
	p.Needed = relay.Needs(from.Usage.Used())
	if p.Free, err = k.FreeRoom(); err != nil {
		p.Free = 0 // nothing can be written there, and the message names the folder
	}
	p.HasRoom = p.Free >= p.Needed
	k.pair(p, begun)
	return p, nil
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

// drive finds out which drive can read the original and write the copy. If none can do both, one
// reads into the staging folder and another one writes from there.
func (k *Kind) drive(p *Plan) {
	best, only := k.ChooseDrive(func(g tape.Generation) bool { return g.Reads(p.From.Generation) })
	if best == nil {
		// No drive has to have the whole job then: its parts go to different ones.
		chosen := drives.ChosenOf(k.Drives.List())
		for i, d := range chosen {
			if d.Role.Allows(drives.NewVolumes) && (best == nil || d.Generation > best.Generation) {
				best = &chosen[i]
			}
		}
		p.alone = len(chosen) < 2
		if p.NoDrive = best == nil || drives.NoneReads(chosen, p.From.Generation); p.NoDrive {
			return
		}
	} else if only {
		p.Drive = best.Serial
	}
	p.writes = best.Generation
	p.Room = k.RoomOn(best.Generation)
}

// Fits implements job.Chooser.
func (k *Kind) Fits(role drives.Role) bool { return role.Allows(drives.Copies) }

// Choose implements job.Chooser. The job looks at the room in the staging folder itself when it begins.
func (k *Kind) Choose(ctx context.Context, q *gen.Queries, j job.Record) (*job.Choice, error) {
	var r Request
	var c checkpoint
	if err := errors.Join(j.Params(&r), j.Load(&c)); err != nil {
		return nil, err
	}
	if c.Cartridge != "" {
		return nil, nil
	}
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	from, err := tx.Tape(r.Tape)
	if err != nil {
		return nil, nil // its collection is gone
	}
	p := &Plan{From: from, Copy: r.Copy, HasRoom: true}
	k.drive(p)
	begun, err := tx.Begun(p.of())
	if err != nil {
		return nil, err
	}
	if p.GoesOn = begun != nil && begun.UUID != ""; p.GoesOn {
		p.NoDrive = p.NoDrive || !p.writes.Writes(begun.Generation) // an earlier job has begun the tape
	}
	p.TooSmall = !p.NoDrive && !p.GoesOn && from.Usage.Used() > p.Room
	if c.Tape == "" || c.Both { // otherwise it has begun on the way with one drive
		k.pair(p, begun)
	}
	if p.NoDrive || p.TooSmall {
		return nil, job.ErrNoDrive
	}
	return &job.Choice{Drive: p.Drive, Pair: p.Pair, Steps: p.steps()}, nil
}

// steps are those of a job that has not begun.
func (p *Plan) steps() []string {
	steps := []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	if p.GoesOn {
		steps = slices.Delete(steps, 1, 2)
	}
	if p.Pair != nil {
		steps = steps[1:] // what is read is written at the same time
	}
	return steps
}

// Refused returns why there can be no job for the plan, or nil. The room in the staging folder is
// for noRoom.
func (p *Plan) Refused() error {
	refuse := func(format string, args ...any) error { return fault.New(fault.Conflict, format, args...) }
	id := p.From.ID
	switch p.Block {
	case BlockNotCounted:
		if p.From.NoEndAt != nil && p.From.Condition == library.Damaged {
			return refuse("%s has no end of data, so it does not count and cannot be copied. Rebuild it instead.", id)
		}
		return refuse("%s is %s, so it cannot be copied.", id, p.From.Condition)
	case BlockSnapshot:
		return refuse("%s is a tape of snapshots. Each copy of them is written from the NAS, so a tape cannot be copied.", id)
	case BlockOpen:
		return refuse("%s is still open: more files go on it. It can be copied when it is full.", id)
	case BlockOlder:
		if by := p.From.PartOf; p.From.CanRebuildNewer() {
			return refuse("%s is an older copy of %s, and copies are made only of the newer tape, which is %s. Rebuild %s: the job takes files from %s too.", id, by, p.From.PartOfIs, by, id)
		} else if p.From.Kept() {
			return refuse("%s is an older copy of %s, and copies are made only of the newer tape. The catalog does not have every file of %s on %s, so it is still needed.", id, by, id, by)
		}
		return refuse("%s is an older copy of %s, and copies are made only of the newer tape. Copy that one when it is full.", id, p.From.PartOf)
	case BlockSuspect:
		if err := library.RefuseUnlisted([]library.Tape{p.From}, "They would not be on the copy."); err != nil {
			return err
		}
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
	case p.NoDrive && !p.alone:
		return refuse("No drive here can read %s, or none that gets such jobs can write its copy.", id)
	case p.NoDrive:
		return refuse("No drive here can read %s and write its copy. Both happen in the same drive.", id)
	case p.TooSmall:
		return refuse("%s has %s on it, and a tape that this drive writes has room for %s. A copy is always on one tape.", id, words.Size(p.From.Usage.Used()), words.Size(p.Room))
	}
	return nil
}

// noRoom returns why the staging folder cannot take the files, or nil.
func (p *Plan) noRoom() error {
	if p.HasRoom {
		return nil
	}
	f := fault.New(fault.Conflict, "The staging folder must take everything that is on %s. With some room for other jobs, that needs %s, and it has %s free. Make room there, or give tapeshelf a larger one.", p.From.ID, words.Size(p.Needed), words.Size(p.Free))
	f.Details = map[string]any{"needed_bytes": p.Needed, "free_bytes": p.Free}
	return f
}
