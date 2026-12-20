package job

import (
	"cmp"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// The order of all jobs: first those that hold a drive, then those that wait
// without one, the queue, the scheduled ones, those that need the user, and at
// last the finished ones.
const (
	groupHoldsDrive = iota
	groupSkipped
	groupQueue
	groupScheduled
	groupAside
	groupFinished
)

// place is the place of a job in that order, and the position in a paged list.
type place struct {
	Group int   `json:"g"`
	Key   int64 `json:"k"`
	ID    int64 `json:"id"`
}

func placeOf(j *gen.Job) place {
	switch state := State(j.State); {
	case state.Finished():
		// The newest first.
		return place{groupFinished, -*j.FinishedAt, -j.ID}
	case j.HoldsDrive == 1:
		return place{groupHoldsDrive, j.Rank, j.ID}
	case state == Waiting:
		return place{groupSkipped, j.Rank, j.ID}
	case state == Queued:
		return place{groupQueue, j.Rank, j.ID}
	case state == Scheduled:
		return place{groupScheduled, *j.ScheduledAt, j.ID}
	default:
		return place{groupAside, j.Rank, j.ID}
	}
}

func (p place) compare(q place) int {
	return cmp.Or(cmp.Compare(p.Group, q.Group), cmp.Compare(p.Key, q.Key), cmp.Compare(p.ID, q.ID))
}

// sortJobs puts unfinished jobs into their order.
func sortJobs(jobs []*gen.Job) {
	slices.SortFunc(jobs, func(a, b *gen.Job) int { return placeOf(a).compare(placeOf(b)) })
}

// positions numbers the jobs that wait for their turn, from 1: the queue, then
// the scheduled ones. jobs must be sorted.
func positions(jobs []*gen.Job) map[int64]int {
	all := map[int64]int{}
	for _, j := range jobs {
		if g := placeOf(j).Group; g == groupQueue || g == groupScheduled {
			all[j.ID] = len(all) + 1
		}
	}
	return all
}

// driveFor is what next has to know about a drive.
type driveFor struct {
	serial string
	role   drives.Role
}

// next decides which job a drive takes, or nil. jobs are all unfinished jobs in their
// order. look returns what Kind.Look says about a waiting job and this drive; it
// is called only if it matters.
//
//  1. While a job runs on the drive or is paused there, nothing else starts.
//  2. The job that holds the drive goes on when it was resumed, or when what it
//     waits for is there.
//  3. Otherwise a job that was skipped gets the drive when it can go on. If
//     another one waits with the drive, the skipped job must wait for a tape,
//     because that is in the drive for certain then; giveBack is the other one,
//     which returns to its place in the queue.
//  4. If the job that holds the drive must deal with what is there, it is called.
//  5. A free drive takes the first job of the queue that it may run.
//
// The role of a drive counts when it gets a job. A job that holds the drive
// already finishes there, also when the user changes the role meanwhile.
func next(jobs []*gen.Job, drive driveFor, look func(*gen.Job) Sight) (take, giveBack *gen.Job) {
	var holder *gen.Job
	for _, j := range jobs {
		if j.HoldsDrive == 1 && j.Drive == drive.serial {
			holder = j
		}
	}
	sight := NotYet
	if holder != nil {
		switch State(holder.State) {
		case Queued:
			return holder, nil
		case Waiting:
			if sight = look(holder); sight == Right {
				return holder, nil
			}
		default:
			return nil, nil
		}
	}

	for _, j := range jobs {
		skipped := State(j.State) == Waiting && j.HoldsDrive == 0
		if skipped && drive.mayRun(j) && (holder == nil || waitOf(j).Reason.forTape()) && look(j) == Right {
			return j, holder
		}
	}
	if holder != nil {
		if sight == Wrong {
			return holder, nil
		}
		return nil, nil
	}

	for _, j := range jobs {
		if State(j.State) == Queued && j.HoldsDrive == 0 && drive.mayRun(j) {
			return j, nil
		}
	}
	return nil, nil
}

// needs returns the first job that can still use the tape in a drive, or 0. tape is the number
// of the tape, or "" for one without. It decides in the terms of next, and is careful: what is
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
func needs(jobs []*gen.Job, drive driveFor, tape string, blank bool, before time.Time) int64 {
	for _, j := range jobs {
		state, free := State(j.State), j.HoldsDrive == 0
		switch {
		case state == Scheduled && !time.Unix(*j.ScheduledAt, 0).Before(before):
		case !free && j.Drive == drive.serial,
			free && state == Queued && drive.mayRun(j),
			tape != "" && slices.Contains(presentTapes(j), tape),
			free && blank && Access(j.Access) != ReadTape && drive.mayRun(j):
			return j.ID
		}
	}
	return 0
}

// restFor returns how long everybody can rest who has found nothing to do. While a job is in
// the queue or waits, something may happen outside that no event tells.
func restFor(jobs []*gen.Job) time.Duration {
	if slices.ContainsFunc(jobs, func(j *gen.Job) bool { return State(j.State) == Queued || State(j.State) == Waiting }) {
		return pollInterval
	}
	return idleInterval
}

// mayRun reports whether the drive may get the job.
func (d driveFor) mayRun(j *gen.Job) bool {
	if j.OnlyDrive != "" && j.OnlyDrive != d.serial {
		return false
	}
	switch access := Access(j.Access); d.role {
	case drives.RoleAll:
		return true
	case drives.RoleNewVolumes:
		// It also reads, because an old drive next to it cannot read its tapes.
		return access != AppendToTape
	case drives.RoleReadOnly:
		return access == ReadTape
	}
	return false // a new drive, until the user has decided about it
}
