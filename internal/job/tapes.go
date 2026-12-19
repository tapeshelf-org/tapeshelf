package job

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// TapesInUse returns which unfinished job needs each tape, by the number of the tape.
// Of several jobs it is the first one in the queue. A job that is only scheduled for
// later does not count, because its tape can travel until then.
func TapesInUse(ctx context.Context, q *gen.Queries) (map[string]int64, error) {
	jobs, err := unfinishedJobs(ctx, q)
	if err != nil {
		return nil, err
	}
	needed := map[string]int64{}
	for _, j := range jobs {
		if State(j.State) == Scheduled {
			continue
		}
		var tapes []string
		mustDecode(j.Tapes, &tapes)
		for _, t := range tapes {
			if needed[t] == 0 {
				needed[t] = j.ID
			}
		}
	}
	return needed, nil
}
