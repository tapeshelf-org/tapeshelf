package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// The pages "Insert a tape" and "Problems" show what has not happened to the household.
// So this file has a moment that is a few minutes later, and examples of problems, which
// are about its tapes and jobs.

// TapeRequest returns what the job needs. For the first job in the queue it is a few
// minutes later: the job before it is done, and this one waits for a blank tape.
//
//   - Everyday: somebody has inserted T004 by mistake.
//   - Migration: the tape in the drive belongs to another program, so the page asks.
//   - FreshInstall: nothing is in the drive.
//
// In UsedTape, job 1 asks about the tape in the drive now.
func (a *App) TapeRequest(ctx context.Context, id int64) (app.TapeRequest, error) {
	// A household of its own, because the time goes on in it.
	h := households[a.scenario]()
	later := with(a.scenario, h)
	i := slices.IndexFunc(h.jobs, func(j job.Job) bool { return j.ID == id })
	if i < 0 {
		_, err := a.Job(ctx, id)
		return app.TapeRequest{}, err
	}
	r := app.TapeRequest{Job: h.jobs[i], SeveralDrives: len(h.drives) > 1, Blank: &h.blank}
	if r.Job.State.Finished() {
		return r, nil
	}
	want := r.Job.Tapes[0]
	if r.Job.Position == 1 {
		h.passOn(&r, a.scenario)
	}
	if r.Job.Drive != "" {
		r.Drive = &h.drives[0]
	}
	if q := h.question(); q != nil && q.Job.ID == id {
		r.Erase = q.Erase
	}
	for _, j := range h.jobs {
		if j.State == job.Queued && j.ID != id && r.Next == nil {
			r.Next = &j
		}
	}
	var err error
	r.Want, err = later.TapeCase(ctx, want)
	// The labels of the next blank numbers were printed in advance.
	r.Want.Tape.LabelPrinted = r.Want.Tape.LabelPrinted || !a.fresh()
	return r, err
}

// passOn ends the job that runs and gives its drive to the one that comes next.
func (h *household) passOn(r *app.TapeRequest, in Scenario) {
	before, since := h.jobs[0], on(21, 23)
	before.State, before.HoldsDrive, before.Progress, before.FinishedAt = job.Done, false, nil, &since
	before.Steps = slices.Clone(before.Steps)
	for i := range before.Steps {
		before.Steps[i].State = job.StepDone
	}
	j := &r.Job
	j.State, j.Position, j.Drive, j.HoldsDrive, j.StartedAt = job.Waiting, 0, before.Drive, true, &since
	j.Wait = &job.Wait{Reason: job.ReasonBlankTape, Generation: h.drives[0].Generation, Since: since}

	d := &h.drives[0]
	d.State, d.Job, d.Loaded = drives.StateIdle, 0, nil
	p := h.promised[slices.IndexFunc(h.promised, func(p promise) bool { return p.job == j.ID })]
	name := h.volumeName(p.collection, p.volume)
	r.Before, r.Example = &before, true
	r.Notified = &app.Notified{At: on(21, 24), Message: notify.Message{
		Title: "Insert a blank tape", Text: name + " is next. The drive at Home is free.",
	}}
	switch in {
	case Migration:
		h.asks(j)
		r.Erase = foreignQuestion()
	case Everyday:
		h.load("T004", 0)
		// The job has left it in the drive, as job.Another does with a tape of the catalog.
		d.State, j.Wait.WrongTape, j.Wait.WrongNumber = drives.StateIdle, d.Loaded.Cartridge.Volume.Name, d.Loaded.Tape
		j.Wait.Kept = d.Loaded.Cartridge.Cartridge + " " + d.Loaded.Cartridge.Volume.UUID
	}
}

