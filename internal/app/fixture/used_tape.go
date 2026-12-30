package fixture

import (
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// usedTape is the household of the fresh install a few minutes earlier, with a tape from another
// program in the drive. Job 1 asks about it and has written nothing. The tape that it was meant to
// begin with is still on the shelf.
func usedTape() *household {
	h := firstEvening()
	h.tapes, h.blank = nil, h.blank+1
	j := &h.jobs[0]
	h.promised = slices.Insert(h.promised, 0, promise{job: j.ID, tape: j.Tapes[0], collection: j.Collection, volume: 1, copy: 1})
	j.Progress = nil
	j.Steps = slices.Clone(j.Steps)
	for i := range j.Steps {
		switch j.Steps[i].Name {
		case job.StepPlan:
		case job.StepFormat:
			j.Steps[i].State, j.Steps[i].Detail = job.StepRunning, foreignQuestion().Text()
		default:
			j.Steps[i].State = job.StepPending
		}
	}
	h.asks(j)
	return h.finish()
}

// asks makes a job wait for an answer about a tape from another program in the first drive.
func (h *household) asks(j *job.Job) {
	d, q := &h.drives[0], foreignQuestion()
	since := *j.StartedAt
	j.State, j.Problem = job.Waiting, new(int64(6))
	j.Wait = &job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape, Generation: d.Generation, Problem: *j.Problem, Since: since}
	d.State, d.Job = drives.StateIdle, 0
	d.Loaded = &drives.Loaded{LTFS: true, Foreign: true, Stay: q.Stay, Cartridge: tape.Tape{
		Cartridge: q.Cartridge, Generation: q.Generation, Content: tape.ContentVolume, Volume: tape.VolumeInfo{UUID: q.UUID, Name: q.Name},
	}}
}

// foreignQuestion is what a job asks about a tape from another program.
func foreignQuestion() *blanktape.Question {
	return &blanktape.Question{
		Cartridge: "HP-S2619057714", Content: tape.ContentVolume.String(), UUID: "0d1c0000-0000-4000-8000-000000000001", Stay: "example",
		Name: "Old backups", Generation: 5,
		Found: &blanktape.Found{Files: 18_204, Bytes: 812 * gb, Folders: []string{"2016", "2017", "laptop"}},
	}
}

// question is the problem that a job waits for, or nil.
func (h *household) question() *app.Problem {
	i := slices.IndexFunc(h.jobs, func(j job.Job) bool { return j.Problem != nil })
	if i < 0 {
		return nil
	}
	j := h.jobs[i]
	return &app.Problem{
		ID: *j.Problem, Kind: app.ProblemErase, OpenedAt: j.Wait.Since, Job: &j, Drive: j.Drive, Message: foreignQuestion().Text(), Erase: foreignQuestion(),
		Collection: j.Collection, CollectionName: h.collection(j.Collection).Name,
	}
}

// fresh says that nothing is on tape yet, so that nobody has chosen, printed or restored anything.
func (a *App) fresh() bool { return a.scenario == FreshInstall || a.scenario == UsedTape }
