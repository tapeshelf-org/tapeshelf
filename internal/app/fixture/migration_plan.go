package fixture

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// MigrationPlan computes what a newer generation would change. It works in every scenario,
// also without such a drive.
func (a *App) MigrationPlan(_ context.Context, r app.MigrationRequest) (app.MigrationPlan, error) {
	return a.home.migrate(r), nil
}

func (h *household) migrate(r app.MigrationRequest) app.MigrationPlan {
	var p app.MigrationPlan
	oldest := h.oldest()
	for _, g := range tape.Generations {
		if g > oldest {
			p.Generations = append(p.Generations, g)
		}
	}
	if !slices.Contains(p.Generations, r.Generation) {
		r.Generation = h.likeliest(p.Generations, oldest)
	}
	for i, d := range h.drives {
		if d.State != drives.StateGone && slices.Contains(p.Generations, d.Generation) {
			p.Connected = append(p.Connected, d.Generation)
		}
		switch {
		case d.State == drives.StateGone:
		case d.Generation == r.Generation:
			p.Drive = &h.drives[i]
		case d.Generation < r.Generation && d.State != drives.StateNew && (p.OldDrive == nil || d.Generation > p.OldDrive.Generation):
			p.OldDrive = &h.drives[i]
		}
	}
	p.Direct = p.OldDrive != nil && !r.Replace
	r.Staged = r.Staged || !p.Direct
	for _, g := range tape.Generations {
		n := 0
		for _, t := range h.tapes {
			if t.Generation == g && t.Condition == library.OK {
				n++
			}
		}
		if n > 0 && g < r.Generation {
			p.Old = append(p.Old, app.OldGeneration{Generation: g, Tapes: n, Reads: r.Generation.Reads(g), Writes: r.Generation.Writes(g)})
		}
	}
	p.Request = r
	for _, j := range h.jobs {
		if j.State == job.Running {
			p.Source = j.Progress.Rate
		}
	}
	_, speed := r.Generation.Native()
	// A drive can slow down to about a third of its speed. The source needs some margin.
	p.ThroughStaging = p.Source > 0 && p.Source < speed/3*6/5

	p.NextBarcode = barcode(h.newNumbers(1)[0], r.Generation)
	p.Moves = h.moves(p)
	before, after := 0, 0
	for _, m := range p.Moves {
		if m.Usual {
			before, after = before+len(m.Old), after+len(m.New)
		}
		for _, t := range m.Old {
			p.Staging.Needed = max(p.Staging.Needed, t.Usage.Used())
		}
	}
	p.Staging.Dir, p.Staging.Free = "/staging", stagingFree
	p.CanMerge = after < before && (p.Direct || p.Reads())
	if !p.CanMerge {
		p.Request.OldTapes = app.KeepOldTapes
	}
	for _, c := range h.collections {
		p.Collections = append(p.Collections, h.migrating(c, p))
	}
	p.Blank, p.Freed = h.blank, min(h.blank, h.freed(p))
	p.Buy = h.newTapes(p)
	merged := p
	merged.Request.OldTapes = app.MergeTapes
	p.IfMerged = h.newTapes(merged)
	return p
}

// oldest is the generation of the oldest tapes that count, or of the newest drive if there
// are no tapes.
func (h *household) oldest() (g tape.Generation) {
	for _, t := range h.tapes {
		if t.Condition == library.OK && (g == 0 || t.Generation < g) {
			g = t.Generation
		}
	}
	if g == 0 {
		for _, d := range h.drives {
			g = max(g, d.Generation)
		}
	}
	return g
}

