package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Overview derives everything from the household.
func (a *App) Overview(context.Context) (app.Overview, error) {
	h := a.home
	var undecided collection.Unassigned // in the order of the mockup
	for _, n := range h.undecided {
		amount := catalog.Amount{Files: n.Totals.Files, Bytes: n.Totals.Bytes}
		undecided.Add(amount)
		undecided.Folders = append(undecided.Folders, collection.UnassignedFolder{Path: n.Path, Whole: true, Amount: &amount})
	}
	return app.Overview{
		Totals: a.Totals(), Collections: len(h.collections), CopyPlaces: h.copyPlaces(), TapeChanges: h.tapeChanges(), MissingCopies: h.missingCopies(),
		Undecided: undecided, FirstDay: h.firstDay(),
		MakesCopies: true, Notifies: true, Ejects: true, ChecksDue: h.checksDue(), NewDrives: h.newDrives(),
	}, nil
}

func (h *household) copyPlaces() []string {
	var names []string
	for _, p := range h.places {
		if slices.ContainsFunc(h.tapes, func(t library.Tape) bool { return t.Copy > 1 && t.Place == p.ID }) {
			names = append(names, p.Name)
		}
	}
	return names
}

// tapeChanges has one for every job in the queue, because each of them writes a tape of
// its own. The times are those of one drive that reads and writes one after the other.
func (h *household) tapeChanges() []app.TapeChange {
	all, _ := h.tapeTimes()
	return all
}

// tapeTimes also says when the jobs are done with their tapes.
func (h *household) tapeTimes() (all []app.TapeChange, ready map[string]time.Duration) {
	ready = map[string]time.Duration{}
	var in time.Duration
	sizes := map[int64]int64{}
	tapes := map[int64][]string{}
	for _, j := range h.jobs {
		tapes[j.ID] = j.Tapes
		if j.State == job.Running {
			in = h.left(j)
			for _, number := range j.Tapes {
				ready[number] = in
			}
		}
		if j.Progress != nil {
			sizes[j.ID] = j.Progress.Total.Bytes
		}
	}
	for _, p := range h.promised {
		c := app.TapeChange{Job: p.job, In: in, Tape: p.tape, Blank: true, Name: h.volumeName(p.collection, p.volume), Copy: p.copy, Trip: h.tripOf(p.tape)}
		if p.copy > 1 {
			c.From = h.copyOf(p.collection, p.volume, 1).Tape
			in += 3 * reading(sizes[p.job]) // it goes through the NAS, and is read back
		} else {
			in += h.writing(sizes[p.job]) + reading(sizes[p.job])
		}
		all, ready[c.Tape] = append(all, c), in
		for _, number := range tapes[p.job] {
			ready[number] = in
		}
	}
	return all, ready
}

// reading is how long the drive reads, as fast as it can.
func reading(bytes int64) time.Duration {
	_, speed := tape.Generation(5).Native()
	return time.Duration(bytes/speed) * time.Second
}

// writing is how long it writes. That is as fast as the job that writes now gets the data
// from the NAS.
func (h *household) writing(bytes int64) time.Duration {
	for _, j := range h.jobs {
		if j.State == job.Running {
			return time.Duration(bytes/j.Progress.Rate) * time.Second
		}
	}
	return reading(bytes)
}

// left is how long a job that writes still needs the drive, with reading back.
func (h *household) left(j job.Job) time.Duration {
	return j.Progress.Remaining + reading(j.Progress.Total.Bytes)
}

// tripOf returns the day on which a tape is going to leave.
func (h *household) tripOf(id string) *time.Time {
	for _, trip := range h.trips {
		for _, t := range trip.Tapes {
			if t.Tape == id && t.ArrivedAt == nil {
				return &trip.Date
			}
		}
	}
	return nil
}

func (h *household) missingCopies() []app.MissingCopy {
	var all []app.MissingCopy
	for _, c := range h.collections {
		for _, v := range h.volumes(c.ID) {
			for _, one := range v.MissingCopies() {
				all = append(all, app.MissingCopy{Name: h.volumeName(c.ID, v.Number), Copy: one.Number, From: v.Copies[0].Tape})
			}
		}
	}
	return all
}

func (h *household) checksDue() []app.CheckDue { return app.DueChecks(h.tapes, h.jobs, h.places) }

func (h *household) newDrives() []app.NewDrive {
	var all []app.NewDrive
	for _, d := range h.drives {
		if d.State != drives.StateNew {
			continue
		}
		one := app.NewDrive{Drive: d}
		for _, other := range h.drives {
			if other.State != drives.StateNew {
				one.Others = append(one.Others, other.Generation)
			}
		}
		for _, t := range h.tapes {
			g := t.Generation
			if !slices.ContainsFunc(one.Tapes, func(u app.DriveUse) bool { return u.Generation == g }) {
				one.Tapes = append(one.Tapes, app.DriveUse{Generation: g, Reads: d.Generation.Reads(g), Writes: d.Generation.Writes(g)})
			}
		}
		all = append(all, one)
	}
	return all
}
