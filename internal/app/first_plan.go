package app

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// FirstPlan is the first archive: which collection goes on tape in which order, and how
// many tapes that takes. The setup shows it, and Overview on the first day.
//
// What a collection takes comes from the package plan. Everything that depends on the
// order, or on what is kept for Later, is computed by the methods, so a collection that
// goes to Later is out of every number.
type FirstPlan struct {
	// Order has the collections in the order of writing. The first tape gets the first one.
	Order []FirstPlanRow
	// Later are those for which no tape is planned yet. Nothing here counts them.
	Later []FirstPlanRow
	// Suggested means that Order is the one that tapeshelf has suggested.
	Suggested bool
	// Version is for ChangePlan, which refuses a change of a plan that somebody has changed
	// in the meantime.
	Version string
	// Generation is that of the new tapes, or 0 if no drive writes one. Then nobody knows
	// how many tapes it takes, or how long.
	Generation tape.Generation
	// FullWrite and FullRead are how long it takes to write a full tape and to read it back.
	FullWrite, FullRead time.Duration
	// Calibrate is how long the drives measure the new tapes of the plan before their first
	// use, which only LTO-9 needs; see tape.Generation.Calibration.
	Calibrate time.Duration
	// Blank are the tapes on the shelf, as the user has counted them. NotCounted means that
	// nobody has, and then Blank is 0.
	Blank      int
	NotCounted bool
	// InDrives are the blank tapes that are in a drive, which are there for certain.
	InDrives int
	// Begun is how many tapes of the plan were taken from the shelf already.
	Begun int
}

// FirstPlanRow is a collection in the plan.
type FirstPlanRow struct {
	Collection string
	Bytes      int64 // that are written
	Tapes      int   // new ones, also those that have begun
	// Missing is how much more has to wait before tapeshelf begins the first tape by itself,
	// or 0.
	Missing int64
	Write   time.Duration
	Read    time.Duration // to compare everything with its checksum afterwards
	Split   bool          // a file is larger than a tape, so it is on several
	// TooLarge is how many items no tape has room for, and that are not written.
	TooLarge int
}

// spareTapes is how many blank tapes there should be when everything is written: what is
// new needs one sooner or later.
const spareTapes = 1

// Bytes returns how much is written.
func (p FirstPlan) Bytes() (sum int64) {
	for _, r := range p.Order {
		sum += r.Bytes
	}
	return sum
}

// Needed returns how many tapes the plan takes, with those that have begun.
func (p FirstPlan) Needed() (sum int) {
	for _, r := range p.Order {
		sum += r.Tapes
	}
	return sum
}

// Time returns how long the drive works for the whole plan.
func (p FirstPlan) Time() time.Duration {
	sum := p.Calibrate
	for _, r := range p.Order {
		sum += r.Write + r.Read
	}
	return sum
}

// Tapes returns which tapes of the plan, counted from 1, a row of Order gets. Both are 0 if
// it gets none. A tape never has two collections.
func (p FirstPlan) Tapes(row int) (first, last int) {
	for _, r := range p.Order[:row] {
		last += r.Tapes
	}
	if p.Order[row].Tapes == 0 {
		return 0, 0
	}
	return last + 1, last + p.Order[row].Tapes
}

// Have returns how many tapes there are for the plan: on the shelf, and begun.
func (p FirstPlan) Have() int { return max(p.Blank, p.InDrives) + p.Begun }

// Labelled returns how many of the tapes that are there get a label, which are those of the
// plan.
func (p FirstPlan) Labelled() int { return min(p.Have(), p.Needed()) }

// Missing returns how many more tapes it takes to write everything.
func (p FirstPlan) Missing() int { return TapesToBuy(p.Needed(), p.Have(), 0) }

// Spare returns how many of ToBuy are for what is new later.
func (p FirstPlan) Spare() int { return p.ToBuy() - p.Missing() }

// ToBuy returns Missing, and a tape to spare if none would be left. A plan that needs no
// tape needs no spare one either.
func (p FirstPlan) ToBuy() int { return TapesToBuy(p.Needed(), p.Have(), spareTapes) }

// FirstDay is for Overview between the end of the setup and the first tape that is
// complete, whatever becomes of that tape later. docs/product.md, "Setup and first day", has the rule.
type FirstDay struct {
	Plan FirstPlan
	// Left is how long the drive still works for the plan.
	Left time.Duration
	// Hidden means that the user does not want to see the list of what is left to do.
	Hidden bool
	// Tested is the channel through which a test message got, or "" if none did.
	Tested notify.Channel
	// LabelsPrinted means that the tapes that are there have labels.
	LabelsPrinted bool
}

// Checklist returns what is done and what is left. Without a plan for a tape there is nothing to
// label or to buy.
func (d FirstDay) Checklist() []Check {
	list := []Check{{CheckNotifications, d.Tested != ""}}
	p := d.Plan
	if p.Needed() == 0 {
		return list
	}
	if p.Labelled() > 0 {
		list = append(list, Check{CheckLabels, d.LabelsPrinted})
	}
	return append(list, Check{CheckBlankTapes, p.ToBuy() == 0})
}

