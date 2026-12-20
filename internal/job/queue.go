package job

import (
	"cmp"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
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

// restFor returns how long everybody can rest who has found nothing to do. While a job is in
// the queue or waits, something may happen outside that no event tells.
func restFor(jobs []*gen.Job) time.Duration {
	if slices.ContainsFunc(jobs, func(j *gen.Job) bool { return State(j.State) == Queued || State(j.State) == Waiting }) {
		return pollInterval
	}
	return idleInterval
}
