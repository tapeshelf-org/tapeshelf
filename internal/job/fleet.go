package job

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// fleet is the drives that get jobs, for deciding which one gets which. Every worker builds its
// own and decides for its drive alone. They come to the same result, because each one gives the
// first jobs of the queue to all free drives, and then looks what its own has got.
//
// docs/product.md, "Two drives at work", has the rules for the user.
type fleet struct {
	drives []drives.Drive // only chosen ones, the oldest first
	// tapes has the generation of every tape that was formatted, by its number. It is nil with
	// one drive, because then there is nothing to choose.
	tapes map[string]tape.Generation
	kinds map[string]Kind // may be nil, if it does not matter which ones are a Chooser
}

// fleetOf reads what it needs in the transaction of the caller. Pass all drives.
func fleetOf(ctx context.Context, q *gen.Queries, all []drives.Drive) (*fleet, error) {
	f := &fleet{drives: drives.ChosenOf(all)}
	if len(f.drives) < 2 {
		return f, nil
	}
	rows, err := q.ListTapeGenerations(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the generations of the tapes: %w", err)
	}
	f.tapes = make(map[string]tape.Generation, len(rows))
	for _, r := range rows {
		f.tapes[fmt.Sprintf("%s%0*d", r.Prefix, int(r.Digits), r.Number)] = tape.Generation(r.Generation)
	}
	return f, nil
}

// fleet is fleetOf with the kinds.
func (e *Engine) fleet(ctx context.Context, q *gen.Queries, all []drives.Drive) (*fleet, error) {
	f, err := fleetOf(ctx, q, all)
	if err == nil {
		f.kinds = e.kinds
	}
	return f, err
}

// chooses reports whether the kind of a job is a Chooser.
func (f *fleet) chooses(j *gen.Job) bool {
	_, ok := f.kinds[j.Kind].(Chooser)
	return ok
}

// fits reports whether a drive can write what a job of a Chooser makes, as far as the role goes.
func (f *fleet) fits(d *drives.Drive, j *gen.Job) bool {
	if kind, ok := f.kinds[j.Kind].(Chooser); ok && j.StartedAt == nil {
		return kind.Fits(d.Role)
	}
	return d.Role.Allows(drives.Copies)
}

// find returns a drive that gets jobs, or nil.
func (f *fleet) find(serial string) *drives.Drive {
	i := slices.IndexFunc(f.drives, func(d drives.Drive) bool { return d.Serial == serial })
	if i < 0 {
		return nil
	}
	return &f.drives[i]
}

