package fixture

import (
	"cmp"
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// FirstPlan is the plan as the setup shows it, before anybody takes a tape from the shelf.
// The fresh install is one evening later, when the drive has the first one.
func (a *App) FirstPlan(context.Context) (app.FirstPlan, error) {
	p := a.home.firstPlan()
	p.Blank, p.Begun = p.Have(), 0
	return p, nil
}

// ChangePlan is refused, as every other action.
func (a *App) ChangePlan(context.Context, string, []string, *[]string) (app.FirstPlan, error) {
	return app.FirstPlan{}, Refused()
}
func (a *App) ResetPlan(context.Context) (app.FirstPlan, error) { return app.FirstPlan{}, Refused() }
func (a *App) HideChecklist(context.Context) error              { return Refused() }

// firstPlan has the collections of which nothing is on tape yet, in the order of their jobs.
func (h *household) firstPlan() app.FirstPlan {
	p := app.FirstPlan{Suggested: true, Version: "demo", Generation: h.drives[0].Generation, FullWrite: h.writing(lto5), FullRead: reading(lto5), Blank: h.blank}
	turn := map[string]int64{} // the first job of each collection
	for _, j := range slices.Backward(h.jobs) {
		turn[j.Collection] = j.ID
	}
	for _, c := range h.collections {
		if c.Statistics.OnTapeBytes > 0 || c.State == collection.Stopped {
			continue
		}
		volumes := h.volumes(c.ID)
		row := app.FirstPlanRow{
			Collection: c.ID, Bytes: c.waiting.bytes, Tapes: len(volumes),
			Write: h.writing(c.waiting.bytes), Read: reading(c.waiting.bytes),
		}
		if c.State == collection.Later {
			p.Later = append(p.Later, row)
			continue
		}
		p.Order = append(p.Order, row)
		for _, v := range volumes {
			if v.State != library.VolumePlanned {
				p.Begun++
			}
		}
	}
	slices.SortStableFunc(p.Order, func(a, b app.FirstPlanRow) int { return cmp.Compare(turn[a.Collection], turn[b.Collection]) })
	return p
}

// firstDay is there until something counts as on tape.
func (h *household) firstDay() *app.FirstDay {
	if slices.ContainsFunc(h.collections, func(c collected) bool { return c.Statistics.OnTapeBytes > 0 }) {
		return nil
	}
	d := &app.FirstDay{
		Plan: h.firstPlan(), Tested: h.tested,
		LabelsPrinted: !slices.ContainsFunc(h.tapes, func(t library.Tape) bool { return !t.LabelPrinted }),
	}
	d.Left = d.Plan.Time()
	for _, j := range h.jobs {
		if j.State == job.Running {
			d.Left += h.left(j) - h.writing(j.Progress.Total.Bytes) - reading(j.Progress.Total.Bytes)
		}
	}
	return d
}
