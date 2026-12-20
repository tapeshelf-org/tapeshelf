package job

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// This file is about a job that uses two drives at once: one writes, and the other one only reads.
// docs/product.md, "A copy with two drives", has the rules for the user.
//
// Such a job gets both drives in one transaction or none, and gives them back together. So no job
// that has a drive ever waits for another one, and two jobs cannot wait for each other. Only for
// a drive that has just disappeared it keeps the other one, for at most grace: after a restart or
// a loose cable it goes on, and its tapes are still inside.
//
// While it waits for tapes, it has no drive at all.

// Pair says what a job does with two drives.
type Pair struct {
	// Reads is the number of the tape that the second drive reads. Writes is that of the tape in
	// the first one, or "" as long as it is a blank one. Least is the oldest generation of a blank
	// one that has enough room.
	Reads  string          `json:"reads"`
	Writes string          `json:"writes,omitempty"`
	Least  tape.Generation `json:"least,omitempty"`
	// AloneIn is the only drive that can do the job alone, or "" for any. See Pairer.Alone.
	AloneIn string `json:"alone_in,omitempty"`
}

// InDrive is a drive and what is in it.
type InDrive struct {
	Info   tape.DriveInfo
	Status tape.Status
}

// Pairer is a part of a Kind whose jobs can have a Pair.
//
// A step of such a job finds both drives in Run.Drive and Run.Second. Without the second one, the
// engine has decided for good that the job goes on with one drive: Run.Second is nil from then on.
type Pairer interface {
	// LookAtBoth is Look for a job that waits for tapes in two drives and has none of them. Right
	// means that both are there. After Wrong, the engine calls Step with both drives if nobody
	// else needs them, so that it can eject a tape.
	LookAtBoth(ctx context.Context, job Record, writes, reads InDrive) (Sight, error)
	// Alone says whether the job can go on with one drive now. The engine asks when the other one
	// works for another job or is gone.
	Alone(ctx context.Context, job Record) (bool, error)
}

// InBoth changes WaitFor for a job that waits for tapes in two drives. The tape of the wait belongs
// in the drive with a serial number, and also is what is missing in the other drive, or nil. The job
// keeps none of the drives meanwhile.
func (o Outcome) InBoth(drive string, also *Wanted) Outcome {
	o = o.Aside()
	if o.wait.Aside {
		o.wait.Drive, o.wait.Also = drive, also
	}
	return o
}

// SecondGone is an error of the second drive that is tape.ErrDriveGone for the job. The engine
// deals with it as with that of the first one.
type SecondGone struct{ Err error }

func (e SecondGone) Error() string { return "the second drive: " + e.Err.Error() }

// Unwrap returns both errors, because the drive may also have stopped to answer in another way.
func (e SecondGone) Unwrap() []error { return []error{tape.ErrDriveGone, e.Err} }

// grace is how long a job keeps one drive while the other one is gone.
const grace = 5 * time.Minute

func pairOf(j *gen.Job) *Pair {
	if j.Pair == nil {
		return nil
	}
	p := &Pair{}
	mustDecode(*j.Pair, p)
	return p
}

// eyes are what a decision needs to know besides the drives and the jobs. Each of them is called
// only if it matters.
type eyes struct {
	now time.Time
	// look is what Kind.Look says about the drive, and both what Pairer.LookAtBoth says about it
	// and the drive that reads.
	look func(*gen.Job) Sight
	both func(j *gen.Job, reads string) Sight
	// alone is Pairer.Alone.
	alone func(*gen.Job) bool
}

// decision is what a drive does next.
type decision struct {
	take *gen.Job // nil for nothing
	// second is the drive that reads for the job, or "". If it could use two, it goes on with one
	// for good then.
	second string
	// giveBack are the jobs that waited with the drives.
	giveBack []*gen.Job
}

// pair returns the pair of a job if there are drives for it, also if one is switched off now.
// Otherwise the job is like any other one.
func (f *fleet) pair(j *gen.Job) *Pair {
	p := pairOf(j)
	if p == nil || !slices.ContainsFunc(f.drives, func(w drives.Drive) bool {
		return f.fits(&w, j) && slices.ContainsFunc(f.drives, func(r drives.Drive) bool { return f.couple(p, &w, &r) })
	}) {
		return nil
	}
	return p
}

// writer returns the serial number of the newest drive that could write for two if its role allowed
// that, or "".
func (f *fleet) writer(p *Pair) (serial string) {
	newest := p.Least
	for _, d := range f.drives {
		if d.Generation >= newest {
			serial, newest = d.Serial, d.Generation
		}
	}
	return serial
}