// decide says which job a drive takes, if any. jobs are all unfinished jobs in their order.
//
//  1. While a job runs on the drive or is paused there, nothing else starts. If the drive only
//     reads for a job, that one is a matter of the other drive.
//  2. The job that holds the drive goes on when it was resumed, or when what it
//     waits for is there.
//  3. Otherwise a job that was skipped gets the drive when it can go on. If
//     another one waits with the drive, the skipped job must wait for a tape,
//     because that is in the drive for certain then; giveBack is the other one,
//     which returns to its place in the queue. A job that waits for a tape in another
//     drive is like a skipped one: it goes where its tape is.
//  4. If the job that holds the drive must deal with what is there, it is called.
//  5. A free drive takes the first job of the queue that is for it; see assign.
//  6. If there is none, a job that waits for tapes in two drives deals with a wrong one.
//
// The role of a drive counts when it gets a job. A job that holds the drive and has begun to write
// finishes there, also when the user changes the role meanwhile. See ChangeRoles for the others.
func (f *fleet) decide(jobs []*gen.Job, serial string, see eyes) decision {
	drive := f.find(serial)
	holder := holderOf(jobs, serial)
	sight := NotYet
	if holder != nil {
		if holder.SecondDrive == serial {
			return decision{}
		}
		if holder.SecondDrive != "" {
			second := f.find(holder.SecondDrive)
			if second != nil && silent(second) || State(holder.State) == Waiting && waitOf(holder).Reason == ReasonDrive && !answers(second) {
				return decision{} // it does not wait for long, see grace
			}
		}
		goesOn := decision{take: holder, second: holder.SecondDrive}
		switch State(holder.State) {
		case Queued:
			return goesOn
		case Waiting:
			if sight = see.look(holder); sight == Right {
				return goesOn
			}
		default:
			return decision{}
		}
	}

	if drive != nil {
		for _, j := range jobs {
			if State(j.State) != Waiting || holder != nil && (j == holder || !waitOf(j).Reason.forTape()) {
				continue
			}
			if p := f.pair(j); p != nil {
				if j.HoldsDrive == 1 {
					continue
				}
				if d := f.goesOn(jobs, j, p, drive, holder, see); d.take != nil {
					return d
				}
				continue
			}
			if j.HoldsDrive == 1 && !f.mayLeave(j, drive) || !f.mayRun(drive, j) {
				continue
			}
			if see.look(j) == Right {
				d := decision{take: j}
				if holder != nil {
					d.giveBack = []*gen.Job{holder}
				}
				return d
			}
		}
	}
	if holder != nil {
		if sight == Wrong && !f.leaves(jobs, drive) {
			return decision{take: holder, second: holder.SecondDrive}
		}
		return decision{}
	}
	if drive == nil {
		return decision{} // a new drive, until the user has decided about it
	}
	if d := f.assign(jobs, drive, see); d.take != nil {
		return d
	}
	return f.clears(jobs, drive, see)
}

// holderOf returns the job that has a drive, also as its second one, or nil.
func holderOf(jobs []*gen.Job, serial string) *gen.Job {
	i := slices.IndexFunc(jobs, func(j *gen.Job) bool {
		return j.HoldsDrive == 1 && (j.Drive == serial || j.SecondDrive == serial)
	})
	if i < 0 {
		return nil
	}
	return jobs[i]
}

// mayLeave reports whether a job that waits with one drive may go on in another one. It may if it
// only waits for a tape. If its own drive is gone, the tape must be in the other one: otherwise
// nobody has said yet that the job shall not wait for its drive.
func (f *fleet) mayLeave(j *gen.Job, to *drives.Drive) bool {
	own := f.find(j.Drive)
	if own == nil || own == to {
		return false
	}
	switch reason := waitOf(j).Reason; {
	case reason.forTape():
		return true
	case reason == ReasonDrive:
		return own.State == drives.StateGone && loadedWith(to, nextTapes(j))
	}
	return false
}

func loadedWith(d *drives.Drive, tapes []string) bool {
	return d.Loaded != nil && d.Loaded.Tape != "" && slices.Contains(tapes, d.Loaded.Tape)
}

// assign gives the jobs of the queue to the drives that are free, in their order, and returns the
// one for a drive. A job gets the best of the drives that are left for it, and those
// behind it get the others. It is passed over as long as every tape that it could go on with is
// in the hands of another job.
//
// A job that can use two drives gets both if they are free. If one of them works for another job or
// is switched off, the job goes on alone if it can. Otherwise it is passed over too, so no drive
// waits for another one.
func (f *fleet) assign(jobs []*gen.Job, drive *drives.Drive, see eyes) decision {
	var free []*drives.Drive
	for i := range f.drives {
		d := &f.drives[i]
		// A drive with the number of a job that does not hold it is just about to take that
		// one, or to give it back.
		if (d.Serial == drive.Serial || answers(d)) && holderOf(jobs, d.Serial) == nil {
			free = append(free, d)
		}
	}
	for _, j := range jobs {
		if State(j.State) != Queued || j.HoldsDrive == 1 || f.taken(jobs, j) {
			continue
		}
		as := j
		if p := f.pair(j); p != nil {
			if w, r := f.bestCouple(free, p); w != nil {
				if w.Serial == drive.Serial {
					return decision{take: j, second: r.Serial}
				}
				free = slices.DeleteFunc(free, func(d *drives.Drive) bool { return d == w || d == r })
				continue
			}
			soon := func(d *drives.Drive) bool {
				return slices.Contains(free, d) || silent(d) && holderOf(jobs, d.Serial) == nil
			}
			if !f.apart(p, soon) || !see.alone(j) {
				continue
			}
			as = p.alone(j)
		}
		best := f.best(jobs, free, as)
		if best == nil {
			continue
		}
		if best.Serial == drive.Serial {
			return decision{take: j}
		}
		free = slices.DeleteFunc(free, func(d *drives.Drive) bool { return d == best })
	}
	return decision{}
}

