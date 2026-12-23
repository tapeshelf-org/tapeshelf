package fixture

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// MigrationPlan says what a newer generation would change. It works in every scenario, also without
// such a drive.
func (a *App) MigrationPlan(_ context.Context, r app.MigrationRequest) (app.MigrationPlan, error) {
	return a.home.migrate(r), nil
}

// ApplyMigration is refused, as every other action.
func (a *App) ApplyMigration(context.Context, app.MigrationRequest, string) (app.MigrationPlan, error) {
	return app.MigrationPlan{}, Refused()
}

// MoveCollection is refused too.
func (a *App) MoveCollection(context.Context, string) (*job.Job, error) { return nil, Refused() }

// ReplaceTapes is refused too, and so is RetireTape.
func (a *App) ReplaceTapes(context.Context, int64, rebuilding.Replacement) ([]library.Tape, error) {
	return nil, Refused()
}

func (a *App) RetireTape(context.Context, string, library.Disposition, library.Discarded) (library.Tape, error) {
	return library.Tape{}, Refused()
}

// MayGiveUp is refused for every tape, because no tape of the household has taken the place of another one.
func (a *App) MayGiveUp(ctx context.Context, id string) (library.GivingUp, error) {
	t, err := a.Tape(ctx, id)
	return library.GivingUp{Tape: t, Refused: library.NotOld}, err
}

func (a *App) BeforeGivingUp(ctx context.Context, id string) (app.GivingUp, error) {
	g, err := a.MayGiveUp(ctx, id)
	return app.GivingUp{GivingUp: g}, err
}

func (a *App) GiveUpTape(context.Context, string, int64, int64) (library.Tape, error) {
	return library.Tape{}, Refused()
}

// migrate collects what the household has, and leaves the rest to app.
func (h *household) migrate(r app.MigrationRequest) app.MigrationPlan {
	s := app.MigrationState{
		Drives: h.drives, Tapes: h.tapes, Writing: map[string]int64{}, Snapshots: map[string]time.Time{}, Version: "demo",
		Blank: &h.blank, Staging: app.Staging{Dir: stagingDir, Free: h.stagingFree()}, Numbers: h.newNumbers(len(h.tapes) + 1),
		GoneOnTape: map[string]int64{},
	}
	for _, c := range h.collections {
		c.Volumes = h.volumes(c.ID)
		s.Collections = append(s.Collections, c.Collection)
		s.Files += c.Statistics.Files
		s.GoneOnTape[c.ID] = c.gone // every tape of the household counts
	}
	for _, j := range h.jobs {
		switch j.State {
		case job.Running:
			s.Source, s.Writing[j.Collection] = j.Progress.Rate, j.Progress.Total.Bytes
		case job.Scheduled:
			s.Snapshots[j.Collection] = *j.ScheduledAt
		}
	}
	return app.PlanMigration(s, r)
}

// newNumbers are the numbers that the next new tapes get.
func (h *household) newNumbers(count int) (all []string) {
	for n := 1; len(all) < count; n++ {
		id := fmt.Sprintf("T%03d", n)
		taken := slices.ContainsFunc(h.tapes, func(t library.Tape) bool { return t.ID == id }) ||
			slices.ContainsFunc(h.promised, func(p promise) bool { return p.tape == id })
		if !taken {
			all = append(all, id)
		}
	}
	return all
}

// MigrationMove returns how far the move of a collection is. In the scenario Migration,
// nothing has begun on the day of the mockups. So PS5 is an example from some weeks later:
// its new tape was read back and compared, and nobody has pressed Replace yet. The other
// collections are as they are at that time.
func (a *App) MigrationMove(_ context.Context, id string) (app.MoveProgress, error) {
	h := a.home
	if !slices.ContainsFunc(h.collections, func(c collected) bool { return c.ID == id }) {
		return app.MoveProgress{}, noCollection(id)
	}
	if a.scenario != Migration {
		p := h.migrate(app.MigrationRequest{})
		return progress(p, id), nil
	}

	h = migration()
	h.copyFromQueue("T106")
	p := h.migrate(app.MigrationRequest{})
	for i := range p.Moves {
		if p.Moves[i].Collection == ps5 {
			p.Moves[i].Job = h.copied(p.Moves[i], p.Drive.Serial)
		}
	}
	all := progress(p, id)
	all.Example = true
	if id == ps5 {
		h.checked(&all)
	}
	return all, nil
}

func progress(p app.MigrationPlan, id string) app.MoveProgress {
	all := app.MoveProgress{Generation: p.Request.Generation}
	if p.OldDrive != nil {
		all.Marker = p.OldDrive.Generation
	}
	for _, m := range p.Moves {
		if m.Collection == id {
			all.Move = m
		}
		if m.Chosen {
			all.All = append(all.All, m)
		}
	}
	return all
}

// copyFromQueue does what a job in the queue is going to do: it makes a second copy.
func (h *household) copyFromQueue(id string) {
	i := slices.IndexFunc(h.promised, func(p promise) bool { return p.tape == id })
	p := h.promised[i]
	h.promised = slices.Delete(h.promised, i, i+1)
	h.jobs = slices.DeleteFunc(h.jobs, func(j job.Job) bool { return j.ID == p.job })
	used := h.tape(h.copyOf(p.collection, p.volume, 1).Tape).Usage.Used()
	fill(h.write(id, p.collection, p.volume, p.copy, home, used, Now), Now)
}

// copied is the job that has copied and checked a collection. The times are those of the
// mockup.
func (h *household) copied(m app.Move, drive string) *job.Job {
	copying, checking := 8*time.Hour+40*time.Minute, 4*time.Hour+5*time.Minute
	end := Now
	checked := end.Add(-checking)
	begun := checked.Add(-copying)
	j := &job.Job{
		ID: 62, Kind: "migrate", Title: "Move " + h.collection(m.Collection).Name, Collection: m.Collection, Drive: drive,
		State: job.Done, AddedBy: user, CreatedAt: begun, StartedAt: &begun, FinishedAt: &end,
		Steps: []job.Step{
			{Name: job.StepPlan, State: job.StepDone}, {Name: job.StepFormat, State: job.StepDone},
			{Name: job.StepWrite, State: job.StepDone, StartedAt: &begun, FinishedAt: &checked},
			{Name: job.StepVerify, State: job.StepDone, StartedAt: &checked, FinishedAt: &end},
			{Name: job.StepFinalize, State: job.StepDone},
		},
	}
	for _, t := range m.Old {
		j.Tapes = append(j.Tapes, t.ID)
	}
	for _, t := range m.New {
		j.Tapes = append(j.Tapes, t.ID)
	}
	return j
}

// checked adds what is known after the check. An old tape becomes a second copy where the
// collection wants one and there is none.
func (h *household) checked(p *app.MoveProgress) {
	c := h.collection(p.Collection)
	p.FromNAS = []app.Unreadable{{Tape: "T001", Files: 2}}
	total := c.waiting
	for _, t := range p.Old {
		total = total.plus(h.contents[t.ID])
		one := app.OldTape{Tape: t}
		switch second := h.copyOf(c.ID, t.Volume, 2); {
		case second.State == library.CopyWritten:
			one.Copy = second.Tape
		case c.Copies > 1:
			one.KeepAs = 2
		}
		for _, d := range h.drives {
			if d.Loaded != nil && d.Loaded.Tape == t.ID {
				one.Drive, one.In = d.Serial, d.Generation
			}
		}
		p.OldTapes = append(p.OldTapes, one)
	}
	p.Items, p.Files = total.items, total.files
}
