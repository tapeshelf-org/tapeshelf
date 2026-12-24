package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// MigrationPlan says what another generation of tapes would change. It changes nothing and needs no
// such drive. See PlanMigration.
func (a *App) MigrationPlan(ctx context.Context, r MigrationRequest) (MigrationPlan, error) {
	s, err := a.migrationState(ctx)
	if err != nil {
		return MigrationPlan{}, err
	}
	return PlanMigration(s, r), nil
}

func (a *App) migrationState(ctx context.Context) (s MigrationState, err error) {
	s = MigrationState{Drives: a.drives.List(), Writing: map[string]int64{}, Snapshots: map[string]time.Time{}}
	// The version comes first. If something changes before the rest is read, it is too old, and
	// nothing can be applied with it.
	facts, err := a.collections.GenerationFacts(ctx, s.Drives)
	if err != nil {
		return s, err
	}
	s.Version, s.Applied, s.StartNow = facts.Version, facts.Applied, facts.StartNow
	if s.Collections, err = a.collections.List(ctx); err != nil {
		return s, err
	}
	if s.Tapes, err = a.library.Tapes(ctx); err != nil {
		return s, err
	}
	if s.Numbers, err = a.library.FreeNumbers(ctx, len(s.Tapes)+1); err != nil {
		return s, err
	}
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return s, err
	}
	s.Blank = blank.Count
	for _, c := range s.Collections {
		s.Files += c.Statistics.Files + c.Statistics.Gone
	}
	if s.GoneOnTape, err = a.collections.GoneOnTape(ctx); err != nil {
		return s, err
	}
	if s.OnOlder, err = a.library.OnOlder(ctx); err != nil {
		return s, err
	}
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return s, err
	}
	for _, j := range page.Items {
		switch {
		case j.Kind == archiving.SnapshotName && j.State == job.Scheduled:
			s.Snapshots[j.Collection] = *j.ScheduledAt
		case j.Kind == archiving.Name && j.ItemsFixed && j.Progress != nil && appends(j, s.Tapes):
			s.Writing[j.Collection] = j.Progress.Total.Bytes
		}
	}
	if a.copies != nil {
		s.Staging.Dir = a.copies.StagingDir
		if s.Staging.Free, err = a.copies.FreeRoom(); err != nil {
			s.Staging.Free = 0 // nothing can be written there
		}
	}
	s.Source, err = a.sourceSpeed(ctx, s.Drives)
	return s, err
}

// appends says whether a job writes to a tape that has files already.
func appends(j job.Job, tapes []library.Tape) bool {
	if len(j.Tapes) == 0 {
		return false
	}
	last := j.Tapes[len(j.Tapes)-1]
	for _, t := range tapes {
		if t.ID == last {
			return t.WrittenAt != nil && !t.Full
		}
	}
	return false
}

// sourceSpeed returns how fast the folders give files, as far as writing has shown it, or 0. If the
// drive was the one that limited it, nobody knows how fast they are.
func (a *App) sourceSpeed(ctx context.Context, all []drives.Drive) (fastest int64, err error) {
	for _, d := range drives.ChosenOf(all) {
		rates, err := a.jobs.Rates(ctx, d.Serial)
		if err != nil {
			return 0, err
		}
		rate := rates[job.Pass{Kind: collection.WriteJob, Step: job.StepWrite}]
		if limited(rate, d.Generation) {
			return 0, nil
		}
		fastest = max(fastest, rate)
	}
	return fastest, nil
}

// limited says whether it was the drive that limited a rate of writing: its own speed is hardly ever
// reached to the last percent.
func limited(rate int64, g tape.Generation) bool {
	_, best := g.Native()
	return rate >= best/10*9
}