// taken reports whether other jobs with a drive have every tape that a job could go on with.
func (f *fleet) taken(jobs []*gen.Job, j *gen.Job) bool {
	if len(f.drives) < 2 || j.OnlyDrive != "" {
		return false
	}
	tapes := f.formatted(j)
	return len(tapes) > 0 && !slices.ContainsFunc(tapes, func(t string) bool {
		return !slices.ContainsFunc(jobs, func(other *gen.Job) bool {
			return other != j && other.HoldsDrive == 1 && f.hasInHands(other, t)
		})
	})
}

// hasInHands reports whether a job with a drive works with a tape now, or with none but this one
// next. A job that only reads and has several to go needs each of them only for a while.
func (f *fleet) hasInHands(j *gen.Job, number string) bool {
	for _, serial := range []string{j.Drive, j.SecondDrive} {
		if d := f.find(serial); d != nil && loadedWith(d, []string{number}) {
			return true
		}
	}
	if w := waitOf(j); State(j.State) == Waiting && (w.Tape == number || w.Also != nil && w.Also.Tape == number) {
		return true
	}
	next := nextTapes(j)
	if Access(j.Access) != ReadTape && len(next) > 0 {
		next = next[len(next)-1:]
	}
	return len(next) == 1 && next[0] == number
}

// formatted returns which tapes a job can go on with, as far as they are in the library: any of
// them for one that reads, and the last one for one that writes. A job that writes to a blank tape
// has none.
func (f *fleet) formatted(j *gen.Job) (tapes []string) {
	if f.tapes == nil {
		return nil
	}
	next := nextTapes(j)
	if Access(j.Access) != ReadTape && len(next) > 0 {
		next = next[len(next)-1:]
	}
	for _, t := range next {
		if f.tapes[t] != 0 {
			tapes = append(tapes, t)
		}
	}
	return tapes
}

// best returns the drive on which a job starts best, or nil if none of them may have it:
//
//   - one with the tape of the job in it, or with a blank one if it needs that
//   - an empty one
//   - one whose tape no other job wants
//   - any other
//
// Of several, a job that reads takes one that does not write new volumes, and then the oldest
// generation, so that the best drive stays free for writing. One that writes a new volume takes
// the newest generation.
func (f *fleet) best(jobs []*gen.Job, free []*drives.Drive, j *gen.Job) *drives.Drive {
	var able []*drives.Drive
	for _, d := range free {
		if f.mayRun(d, j) {
			able = append(able, d)
		}
	}
	if len(able) == 0 {
		return nil
	}
	if len(able) == 1 {
		return able[0]
	}
	mine := f.formatted(j)
	inside := func(d *drives.Drive) int {
		switch {
		case loadedWith(d, mine), len(mine) == 0 && Access(j.Access) == WriteNewTape && hasBlank(d):
			return 0
		case d.Loaded == nil:
			return 1
		case !slices.ContainsFunc(jobs, func(other *gen.Job) bool { return other != j && loadedWith(d, nextTapes(other)) }):
			return 2
		}
		return 3
	}
	return slices.MinFunc(able, func(a, b *drives.Drive) int {
		order := cmp.Compare(a.Generation, b.Generation)
		if Access(j.Access) == WriteNewTape {
			order = -order
		}
		return cmp.Or(cmp.Compare(inside(a), inside(b)), cmp.Compare(writes(a, j), writes(b, j)), order)
	})
}