// FirstPlan returns the plan for the first archive. See collection.FirstArchive.
func (a *App) FirstPlan(ctx context.Context) (FirstPlan, error) {
	tapes := collection.TapesFor(a.drives.List())
	first, err := a.collections.FirstArchive(ctx, tapes)
	if err != nil {
		return FirstPlan{}, err
	}
	_, speed := tapes.New.Native()
	full := atSpeed(plan.Capacity(tapes.New), speed)
	p := FirstPlan{
		Suggested: first.Suggested, Version: first.Version, Generation: tapes.New,
		FullWrite: full, FullRead: full, Blank: orZero(first.Blank.Count), NotCounted: first.Blank.Count == nil, InDrives: tapes.Blank,
	}
	row := func(r collection.FirstRow) FirstPlanRow {
		pass := atSpeed(r.Writes, speed)
		return FirstPlanRow{Collection: r.Collection, Bytes: r.Bytes, Tapes: r.Tapes, Missing: r.Missing, Write: pass, Read: pass, Split: r.Split, TooLarge: r.TooLarge}
	}
	for _, r := range first.Order {
		p.Order = append(p.Order, row(r))
		p.Begun += r.Begun
	}
	for _, r := range first.Later {
		p.Later = append(p.Later, row(r))
	}
	p.Calibrate = calibrating(tapes.New, p.Needed()-p.Begun-p.InDrives)
	return p, nil
}

// calibrating is how long a drive usually measures some new tapes, one after the other. One
// that is in a drive already, or was used before, does not need it.
func calibrating(g tape.Generation, tapes int) time.Duration {
	usual, _ := g.Calibration()
	return usual * time.Duration(max(tapes, 0))
}

// atSpeed is how long a drive takes for an amount at best, in bytes per second.
func atSpeed(bytes, speed int64) time.Duration {
	if speed == 0 {
		return 0
	}
	return time.Duration(bytes/speed) * time.Second
}

// ChangePlan stores another order of the first archive. See
// collection.Collections.ChangeFirstArchive.
func (a *App) ChangePlan(ctx context.Context, version string, order []string, later *[]string) (FirstPlan, error) {
	if err := a.collections.ChangeFirstArchive(ctx, version, order, later); err != nil {
		return FirstPlan{}, err
	}
	return a.FirstPlan(ctx)
}

// ResetPlan brings back the suggested order, with nothing kept for later.
func (a *App) ResetPlan(ctx context.Context) (FirstPlan, error) {
	if err := a.collections.ResetFirstArchive(ctx); err != nil {
		return FirstPlan{}, err
	}
	return a.FirstPlan(ctx)
}

// FirstDay returns what Overview needs from the end of the setup until the first tape is
// complete, or nil before and afterwards.
func (a *App) FirstDay(ctx context.Context) (*FirstDay, error) {
	d, err := a.firstDay(ctx)
	if d == nil || err != nil {
		return nil, err
	}
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	for _, j := range page.Items {
		for _, r := range d.Plan.Order {
			if r.Collection == j.Collection {
				d.Left -= passed(j, d.Plan.Generation)
			}
		}
	}
	d.Left = max(d.Left, 0)
	return d, nil
}

// firstDay is FirstDay with the time for the whole plan in Left. The Checklist needs no more.
func (a *App) firstDay(ctx context.Context) (*FirstDay, error) {
	if done, err := a.setup.Done(ctx); err != nil || !done {
		return nil, err
	}
	all, err := a.collections.List(ctx)
	if err != nil {
		return nil, err
	}
	if anyComplete(all) || slices.ContainsFunc(all, func(c collection.Collection) bool { return c.Statistics.OnTapeBytes > 0 }) {
		return nil, nil
	}
	// It does not come back when all tapes are lost.
	if had, err := a.library.HadTapes(ctx); err != nil || had {
		return nil, err
	}
	p, err := a.FirstPlan(ctx)
	if err != nil {
		return nil, err
	}
	state, err := a.setup.State(ctx)
	if err != nil {
		return nil, err
	}
	d := &FirstDay{Plan: p, Left: p.Time(), Hidden: state.ChecklistHidden, Tested: state.Tested}
	d.LabelsPrinted, err = a.library.HaveLabels(ctx, p.Labelled()-p.Begun)
	return d, err
}

// passed is how much of the time in the plan a job has used up: one pass for what it has
// written, and another one for what it has read back. A step that is done was for
// everything.
func passed(j job.Job, g tape.Generation) (sum time.Duration) {
	if j.Progress == nil {
		return 0
	}
	_, speed := g.Native()
	for _, s := range j.Steps {
		switch {
		case s.Name != job.StepWrite && s.Name != job.StepVerify:
		case s.State == job.StepDone:
			sum += atSpeed(j.Progress.Total.Bytes, speed)
		case s.State == job.StepRunning:
			sum += atSpeed(j.Progress.Done.Bytes, speed)
		}
	}
	return sum
}

// HideChecklist closes the list on Overview of what is left to do after the setup.
func (a *App) HideChecklist(ctx context.Context) error { return a.setup.HideChecklist(ctx) }
