package snapshots

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// PageVM is the whole page.
type PageVM struct {
	Shell   layout.ShellVM
	Changed templ.Component

	Name, Intro string
	URL         string // of this page, to load it again
	Take        ui.Action
	// Empty says why there is no chain, with a link to the job that makes the first one.
	Empty     string
	EmptyJobs bool
	Chains    []ChainVM // the newest volume first
	Restore   RestoreVM
	Settings  SettingsVM
	Risk      string // "" if a chain has a copy
}

// ChainVM is the snapshots on one tape.
type ChainVM struct {
	ID         string
	Name       string // of the volume
	Tape, URL  string
	Used       string
	Parts      []PartVM
	PartsLabel string // the bar in words
	Legend     []LegendVM
	Pace       string // only of the tape that the next one goes to
	NextVolume string // after Pace
	Rows       []RowVM
}

// PartKind is the colour of a part of the bar.
type PartKind string

const (
	PartFull    PartKind = "full"
	PartChanges PartKind = "changes"
	PartNext    PartKind = "next"
)

// PartVM is one snapshot in the bar. X and Width are such as "21.47%".
type PartVM struct {
	Kind     PartKind
	X, Width string
	Title    string
}

type LegendVM struct {
	Kind PartKind
	Text string
}

type RowVM struct {
	ID               string
	Day              string
	Full             bool
	Written          string
	Changed, Deleted string
	Files            string
	Restore          string // link to this page with the snapshot in the form
}

// RestoreVM is the form. It leads to the page Restore, which knows the rest.
type RestoreVM struct {
	Collection string
	AsOf       []AsOfVM
	Folders    []string
	Button     string
}

type AsOfVM struct {
	Value, Label string
	Selected     bool
}

type SettingsVM struct {
	URL     string
	Folders []string
	Every   string
	Write   string
	Copies  string
	Before  string // "" for nothing
}

func newPage(c *collection.Collection, all app.Snapshots, tapes []library.Tape, places []library.Place, asOf string, now time.Time) PageVM {
	set := collection.SnapshotSettings{EveryMonths: 1}
	if c.Settings.Snapshot != nil {
		set = *c.Settings.Snapshot
	}
	full := set.Mode == "full"
	every := copy.SnapshotsEvery(format.Count(set.EveryMonths), set.EveryMonths == 1)
	vm := PageVM{
		Name: c.Name, Intro: copy.SnapshotsIntro(every, full), URL: routes.Snapshots(c.ID),
		Take: ui.Action{Label: copy.SnapshotsTake, URL: routes.CollectionSnapshot(c.ID), Target: "#" + changedID, Kind: ui.BtnPrimary, Size: ui.Size44},
		Settings: SettingsVM{
			URL: routes.CollectionSettings(c.ID), Every: every, Write: copy.SnapshotsOnlyChanges, Before: set.PreCommand,
		},
	}
	if asOf != "" {
		vm.URL = routes.SnapshotsAsOf(c.ID, asOf)
	}
	if full {
		vm.Settings.Write = copy.SnapshotsFullEach
	}
	for _, f := range c.Folders {
		vm.Settings.Folders = append(vm.Settings.Folders, f.Path)
	}

	home, away := "", ""
	names := map[string]string{}
	for _, p := range places {
		names[p.ID] = p.Name
		switch {
		case p.HasDrive:
			home = p.Name
		case away == "":
			away = p.Name
		}
	}
	vm.Settings.Copies = newCopies(c, names, home)

	if len(all.Taken) == 0 {
		vm.Empty = copy.SnapshotsFirst
		if len(c.Volumes) > 0 {
			vm.Empty, vm.EmptyJobs = copy.SnapshotsFirstRuns, true
		}
		return vm
	}
	vm.Chains = newChains(c, all, set.EveryMonths, tapes, names, now)
	vm.Restore = newRestore(c, all.Taken, asOf, now)
	if c.Copies < 2 {
		newest := all.Taken[0].Tape
		n := len(chain(all.Taken, newest))
		vm.Risk = copy.SnapshotsIfLost(newest, format.Count(n), n == 1, away)
	}
	return vm
}

// newCopies says how many chains there are, and where.
func newCopies(c *collection.Collection, names map[string]string, home string) string {
	if c.Copies < 2 {
		return copy.SnapshotsOneCopy(home)
	}
	var where []string
	for _, id := range c.CopyPlaces {
		where = append(where, names[id])
	}
	if len(where) == 0 {
		return format.Count(c.Copies)
	}
	return copy.SnapshotsMoreCopies(format.Count(c.Copies), strings.Join(where, ", "))
}

// chain returns the snapshots on one tape, the newest first.
func chain(all []app.Snapshot, tape string) []app.Snapshot {
	return slices.DeleteFunc(slices.Clone(all), func(s app.Snapshot) bool { return s.Tape != tape })
}