// hasBlank reports whether there is a blank tape in a drive that it can write.
func hasBlank(d *drives.Drive) bool {
	return d.Loaded != nil && d.Loaded.Blank && !d.Loaded.WriteProtected && tape.Unfit(&d.Loaded.Cartridge, d.DriveInfo) == ""
}

// writes is 1 for a drive that writes new volumes and is asked to read only.
func writes(d *drives.Drive, j *gen.Job) int {
	if Access(j.Access) == ReadTape && d.Role.Allows(drives.NewVolumes) {
		return 1
	}
	return 0
}

// mayRun reports whether a drive may get a job for what it does next: its role allows that, and
// it can read or write the tape. If no drive can, the role alone decides. Then the job finds
// out what to do without that tape: it takes another one, or ends with a message.
func (f *fleet) mayRun(d *drives.Drive, j *gen.Job) bool {
	return f.allows(d, j) && (f.able(d, j) || !f.someAble(j))
}

func (f *fleet) someAble(j *gen.Job) bool {
	return slices.ContainsFunc(f.drives, func(d drives.Drive) bool { return f.allows(&d, j) && f.able(&d, j) })
}

// allows is about the role.
func (f *fleet) allows(d *drives.Drive, j *gen.Job) bool {
	if j.OnlyDrive != "" {
		// The kind has chosen this drive for what it does, such as a copy in an old one.
		return j.OnlyDrive == d.Serial && (Access(j.Access) == ReadTape && !f.chooses(j) || f.fits(d, j))
	}
	switch Access(j.Access) {
	case ReadTape:
		return d.Role.Allows(drives.Reading) && (!f.chooses(j) || slices.ContainsFunc(f.drives, func(d drives.Drive) bool { return f.fits(&d, j) }))
	case WriteCopy:
		return d.Role.Allows(drives.Copies)
	case AppendToTape:
		return d.Role.Allows(drives.OpenVolumes) || slices.ContainsFunc(f.formatted(j), func(t string) bool { return drives.Adds(f.drives, *d, f.tapes[t]) })
	}
	return d.Role.Allows(drives.NewVolumes)
}

// able is about the generation of the tapes. Nobody knows anything about a tape that is not in
// the library, or not formatted yet.
func (f *fleet) able(d *drives.Drive, j *gen.Job) bool {
	if j.OnlyDrive != "" || f.tapes == nil {
		return true
	}
	next := nextTapes(j)
	if Access(j.Access) == ReadTape {
		known := f.formatted(j)
		return len(known) == 0 || slices.ContainsFunc(known, func(t string) bool { return d.Generation.Reads(f.tapes[t]) })
	}
	for i, t := range next {
		switch g := f.tapes[t]; {
		case g == 0:
		case i == len(next)-1 && !d.Generation.Writes(g), !d.Generation.Reads(g):
			return false
		}
	}
	return true
}

// candidates returns the serial numbers of the drives that may run a job next. One that the job keeps
// is always among them.
func (f *fleet) candidates(j *gen.Job) []string {
	serials := []string{}
	for i := range f.drives {
		if d := &f.drives[i]; j.HoldsDrive == 1 && j.Drive == d.Serial || f.mayNext(d, j) {
			serials = append(serials, d.Serial)
		}
	}
	return serials
}

// mayNext reports whether a drive may run a job next, alone or with another one.
func (f *fleet) mayNext(d *drives.Drive, j *gen.Job) bool {
	p := f.pair(j)
	if p != nil {
		j = p.alone(j)
	}
	return f.mayRun(d, j) || f.pairs(p, d)
}

// nobody reports whether no drive may run a job next, whatever it has now.
func (f *fleet) nobody(j *gen.Job) bool {
	return !slices.ContainsFunc(f.drives, func(d drives.Drive) bool { return f.mayNext(&d, j) })
}

