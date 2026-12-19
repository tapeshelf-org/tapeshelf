package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Overview derives everything from the household.
func (a *App) Overview(context.Context) (app.Overview, error) {
	h := a.home
	return app.Overview{
		Totals: a.Totals(), CopyPlaces: h.copyPlaces(), TapeChanges: h.tapeChanges(), MissingCopies: h.missingCopies(),
		ChecksDue: h.checksDue(), Undecided: slices.Clone(h.undecided), NewDrives: h.newDrives(),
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
	_, speed := tape.Generation(5).Native()
	reading := func(bytes int64) time.Duration { return time.Duration(bytes/speed) * time.Second }

	var in time.Duration
	rate := speed
	waiting := map[string]int64{} // what no job has taken yet, by collection
	for _, c := range h.collections {
		waiting[c.ID] = c.waiting.bytes
	}
	for _, j := range h.jobs {
		if j.State == job.Running {
			rate = j.Progress.Rate
			in = j.Progress.Remaining + reading(j.Progress.Total.Bytes)
			waiting[j.Collection] -= j.Progress.Total.Bytes
		}
	}
	var all []app.TapeChange
	for _, p := range h.promised {
		c := app.TapeChange{Job: p.job, In: in, Tape: p.tape, Blank: true, Name: h.volumeName(p.collection, p.volume), Copy: p.copy, Trip: h.tripOf(p.tape)}
		if p.copy > 1 {
			c.From = h.copyOf(p.collection, p.volume, 1).Tape
			in += 3 * reading(h.tape(c.From).Usage.Used()) // it goes through the NAS, and is read back
		} else {
			bytes := min(waiting[p.collection], lto5)
			waiting[p.collection] -= bytes
			in += time.Duration(bytes/rate)*time.Second + reading(bytes)
		}
		all = append(all, c)
	}
	return all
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
			for _, one := range v.Copies {
				if v.State == library.VolumeClosed && one.State == library.CopyPlanned {
					all = append(all, app.MissingCopy{Name: h.volumeName(c.ID, v.Number), Copy: one.Number, From: v.Copies[0].Tape})
				}
			}
		}
	}
	return all
}

func (h *household) checksDue() []library.Tape {
	return slices.DeleteFunc(slices.Clone(h.tapes), func(t library.Tape) bool { return t.State != library.StateCheckDue })
}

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
