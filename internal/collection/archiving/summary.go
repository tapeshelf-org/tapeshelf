package archiving

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// Summaries is what the jobs need from *describing.Service.
type Summaries interface {
	ForWrite(ctx context.Context, id string, job int64, asking func(who string, limit time.Duration)) (describing.Result, error)
}

var errPaused = errors.New("the user wants a pause")

// ask asks the exporter of the collection, once for the job and before it touches a
// tape. Whatever comes of it, the job goes on.
func (w *work) ask(ctx context.Context) (job.Outcome, error) {
	asking, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	type answer struct {
		describing.Result
		err error
	}
	who, done := make(chan func(time.Duration) string, 1), make(chan answer, 1)
	go func() {
		result, err := w.Summaries.ForWrite(asking, w.p.Collection, w.run.ID, func(name string, limit time.Duration) {
			who <- func(since time.Duration) string {
				return fmt.Sprintf("Asking %s, %s of %s", name, clock(since), clock(limit))
			}
		})
		done <- answer{result, err}
	}()
	began := time.Now()
	second := time.NewTicker(time.Second)
	defer second.Stop()
	var detail func(time.Duration) string
	for {
		if detail != nil {
			w.run.Detail(detail(time.Since(began)))
		}
		select {
		case detail = <-who:
		case <-second.C:
			if w.run.PauseRequested() {
				cancel(errPaused)
			}
		case a := <-done:
			switch {
			case ctx.Err() == nil && errors.Is(context.Cause(asking), errPaused):
				if a.err != nil {
					return job.Pause(), nil // and asks again afterwards
				}
			case a.err != nil:
				return job.Outcome{}, a.err
			}
			return w.goesOnWith(a.Result), nil
		}
	}
}

// goesOnWith says what the job goes on with.
func (w *work) goesOnWith(r describing.Result) job.Outcome {
	last := r.Summary
	switch {
	case !r.Asked:
		w.run.Detail("The collection has no exporter any more.")
	case r.Failure != "" && last == nil:
		return job.EndWithWarning(r.Failure + " The job goes on without a summary.")
	case r.Failure != "":
		return job.EndWithWarning(fmt.Sprintf("%s The job goes on with the summary from %s.", r.Failure, day(last.At, time.Now())))
	case last.Entries == 1:
		w.run.Detail("1 " + last.Entry.One + " from " + r.Who)
	default:
		_, many := last.Called()
		w.run.Detail(fmt.Sprintf("%d %s from %s", last.Entries, many, r.Who))
	}
	return job.End()
}

// clock is such as "0:42" and "10:00".
func clock(d time.Duration) string {
	return fmt.Sprintf("%d:%02d", d/time.Minute, d%time.Minute/time.Second)
}

// day is such as "Dec 12", and has the year if it is another one.
func day(at, now time.Time) string {
	if at.Year() != now.Year() {
		return at.Format("Jan 2, 2006")
	}
	return at.Format("Jan 2")
}