// likeliest is the generation of a new drive, or of the newest one, or the newest that
// reads the tapes.
func (h *household) likeliest(possible []tape.Generation, oldest tape.Generation) (g tape.Generation) {
	for _, d := range h.drives {
		if d.State == drives.StateNew && slices.Contains(possible, d.Generation) {
			return d.Generation
		}
		if d.State != drives.StateGone && slices.Contains(possible, d.Generation) {
			g = max(g, d.Generation)
		}
	}
	if g > 0 || len(possible) == 0 {
		return g
	}
	for _, one := range possible {
		if one.Reads(oldest) || g == 0 {
			g = one
		}
	}
	return g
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

// moves designs the new tapes. A volume is never divided, and what waits comes last.
func (h *household) moves(p app.MigrationPlan) []app.Move {
	var all []app.Move
	capacity, speed := p.Request.Generation.Native()
	made := 0
	for _, c := range h.collections {
		m := app.Move{Collection: c.ID, Gone: c.gone, Usual: c.Kind != collection.Snapshot}
		var old int64
		for _, t := range h.tapes {
			if t.Collection == c.ID && t.Copy == 1 && t.Condition == library.OK && t.Generation < p.Request.Generation && t.Usage.Used() > 0 {
				m.Old = append(m.Old, t)
				old += t.Usage.Used()
			}
		}
		slices.SortFunc(m.Old, func(a, b library.Tape) int { return a.Volume - b.Volume })
		m.Usual = m.Usual && len(m.Old) > 0
		m.Chosen = m.Usual
		if p.Request.Move != nil {
			m.Chosen = len(m.Old) > 0 && slices.Contains(p.Request.Move, c.ID)
		}
		for _, t := range m.Old {
			last := len(m.New) - 1
			if last < 0 || m.New[last].Bytes()+t.Usage.Used() > capacity {
				m.New = append(m.New, app.NewTape{Capacity: capacity})
				last++
			}
			m.New[last].Parts = append(m.New[last].Parts, app.TapePart{Tape: t.ID, Volume: t.Volume, Bytes: t.Usage.Used()})
		}
		// The next snapshot begins a chain of its own.
		if last := len(m.New) - 1; last >= 0 && c.Kind != collection.Snapshot && c.waiting.bytes > 0 && m.New[last].Bytes()+c.waiting.bytes <= capacity {
			m.Added = c.waiting.bytes
			m.New[last].Parts = append(m.New[last].Parts, app.TapePart{Bytes: m.Added})
		}
		// Only what is copied gets a number.
		if m.Chosen {
			for i, id := range h.newNumbers(made + len(m.New))[made:] {
				m.New[i].ID, m.New[i].Barcode = id, barcode(id, p.Request.Generation)
			}
			made += len(m.New)
		}
		for i := range m.New {
			first, last := m.New[i].Parts[0].Volume, 0
			for _, part := range m.New[i].Parts {
				last = max(last, part.Volume)
			}
			m.New[i].Name = h.volumeName(c.ID, first)
			if last > first {
				m.New[i].Name += fmt.Sprintf("–%d", last)
			}
		}
		m.Copy = reading(old) + h.writing(m.Added)
		if speed > 0 {
			m.Check = time.Duration(m.Bytes()/speed) * time.Second
		}
		if p.Request.Staged {
			m.Copy += m.Check // written after it was read
		}
		all = append(all, m)
	}
	return all
}

// migrating says what changes for a collection.
func (h *household) migrating(c collected, p app.MigrationPlan) app.MigratingCollection {
	m := app.MigratingCollection{Collection: c.ID, Waiting: c.waiting.bytes, Next: 1}
	var writing int64
	for _, j := range h.jobs {
		if j.Collection == c.ID && j.State == job.Running {
			writing = j.Progress.Total.Bytes
		}
		if j.Collection == c.ID && j.State == job.Scheduled {
			m.Snapshot = j.ScheduledAt
		}
	}
	m.Waiting -= writing
	for _, t := range h.tapes {
		if t.Collection != c.ID || t.Copy != 1 {
			continue
		}
		m.Next = max(m.Next, t.Volume+1)
		if t.Full {
			m.Full++
		} else {
			m.Open, m.Free = &t, t.Usage.Free-writing
		}
	}
	if c.Settings.Archive != nil {
		m.StartAt = c.Settings.Archive.StartVolumeAt
	}
	stays := m.Open != nil && (!p.Request.Replace && p.OldDrive != nil && p.OldDrive.Generation.Writes(m.Open.Generation) || p.Request.Generation.Writes(m.Open.Generation))
	switch {
	case p.Merged(c.ID) != nil:
	case m.Open != nil && c.Kind == collection.Snapshot:
		m.Choice = app.NewChain
		if stays {
			m.Options = []app.MigrationChoice{app.NewChain, app.KeepChain}
		}
	case m.Open != nil:
		m.Choice = app.CloseOpen
		if stays {
			m.Choice, m.Options = app.FinishOpen, []app.MigrationChoice{app.FinishOpen, app.CloseOpen}
		}
	case c.Kind != collection.Snapshot && m.Waiting > 0 && m.Waiting < m.StartAt:
		m.Choice, m.Options = app.StartAtAmount, []app.MigrationChoice{app.StartAtAmount, app.StartNow}
	}
	if wanted := p.Request.Choices[c.ID]; slices.Contains(m.Options, wanted) {
		m.Choice = wanted
	}
	return m
}

// freed is how many tapes of the queue are for new volumes, which go on the new generation.
func (h *household) freed(p app.MigrationPlan) (n int) {
	for _, one := range h.promised {
		if one.copy == 1 && !p.Request.Generation.Writes(h.drives[0].Generation) {
			n++
		}
	}
	return n
}

// newTapes is how many of the new generation are needed now.
func (h *household) newTapes(p app.MigrationPlan) (n int) {
	capacity, _ := p.Request.Generation.Native()
	for _, m := range p.Collections {
		if moved := p.Merged(m.Collection); moved != nil {
			n += len(moved.New)
			continue
		}
		begins := m.Choice == app.StartNow || m.Choice == "" && h.collection(m.Collection).Kind != collection.Snapshot && m.Waiting > 0 ||
			m.Choice == app.CloseOpen && m.Waiting >= m.StartAt
		if begins {
			n += int((m.Waiting + capacity - 1) / capacity)
		}
	}
	return n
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
				one.Drive = d.Serial
			}
		}
		p.OldTapes = append(p.OldTapes, one)
	}
	p.Items, p.Files = total.items, total.files
}