// ApplyMigration stores what somebody has chosen in a plan, and lets a connected drive of its
// generation begin the new volumes if it does not yet. All of it is one transaction. version is
// MigrationPlan.Version of what was seen. If the library has changed so that the choices mean
// something else, nothing is stored.
//
// It can be called again with other choices: what has not begun follows them. docs/product.md,
// "Drive changes and migration", says what happens to the jobs.
func (a *App) ApplyMigration(ctx context.Context, r MigrationRequest, version string) (MigrationPlan, error) {
	refuse := func(format string, args ...any) (MigrationPlan, error) {
		return MigrationPlan{}, fault.New(fault.Conflict, format, args...)
	}
	if version == "" {
		return MigrationPlan{}, fault.Invalid("version", "is required. Send the version that you read.")
	}
	s, err := a.migrationState(ctx)
	if err != nil {
		return MigrationPlan{}, err
	}
	if s.Version != version {
		return MigrationPlan{}, collection.ErrGenerationChanged(s.Version)
	}
	p := PlanMigration(s, r)
	if len(p.Generations) == 0 {
		return refuse("Your tapes are of the newest generation that tapeshelf knows, so there is nothing to apply.")
	}
	if r.Generation != 0 && r.Generation != p.Request.Generation {
		return MigrationPlan{}, fault.Invalid("generation", "must be one that is newer than your oldest tape.")
	}
	to := p.Request.Generation.Printed()
	if p.Drive == nil {
		return refuse("No %s drive is connected, so there is nothing to apply yet.", to)
	}
	for id, choice := range r.Choices {
		if now, ok := p.Request.Choices[id]; choice != "" && (!ok || now != choice) {
			f := fault.Invalid("choices", "")
			f.Message = "The choice " + string(choice) + " is not possible for the collection " + id + "."
			return MigrationPlan{}, f
		}
	}
	replaces := p.Request.Replace || p.OldDrive == nil
	if begins := a.beginsVolumes(*p.Drive, replaces); !begins {
		return refuse("The %s drive %s begins no new volumes, because of its role or because of a newer drive. Change the roles in Settings › Drives first.", to, p.Drive.Serial)
	}

	write := a.collections.Choosing(a.library, a.drives.List, choicesOf(p, s))
	switch {
	case p.Request.Replace && p.OldDrive != nil || !p.Drive.Chosen() && p.OldDrive == nil:
		_, err = a.drives.Choose(p.Drive.Serial, func(c drives.Change, store drives.Store) error {
			return a.jobs.TakeOver(ctx, c, write.Checked(a.library.TakingOver(c.To.Generation, writer(c), write.Stored(store))))
		})
	case !p.Drive.Chosen():
		_, err = a.drives.Add(p.Drive.Serial, func(c drives.Addition, store drives.Store) error {
			before, after := writers(append(c.With, c.To), c.Roles)
			return a.jobs.ChangeRoles(ctx, a.library.WritingNow(after, before, write.Before(store)))
		})
	default:
		err = write.Alone(ctx)
	}
	if err != nil {
		return MigrationPlan{}, err
	}
	if !write.Publish() { // somebody else was faster with the same drive
		return MigrationPlan{}, a.migrationChanged(ctx)
	}
	if err := a.followChoices(ctx, job.Queued, job.Scheduled, job.Waiting); err != nil {
		return MigrationPlan{}, err
	}
	return a.MigrationPlan(ctx, MigrationRequest{Generation: p.Request.Generation, Replace: p.Request.Replace})
}

func (a *App) migrationChanged(ctx context.Context) error {
	s, err := a.migrationState(ctx)
	if err != nil {
		return err
	}
	return collection.ErrGenerationChanged(s.Version)
}

// beginsVolumes says whether new volumes go to a drive once it has its role.
func (a *App) beginsVolumes(d drives.Drive, replaces bool) bool {
	if replaces {
		return true
	}
	role := d.Role
	var with []drives.Drive
	for _, other := range drives.ChosenOf(a.drives.List()) {
		if other.Serial != d.Serial && other.Role.Allows(drives.NewVolumes) {
			with = append(with, other)
		}
	}
	for _, other := range with {
		if other.Generation > d.Generation {
			return false
		}
	}
	return role == "" || role.Allows(drives.NewVolumes)
}

// choicesOf returns what a plan stores: which open tapes get nothing new any more, and which volumes
// begin now. Where nobody has a choice, the drives decide alone, so nothing is marked there: if the
// old drive comes back, its tapes go on.
func choicesOf(p MigrationPlan, s MigrationState) collection.GenerationChoices {
	set := collection.GenerationChoices{Generation: p.Request.Generation, Version: p.Version, Leaving: map[string]bool{}, StartNow: map[string]bool{}}
	for i, c := range p.Collections {
		choice := MigrationChoice("")
		if len(c.Options) > 0 {
			choice = c.Choice
		}
		set.StartNow[c.Collection] = choice == StartNow
		if c.Open == nil || c.Open.Generation >= p.Request.Generation {
			continue // it has begun on the new tapes already
		}
		chain := s.Collections[i].Kind == collection.Snapshot
		for _, t := range s.Tapes {
			// The second and third copies of a chain are chains of their own.
			if t.Collection == c.Collection && t.Condition == library.OK && !t.Full && (t.Copy == 1 || chain) && t.Generation < p.Request.Generation {
				set.Leaving[t.ID] = choice == CloseOpen || choice == NewChain
			}
		}
	}
	return set
}

// followChoices brings the jobs in some states up to date that have not begun. The choices or the roles
// are stored already, and a job looks at them when it begins, so one that cannot follow now is no error.
func (a *App) followChoices(ctx context.Context, states ...job.State) error {
	page, err := a.jobs.List(ctx, states, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return err
	}
	for _, j := range page.Items {
		if j.ItemsFixed || !slices.Contains([]string{archiving.Name, archiving.SnapshotName, archiving.SnapshotCopyName}, j.Kind) {
			continue
		}
		err := a.jobs.LookAgain(ctx, j.ID)
		if _, refused := errors.AsType[*fault.Error](err); err != nil && !refused {
			return err
		}
	}
	return nil
}
