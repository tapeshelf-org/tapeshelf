package app

import (
	"context"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
)

// Setback is a problem that has held up a job and that the job got over, so it has finished
// later than it could have. Whether a tape may be erased is a question like which tape to
// insert, so that is none.
type Setback struct {
	Kind ProblemKind
	Tape string            // the number of the tape that it was about, or ""
	Path string            // the folder of ProblemSource
	Gone problem.GoneFacts // of ProblemDriveGone
	// From is when the problem began, and Until when it was over or somebody has answered.
	From, Until time.Time
}

// JobSetbacks returns those of some jobs in their order, by the number of the job.
func (a *App) JobSetbacks(ctx context.Context, jobs []job.Job) (map[int64][]Setback, error) {
	var ids []int64
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	all, err := problem.OfJobs(ctx, a.store.Read(), ids)
	if err != nil {
		return nil, err
	}
	setbacks := map[int64][]Setback{}
	for id, problems := range all {
		for _, p := range problems {
			if p.Kind == problem.Erase {
				continue
			}
			s := Setback{Kind: ProblemKind(p.Kind), Tape: p.Tape, From: p.OpenedAt, Until: *p.ResolvedAt}
			if p.Kind == problem.DriveGone {
				if err := p.Facts(&s.Gone); err != nil {
					return nil, err
				}
			}
			if p.Kind == problem.Source {
				var facts problem.SourceFacts
				if err := p.Facts(&facts); err != nil {
					return nil, err
				}
				s.Path = facts.Path
			}
			setbacks[id] = append(setbacks[id], s)
		}
	}
	return setbacks, nil
}