func (f *fleet) couple(p *Pair, writes, reads *drives.Drive) bool {
	return drives.Couple(*writes, *reads, f.tapes[p.Reads], f.tapes[p.Writes], p.Least)
}

// apart reports whether no two of the drives that the caller still counts on can do the job.
func (f *fleet) apart(p *Pair, counts func(*drives.Drive) bool) bool {
	for i := range f.drives {
		for k := range f.drives {
			if w, r := &f.drives[i], &f.drives[k]; f.couple(p, w, r) && counts(w) && counts(r) {
				return false
			}
		}
	}
	return true
}

// crossed reports whether the tapes are in the drives the other way round, and that is fine too.
func (f *fleet) crossed(p *Pair, writes, reads *drives.Drive) bool {
	return f.couple(p, reads, writes) && (loadedWith(writes, []string{p.Reads}) || holdsCopy(p, reads))
}

// holdsCopy reports whether the tape that is written is in a drive.
func holdsCopy(p *Pair, d *drives.Drive) bool {
	if p.Writes == "" {
		return hasBlank(d)
	}
	return loadedWith(d, []string{p.Writes})
}

// silent reports whether a drive has not said yet what it is doing, as after a restart, or is in
// the hands of a person. That is over soon.
func silent(d *drives.Drive) bool { return d.State == drives.StateBusy && d.Job == 0 }

// answers reports whether a drive is there and can be used by a job.
func answers(d *drives.Drive) bool { return d != nil && d.State != drives.StateGone && !silent(d) }