// blocked says why no drive runs a job that has none, and what would help. It is "" if one can, and for
// a job that only waits for its turn.
func (f *fleet) blocked(j *gen.Job) string {
	if j.HoldsDrive == 1 {
		return ""
	}
	only, nobody := f.find(j.OnlyDrive), f.nobody(j)
	switch {
	case !nobody && only != nil && only.State == drives.StateGone && f.chooses(j):
		return fmt.Sprintf("This job is for the drive %s, which is not connected. Switch it on. If it does not come back, give it the role Read only in Settings › Drives, or use another drive instead.", only.Serial)
	case !nobody:
		return ""
	case len(f.drives) == 0:
		return "No drive gets jobs. Choose one in Settings › Drives."
	case f.chooses(j) && !slices.ContainsFunc(f.drives, func(d drives.Drive) bool { return f.fits(&d, j) }):
		return "No drive may write the new tape of this job. Give one another role in Settings › Drives."
	case only != nil:
		return fmt.Sprintf("Only the drive %s can do this job, and its role does not allow that. Give it another role in Settings › Drives.", only.Serial)
	case Access(j.Access) == AppendToTape:
		return "No drive may add to open volumes. Give one another role in Settings › Drives."
	}
	return "No drive may begin new volumes. Give one another role in Settings › Drives."
}

// pairs reports whether a drive is one of two that can do the job together. p may be nil.
func (f *fleet) pairs(p *Pair, d *drives.Drive) bool {
	return p != nil && slices.ContainsFunc(f.drives, func(other drives.Drive) bool { return f.couple(p, d, &other) || f.couple(p, &other, d) })
}

// begun reports whether a job has written something, or has a new tape already. It ends with the role
// that its drive had when it began. A job of which nobody can tell counts as begun: one that names no
// tape, such as the test of a drive, and one that adds what a tape lacks.
func (f *fleet) begun(j *gen.Job) bool {
	switch Access(j.Access) {
	case ReadTape:
		return false
	case WriteCopy:
		return true
	case AppendToTape:
		return j.ItemsFixed == 1 || j.TapeIndex != 1
	}
	next := nextTapes(j)
	return j.ItemsFixed == 1 || j.TapeIndex > 1 || len(next) == 0 || f.tapes[next[len(next)-1]] != 0
}

// keeps is mayRun for a job that has the drive. A copy or a rebuild, which does not count its tapes,
// stays in a drive that makes copies, also if that begins no new volumes: otherwise it would ask for
// a tape of another generation than the one that it copies.
func (f *fleet) keeps(d *drives.Drive, j *gen.Job) bool {
	if j.OnlyDrive == "" && Access(j.Access) == WriteNewTape && j.TapeIndex == 0 {
		return d.Role.Allows(drives.Copies) && (f.able(d, j) || !f.someAble(j))
	}
	return f.mayRun(d, j)
}

// stays reports whether a job that waits for a tape has asked for it in the right drive, also with the
// roles that the drives have now.
func (f *fleet) stays(j *gen.Job) bool {
	if p := pairOf(j); p != nil {
		return j.HoldsDrive == 1 && p.Writes != "" || f.asked(p, j)
	}
	own := f.find(j.Drive)
	return own == nil || len(f.drives) < 2 || f.begun(j) || f.keeps(own, j)
}

// asked reports whether the two drives for which a job has asked can still do it together.
func (f *fleet) asked(p *Pair, j *gen.Job) bool {
	reads, wait := j.SecondDrive, waitOf(j)
	switch {
	case wait.Tape == p.Reads:
		reads = cmp.Or(wait.Drive, reads)
	case wait.Also != nil:
		reads = wait.Also.Drive
	}
	w := f.find(j.Drive)
	return w != nil && slices.ContainsFunc(f.drives, func(r drives.Drive) bool {
		return (reads == "" || r.Serial == reads) && f.couple(p, w, &r)
	})
}