// Problems returns the examples of the mockup. Right after the setup there is
// none, or only what job 1 asks.
func (a *App) Problems(context.Context) (app.Problems, error) {
	h := a.home
	if a.fresh() {
		if q := h.question(); q != nil {
			return app.Problems{All: []app.Problem{*q}}, nil
		}
		return app.Problems{}, nil
	}
	stopped := func(id int64) *job.Job {
		i := slices.IndexFunc(h.jobs, func(j job.Job) bool { return j.ID == id })
		j := h.jobs[i]
		j.State, j.Drive, j.Position = job.Stopped, h.drives[0].Serial, 0
		return &j
	}
	waits := func(id int64) *job.Job {
		j := stopped(id)
		j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonSource, Since: on(19, 40)}
		return j
	}
	const emptied = "/storage/games/retro"
	waiting, onTape := h.collection(retro).waiting, h.contents["T007"]
	first := h.tape("T001")
	p := app.Problems{Examples: true, All: []app.Problem{
		{
			ID: 1, Kind: app.ProblemPowerCut, OpenedAt: on(3, 12), StoppedAt: on(3, 12), SafeUntil: on(2, 58), Job: stopped(57),
			Collection: ps5, Tape: "T008",
		},
		{
			ID: 2, Kind: app.ProblemSource, OpenedAt: on(19, 40), Job: waits(58),
			Collection: family, Tape: h.promised[0].tape, Path: "/storage/home", Why: "/storage/home is a network mount and stopped answering.",
			Items: h.collection(family).waiting.items, ItemsLeft: 28, RetryEvery: 15 * time.Minute, RetryFor: 6 * time.Hour,
		},
		{
			Kind: app.ProblemFolder, OpenedAt: *h.scan.StartedAt, Collection: retro, Path: emptied,
			Scan: &scan.Problem{Path: emptied, Reason: scan.Empty, Deletion: &scan.Deletion{
				Amount:    catalog.Amount{Files: waiting.files + onTape.files, Bytes: waiting.bytes + h.tape("T007").Usage.Used()},
				NotOnTape: catalog.Amount{Files: waiting.files, Bytes: waiting.bytes}, Version: "example",
			}},
		},
		{
			ID: 4, Kind: app.ProblemWriteError, OpenedAt: on(18, 5), Job: stopped(59), Drive: h.drives[0].Serial,
			Collection: retro, Volume: h.volumeName(retro, 2), Tape: h.promised[1].tape, Written: 420 * gb,
			Message: "The drive reported a media error at 420 GB. Everything written so far was read back and is fine. " + h.promised[1].tape + " is closed at 420 GB" +
				" and marked suspect, so it gets a full check before restores rely on it. The rest goes to the next blank tape.",
		},
		{
			ID: 5, Kind: app.ProblemTapeCheck, OpenedAt: on(16, 30), Collection: ps5, Volume: first.Name, Tape: first.ID,
			Check: h.checkFacts(*first), CheckNow: new(h.checkFacts(*first)),
		},
	}}
	for i := range p.All {
		one := &p.All[i]
		one.CollectionName = h.collection(one.Collection).Name
	}
	return p, nil
}

// TapesWithoutEnd returns none, because there are no examples of problems on the Overview.
func (a *App) TapesWithoutEnd(context.Context) ([]app.Problem, error) { return nil, nil }

// NoEnd is a moment of the everyday household in which the power was gone while a job added files to T005. It is
// not in any scenario, and no mockup shows it: tests use it for the pages that say something about it.
func (a *App) NoEnd(ctx context.Context) (library.Tape, app.Problem, error) {
	plan, err := a.RecoveryPlan(ctx, "T005")
	if err != nil {
		return library.Tape{}, app.Problem{}, err
	}
	t, at := plan.Tape, on(20, 15)
	t.Condition, t.State, t.NoEndAt = library.Damaged, library.State(library.Damaged), &at
	return t, app.Problem{
		ID: 6, Kind: app.ProblemTapeNoEnd, OpenedAt: at, Tape: t.ID, Volume: t.Name, Collection: t.Collection, CollectionName: a.home.collection(t.Collection).Name, Damaged: true,
		NoEnd: problem.NoEndFacts{
			FoundAt: at, Counted: true, Files: plan.Files.Files, Bytes: plan.Files.Bytes, OnNASFiles: plan.OnNAS.Files, OnNASBytes: plan.OnNAS.Bytes,
			OnTapesFiles: plan.OnTapes.Files, OnTapesBytes: plan.OnTapes.Bytes, OnlyFiles: plan.Nowhere.Files, OnlyBytes: plan.Nowhere.Bytes,
		},
	}, nil
}

// OnlyCopy is a moment of the everyday household in which job #57 asks whether it may add to T008, because files were
// deleted on the NAS since. It is not in any scenario, and no mockup shows it: tests use it for the card.
func (a *App) OnlyCopy(ctx context.Context) (app.Problem, error) {
	j, err := a.Job(ctx, 57)
	if err != nil {
		return app.Problem{}, err
	}
	t := a.home.tape("T008")
	j.State, j.HoldsDrive = job.Stopped, false
	return app.Problem{
		ID: 7, Kind: app.ProblemOnlyCopy, OpenedAt: on(20, 15), Job: j, Drive: j.Drive, Tape: t.ID, Volume: t.Name, Collection: t.Collection, CollectionName: a.home.collection(t.Collection).Name,
		Message: "T008 has files that exist nowhere else.", OnlyCopy: problem.OnlyCopyFacts{Files: 1_204, Bytes: 82e9},
	}, nil
}

// The actions.

func (a *App) ConfirmDeleted(context.Context, string, string) (scan.Status, error) {
	return scan.Status{}, Refused()
}

func (a *App) ResolveProblem(context.Context, int64, string, string) (app.Problem, error) {
	return app.Problem{}, Refused()
}

func (a *App) CleanDrive(context.Context, string) (*job.Job, error) { return nil, Refused() }