// newChains puts the snapshots of each tape together. A second copy is a chain of its
// own. The tape of the newest snapshot also gets the next one.
func newChains(c *collection.Collection, all app.Snapshots, months int, tapes []library.Tape, places map[string]string, now time.Time) []ChainVM {
	var vms []ChainVM
	for _, tape := range tapes {
		taken := chain(all.Taken, tape.ID)
		if len(taken) == 0 {
			continue
		}
		vm := ChainVM{
			ID: "snapshots-" + tape.ID, Name: tape.Name, Tape: tape.ID, URL: routes.Tape(tape.ID),
			Used: copy.SnapshotsUsed(format.BytesOf(tape.Usage.Used(), tape.Usage.Capacity), places[tape.Place]),
		}
		end := int64(0)
		part := func(kind PartKind, size int64, title string) {
			vm.Parts = append(vm.Parts, PartVM{Kind: kind, X: percent(end, tape.Usage.Capacity), Width: percent(size, tape.Usage.Capacity), Title: title})
			end += size
		}
		for _, s := range slices.Backward(taken) {
			day, size := format.Date(s.TakenAt, now), format.Bytes(s.SizeBytes)
			if s.Full {
				part(PartFull, s.SizeBytes, copy.SnapshotsOneFull(day, size))
			} else {
				part(PartChanges, s.SizeBytes, copy.SnapshotsOneChange(day, size))
			}
		}
		vm.Legend = newLegend(taken, now)
		newest := tape.ID == all.Taken[0].Tape
		if next := all.Next; next != nil && newest {
			day := format.Date(next.At, now)
			if all.Room > 0 {
				part(PartNext, next.SizeBytes, copy.SnapshotsNextPart(day, format.Bytes(next.SizeBytes)))
			}
			vm.Legend = append(vm.Legend, LegendVM{PartNext, copy.SnapshotsNext(day, format.RelDate(next.At, now))})
		}
		if all.EachBytes > 0 && newest {
			vm.Pace = pace(all.Room, months)
			vm.NextVolume = fmt.Sprintf("%s Vol. %d", c.LabelName, tape.Volume+1)
		}
		var titles []string
		for _, p := range vm.Parts {
			titles = append(titles, p.Title)
		}
		vm.PartsLabel = strings.Join(titles, "; ")
		for _, s := range taken {
			vm.Rows = append(vm.Rows, newRow(c.ID, s, now))
		}
		vms = append(vms, vm)
	}
	slices.SortStableFunc(vms, func(a, b ChainVM) int {
		newest := func(vm ChainVM) time.Time { return chain(all.Taken, vm.Tape)[0].TakenAt }
		return newest(b).Compare(newest(a))
	})
	return vms
}

// muchRoom is for how many more snapshots nobody needs a number.
const muchRoom = 100

func pace(room, months int) string {
	switch {
	case room > muchRoom:
		return copy.SnapshotsMuchRoom(format.Count(muchRoom))
	case room > 0:
		return copy.SnapshotsRoom(format.CountOf(room, "more snapshot", "more snapshots"), span(room*months))
	}
	return copy.SnapshotsNoRoom
}

func newRow(collection string, s app.Snapshot, now time.Time) RowVM {
	row := RowVM{
		ID: fmt.Sprintf("snapshots-row-%d", s.ID), Day: dayOf(s.TakenAt, now), Full: s.Full, Written: format.Bytes(s.SizeBytes),
		Changed: copy.SnapshotsEverything, Deleted: copy.SnapshotsNothing, Files: format.CountOf(s.Files, "file", "files"),
		Restore: routes.SnapshotsAsOf(collection, stamp(s.TakenAt)) + "#snapshots-restore",
	}
	if s.LeftOut > 0 {
		row.Files += copy.SnapshotsLeftOut(format.Count(s.LeftOut))
	}
	if !s.Full {
		row.Changed = copy.SnapshotsRowChanged(format.Count(s.Changed), format.Count(s.New))
		row.Deleted = copy.SnapshotsRowDeleted(format.Count(s.Deleted))
	}
	return row
}

// newLegend has one entry for the full copies and one for the changes.
func newLegend(taken []app.Snapshot, now time.Time) []LegendVM {
	var legend []LegendVM
	for _, kind := range []PartKind{PartFull, PartChanges} {
		var days []string
		size := int64(0)
		for _, s := range slices.Backward(taken) {
			if s.Full == (kind == PartFull) {
				days = append(days, format.Date(s.TakenAt, now))
				size += s.SizeBytes
			}
		}
		n := len(days)
		if n == 0 {
			continue
		}
		when, each := days[0], format.Bytes(size/int64(n))
		switch {
		case n == 2:
			when = copy.SnapshotsTwoDays(days[0], days[1])
		case n > 2:
			when = copy.SnapshotsDays(format.Count(n), days[0], days[n-1])
		}
		text := copy.SnapshotsOneFull
		switch {
		case kind == PartFull && n > 1:
			text = copy.SnapshotsFulls
		case kind == PartChanges && n > 1:
			text = copy.SnapshotsAllChanges
		case kind == PartChanges:
			text = copy.SnapshotsOneChange
		}
		legend = append(legend, LegendVM{kind, text(when, each)})
	}
	return legend
}

func newRestore(c *collection.Collection, taken []app.Snapshot, asOf string, now time.Time) RestoreVM {
	vm := RestoreVM{Collection: c.ID, Button: copy.SnapshotsRestoreInsert(taken[0].Tape)}
	for _, f := range c.Folders {
		vm.Folders = append(vm.Folders, f.Path+"/")
	}
	several := len(chain(taken, taken[0].Tape)) < len(taken)
	if several {
		vm.Button = copy.SnapshotsRestore // which tape, depends on the choice
	}
	for _, s := range taken {
		one := AsOfVM{Value: stamp(s.TakenAt), Label: dayOf(s.TakenAt, now)}
		one.Selected = one.Value == asOf
		if several {
			one.Label = copy.SnapshotsOnTape(one.Label, s.Tape)
		}
		vm.AsOf = append(vm.AsOf, one)
	}
	return vm
}

// stamp is a time as the API writes it.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// dayOf always has the year, because snapshots are kept for many.
func dayOf(t, now time.Time) string { return t.In(now.Location()).Format("Jan 2, 2006") }

func percent(part, whole int64) string {
	if whole <= 0 {
		return "0%"
	}
	return strconv.FormatFloat(100*float64(part)/float64(whole), 'f', 2, 64) + "%"
}

// span writes a number of months: "9 years", "6 months".
func span(months int) string {
	if months < 12 {
		return format.CountOf(months, "month", "months")
	}
	return format.CountOf((months+6)/12, "year", "years")
}