// bestCouple returns the drives on which a job starts best, or nil if no two of them are for it. The
// tapes that are inside decide first. Then the copy is written as a single drive would do it: by the
// one that finishes old tapes, and otherwise by the newest one.
func (f *fleet) bestCouple(free []*drives.Drive, p *Pair) (writes, reads *drives.Drive) {
	type two struct{ w, r *drives.Drive }
	var all []two
	for _, w := range free {
		for _, r := range free {
			if f.couple(p, w, r) {
				all = append(all, two{w, r})
			}
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	not := func(good bool) int {
		if good {
			return 0
		}
		return 1
	}
	best := slices.MinFunc(all, func(a, b two) int {
		return cmp.Or(
			cmp.Compare(not(loadedWith(a.r, []string{p.Reads})), not(loadedWith(b.r, []string{p.Reads}))),
			cmp.Compare(not(holdsCopy(p, a.w)), not(holdsCopy(p, b.w))),
			cmp.Compare(not(a.w.Role == drives.RoleFinishVolumes), not(b.w.Role == drives.RoleFinishVolumes)),
			cmp.Compare(b.w.Generation, a.w.Generation), cmp.Compare(a.r.Generation, b.r.Generation))
	})
	return best.w, best.r
}

// alone returns a job as it is with one drive.
func (p *Pair) alone(j *gen.Job) *gen.Job {
	one := *j
	one.OnlyDrive, one.Pair = p.AloneIn, nil
	return &one
}

// goesOn is for a job that waits without a drive and needs two. It decides whether the job goes on
// with this one as the drive that writes, or alone in it. holder is the job that waits here for a
// tape of its own, or nil.
func (f *fleet) goesOn(jobs []*gen.Job, j *gen.Job, p *Pair, drive *drives.Drive, holder *gen.Job, see eyes) decision {
	wait := waitOf(j)
	for i := range f.drives {
		reads := &f.drives[i]
		if !f.couple(p, drive, reads) || f.crossed(p, drive, reads) || !answers(reads) {
			continue
		}
		other := holderOf(jobs, reads.Serial)
		if wait.Reason == ReasonDrive && other == nil || wait.Reason.forTape() && onlyWaits(other) && see.both(j, reads.Serial) == Right {
			d := decision{take: j, second: reads.Serial}
			for _, waits := range []*gen.Job{holder, other} {
				if waits != nil {
					d.giveBack = append(d.giveBack, waits)
				}
			}
			return d
		}
	}
	// The original is here, and nobody knows when another drive has time.
	late := see.now.Sub(wait.Since) >= grace
	counts := func(d *drives.Drive) bool {
		if d.State == drives.StateGone {
			return !late
		}
		return onlyWaits(holderOf(jobs, d.Serial))
	}
	if loadedWith(drive, []string{p.Reads}) && f.apart(p, counts) && f.mayRun(drive, p.alone(j)) && see.alone(j) {
		d := decision{take: j}
		if holder != nil {
			d.giveBack = []*gen.Job{holder}
		}
		return d
	}
	return decision{}
}

// onlyWaits reports whether a job with a drive, or nil, makes room for another one whose tape was
// inserted.
func onlyWaits(j *gen.Job) bool {
	return j == nil || State(j.State) == Waiting && j.SecondDrive == "" && waitOf(j).Reason.forTape()
}

// clears is for a drive that nobody needs: if a job waits for tapes in two drives and finds a wrong
// one there, its step ejects that.
func (f *fleet) clears(jobs []*gen.Job, drive *drives.Drive, see eyes) decision {
	for _, j := range jobs {
		p := f.pair(j)
		if p == nil || State(j.State) != Waiting || j.HoldsDrive == 1 || !waitOf(j).Reason.forTape() {
			continue
		}
		for i := range f.drives {
			reads := &f.drives[i]
			if !f.couple(p, drive, reads) || f.crossed(p, drive, reads) || !answers(reads) || holderOf(jobs, reads.Serial) != nil {
				continue
			}
			if otherWay(p, waitOf(j), drive, reads) && answers(drive) && f.couple(p, reads, drive) {
				continue // the user was told to use them the other way round
			}
			if f.assign(jobs, reads, see).take == nil && see.both(j, reads.Serial) == Wrong {
				return decision{take: j, second: reads.Serial}
			}
		}
	}
	return decision{}
}

// otherWay reports whether the job has asked for its tapes in these drives, but the other way round.
func otherWay(p *Pair, wait *Wait, writes, reads *drives.Drive) bool {
	if wait.Tape == p.Reads {
		return wait.Drive == writes.Serial
	}
	return wait.Drive == reads.Serial
}

// leaves reports whether a job that waits with a drive must leave the tape inside, because another
// job waits for it and for one in another drive.
func (f *fleet) leaves(jobs []*gen.Job, drive *drives.Drive) bool {
	return drive != nil && slices.ContainsFunc(jobs, func(j *gen.Job) bool {
		p := f.pair(j)
		return p != nil && State(j.State) == Waiting && j.HoldsDrive == 0 && loadedWith(drive, []string{p.Reads, p.Writes})
	})
}

// held is a second drive in the hands of a worker. It is given back before the worker gives back its
// own one, as soon as the job does not need it any more.
type held struct {
	drive tape.Drive
	done  chan struct{} // closed when it is not needed any more
	over  chan struct{} // closed when somebody else can have it
	once  sync.Once
}

// hold takes a second drive. One that is gone is no error: the step notices that, and knows what the
// job was about to do with it.
func (w *worker) hold(ctx context.Context, serial string, job int64) (*held, error) {
	h := &held{done: make(chan struct{}), over: make(chan struct{})}
	taken := make(chan error, 1)
	go func() {
		defer close(h.over)
		err := w.drives.Use(ctx, serial, job, func(d tape.Drive) error {
			h.drive = d
			taken <- nil
			<-h.done
			return nil
		})
		if h.drive == nil {
			taken <- err
		}
	}()
	err := <-taken
	if errors.Is(err, tape.ErrDriveGone) {
		h.drive = absent{tape.DriveInfo{Serial: serial}}
		for _, d := range w.drives.List() {
			if d.Serial == serial {
				h.drive = absent{d.DriveInfo}
			}
		}
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	return h, nil
}

// giveBack does nothing for nil, and the second time.
func (h *held) giveBack() {
	if h == nil {
		return
	}
	h.once.Do(func() { close(h.done) })
	<-h.over
}

// absent is a drive that is gone.
type absent struct{ info tape.DriveInfo }

var _ tape.Drive = absent{}

func (a absent) Info() tape.DriveInfo { return a.info }

func (a absent) Status(context.Context) (tape.Status, error) {
	return tape.Status{}, tape.ErrDriveGone
}

func (a absent) Load(context.Context) error { return tape.ErrDriveGone }

func (a absent) Eject() error { return tape.ErrDriveGone }

func (a absent) Format(context.Context, tape.FormatOptions) error { return tape.ErrDriveGone }

func (a absent) Erase(context.Context, string) error { return tape.ErrDriveGone }

func (a absent) Mount(context.Context, tape.MountMode) (tape.Volume, error) {
	return nil, tape.ErrDriveGone
}
