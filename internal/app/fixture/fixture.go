// Package fixture has the sample data of the mockups: the evening of December 18,
// 2026, with job 57 writing to T008. "Working on the design" in AGENTS.md describes
// it. A page gets it in place of app.App through its own interface, in golden tests
// and for `make screenshots`.
//
// So far it has what the page Jobs shows.
package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Now is the time in the mockups.
var Now = time.Date(2026, time.December, 18, 21, 24, 0, 0, time.FixedZone("CET", 60*60))

// Everyday is the household in everyday use. It never changes, so every action is
// refused.
type Everyday struct{}

// Drives has the only drive, which writes to T008.
func (Everyday) Drives() []drives.Drive {
	return []drives.Drive{{
		DriveInfo: tape.DriveInfo{Serial: "HU1234ABCD", Vendor: "HP", Model: "Ultrium 3000", Generation: 5},
		Role:      drives.RoleAll, State: drives.StateBusy, Job: 57,
		Loaded: &drives.Loaded{Tape: "T008", LTFS: true, Cartridge: tape.Tape{
			Generation: 5, Content: tape.ContentVolume, Volume: tape.VolumeInfo{Name: "PS5 Vol. 3"},
		}},
	}}
}

// Jobs lists them in the order of the real queue. All of them fit on one page.
func (Everyday) Jobs(_ context.Context, states []job.State, _ paging.Request) (paging.Page[job.Job], error) {
	all := jobs()
	if len(states) > 0 {
		all = slices.DeleteFunc(all, func(j job.Job) bool { return !slices.Contains(states, j.State) })
	}
	return paging.Page[job.Job]{Items: all}, nil
}

func jobs() []job.Job {
	at := func(month time.Month, day, hour, minute int) *time.Time {
		t := time.Date(2026, month, day, hour, minute, 0, 0, Now.Location())
		return &t
	}
	written := []job.Step{{Name: job.StepPlan, State: job.StepDone}, {Name: job.StepWrite, State: job.StepDone}, {Name: job.StepVerify, State: job.StepDone}}
	finished := func(id int64, title, what string, day *time.Time) job.Job {
		started := day.Add(-2 * time.Hour)
		steps := slices.Clone(written)
		steps[1].Detail = what
		return job.Job{ID: id, Kind: "write", Title: title, State: job.Done, Steps: steps, StartedAt: &started, FinishedAt: day}
	}
	return []job.Job{
		{
			ID: 57, Kind: "write", Title: "PS5: 2 new items → Vol. 3", Collection: "ps5", Tapes: []string{"T008"}, Drive: "HU1234ABCD",
			State: job.Running, HoldsDrive: true, StartedAt: at(time.December, 18, 21, 13),
			Progress: &job.Progress{Done: job.Amount{Bytes: 60e9, Files: 1}, Total: job.Amount{Bytes: 96e9, Files: 2}, Rate: 108e6, Remaining: 333 * time.Second},
			Steps: []job.Step{
				{Name: job.StepPlan, State: job.StepDone, Detail: "2 new items, 96 GB · 1 file already on tape under another name, so catalog only"},
				{Name: job.StepWrite, State: job.StepRunning, Detail: "Item 1 of 2 done, writing the second"},
				{Name: job.StepVerify, State: job.StepPending, Detail: "Every new file is read again from the tape"},
				{Name: job.StepFinalize, State: job.StepPending, Detail: "Manifest and catalog copy on the tape, catalog backup on the NAS"},
			},
		},
		{ID: 58, Kind: "write", Title: "Family archive · Vol. 1 → new tape T010", Collection: "family-archive", State: job.Queued, Position: 1, Tapes: []string{"T010"}, AddedBy: "mikolaj"},
		{ID: 59, Kind: "write", Title: "Retro Games · Vol. 2 → new tape T011", Collection: "retro-games", State: job.Queued, Position: 2, Tapes: []string{"T011"}, Automatic: true},
		{ID: 60, Kind: "copy", Title: "Copy 2 of PS5 Vol. 2 → new tape T106", Collection: "ps5", State: job.Queued, Position: 3, Tapes: []string{"T006", "T106"}, Automatic: true},
		{ID: 61, Kind: "write", Title: "Projects & docs · snapshot", Collection: "projects-docs", State: job.Scheduled, Position: 4, Tapes: []string{"T009"}, Automatic: true, ScheduledAt: at(time.December, 30, 2, 0)},

		finished(56, "Retro Games · Vol. 1", "last 140 GB, tape closed as full", at(time.December, 12, 22, 40)),
		finished(55, "PS5 · Vol. 3", "3 items, 210 GB", at(time.December, 12, 12, 10)),
		finished(54, "PS5 · Vol. 3", "4 items, 260 GB", at(time.November, 28, 20, 15)),
		finished(53, "PS5 · Vol. 3", "40% on Nov 24, until /storage/games was not reachable, and the rest on Nov 25", at(time.November, 25, 9, 30)),
		finished(52, "Check PS4 Vol. 1", "T002 read back, 172 items", at(time.November, 20, 18, 5)),
	}
}

func refused() error {
	return fault.New(fault.Conflict, "This is sample data, so nothing can be changed.")
}

// The actions.

func (Everyday) PauseJob(context.Context, int64) (*job.Job, error)  { return nil, refused() }
func (Everyday) ResumeJob(context.Context, int64) (*job.Job, error) { return nil, refused() }
func (Everyday) CancelJob(context.Context, int64) (*job.Job, error) { return nil, refused() }
func (Everyday) RunJobNow(context.Context, int64) (*job.Job, error) { return nil, refused() }
func (Everyday) RemoveJob(context.Context, int64) error             { return refused() }
func (Everyday) MoveJob(context.Context, int64, job.Direction) (*job.Job, error) {
	return nil, refused()
}