// mustLeave reports whether a job that has just done something in a drive needs another one for
// what comes next, because its own cannot do that. The role is the one with which it got the
// drive, or the one of now if the job has not begun to write.
func (f *fleet) mustLeave(j *gen.Job) bool {
	own := f.find(j.Drive)
	if own == nil || len(f.drives) < 2 || j.OnlyDrive == own.Serial || j.SecondDrive != "" {
		return false
	}
	before := *own
	if f.begun(j) {
		before.Role = cmp.Or(drives.Role(j.DriveRole), own.Role)
	} else if f.keeps(own, j) {
		return false
	}
	if f.allows(&before, j) && f.able(&before, j) {
		return false
	}
	return slices.ContainsFunc(f.drives, func(d drives.Drive) bool {
		return d.Serial != own.Serial && f.allows(&d, j) && f.able(&d, j)
	})
}

// needs returns the first job that can still use the tape in a drive, or 0. tape is the number
// of the tape, or "" for one without. It decides in the terms of decide, and is careful: what is
// in doubt needs the tape, because a tape that stays in harms nobody, and one that comes out at
// night stops a job until somebody gets up.
//
//   - A job that holds the drive has it until it ends, whatever it waits for.
//   - A job in the queue that the drive may run gets it in a moment. It can need another tape,
//     and then it ejects this one itself.
//   - Every other job needs the tape if it names it, also while it waits for another drive, is
//     paused or has stopped. Without a drive of its own, it also needs a blank one if it writes
//     a new tape that this drive may write.
//   - A job that is scheduled for later counts only if it begins before a time.
func (f *fleet) needs(jobs []*gen.Job, serial, tape string, blank bool, before time.Time) int64 {
	drive := f.find(serial)
	may := func(j *gen.Job) bool { return drive != nil && (f.mayRun(drive, j) || f.pairs(f.pair(j), drive)) }
	for _, j := range jobs {
		state, free := State(j.State), j.HoldsDrive == 0
		switch {
		case state == Scheduled && !time.Unix(*j.ScheduledAt, 0).Before(before):
		case !free && (j.Drive == serial || j.SecondDrive == serial),
			free && state == Queued && may(j),
			tape != "" && slices.Contains(leftTapes(j), tape),
			free && blank && writesLater(j) && may(j):
			return j.ID
		}
	}
	return 0
}

// soon returns the first job that is scheduled to begin before a time and that the drive may run,
// whatever its tapes are, or 0. Whoever keeps the drive busy for minutes lets such a job go first.
func (f *fleet) soon(jobs []*gen.Job, serial string, before time.Time) int64 {
	drive := f.find(serial)
	for _, j := range jobs {
		if drive != nil && State(j.State) == Scheduled && j.HoldsDrive == 0 && time.Unix(*j.ScheduledAt, 0).Before(before) &&
			(f.mayRun(drive, j) || f.pairs(f.pair(j), drive)) {
			return j.ID
		}
	}
	return 0
}

// oneOf is for NeedsOne. A job that holds a drive needs only that one, its second one and those for
// which it has asked, because it goes on there. For every other job, a drive that may run it can be the one that does.
func (f *fleet) oneOf(jobs []*gen.Job, serials []string, before time.Time) int64 {
	for _, j := range jobs {
		if State(j.State) == Scheduled && !time.Unix(*j.ScheduledAt, 0).Before(before) {
			continue
		}
		may := []string{j.Drive, j.SecondDrive}
		if j.HoldsDrive == 0 {
			may = f.candidates(j)
		} else if w := waitOf(j); w != nil {
			may = append(may, w.Drive)
			if w.Also != nil {
				may = append(may, w.Also.Drive)
			}
		}
		if slices.ContainsFunc(serials, func(s string) bool { return s != "" && slices.Contains(may, s) }) {
			return j.ID
		}
	}
	return 0
}
