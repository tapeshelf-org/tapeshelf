package job

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Use says which unfinished job needs a tape. The zero value means that none does.
type Use struct {
	Job int64
	// Rests means that no job works with the tape now or is about to: each one that needs it
	// waits for somebody, is paused or has stopped. So the tape can be given up. The Look of the
	// kind notices that, and its Step goes on without the tape.
	Rests bool
}

// TapesInUse returns which unfinished job needs each tape, by the number of the tape.
// Of several jobs it is the first one in the queue. A job that is only scheduled for
// later does not count, because its tape can travel until then.
func TapesInUse(ctx context.Context, q *gen.Queries) (map[string]Use, error) {
	jobs, err := unfinishedJobs(ctx, q)
	if err != nil {
		return nil, err
	}
	needed := map[string]Use{}
	for _, j := range jobs {
		state := State(j.State)
		if state == Scheduled {
			continue
		}
		rests := state == Waiting || state == Paused || state == Stopped
		for _, t := range tapesOf(j) {
			use, again := needed[t]
			if !again {
				use = Use{j.ID, true}
			}
			use.Rests = use.Rests && rests
			needed[t] = use
		}
	}
	return needed, nil
}

func tapesOf(j *gen.Job) (tapes []string) {
	mustDecode(j.Tapes, &tapes)
	return tapes
}
