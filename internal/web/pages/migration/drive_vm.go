package migration

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// DrivePageVM is the page about a new drive.
type DrivePageVM struct {
	Shell   layout.ShellVM
	Changed templ.Component // the fragment
	Form    DriveFormVM
	Footer  FooterVM
}

// DriveFormVM is everything that depends on the choices.
type DriveFormVM struct {
	Header      ui.HeaderProps
	Generations []OptionVM // none if there is no newer generation
	Drives      DrivesVM
	Tiles       []TileVM
	To          string // the name of the new generation
	Rows        []RowVM
	Old         OldVM
	// Kept are choices of the other page, which must not get lost.
	Kept []HiddenVM
}

// OptionVM is an entry of a <select>.
type OptionVM struct {
	Value, Label string
	Chosen       bool
}

// HiddenVM is a value of the form that the page does not show.
type HiddenVM struct{ Name, Value string }

// DrivesVM asks which drives stay. It is empty if there is only one.
type DrivesVM struct {
	Choices []ui.ChoiceProps
	IfOne   string
	Points  []PointVM
}

// PointVM is a consequence.
type PointVM struct {
	Text string
	Warn bool
}

// TileVM is a number with something smaller next to it.
type TileVM struct {
	Label, Value, Small, Note string
	Warn                      bool
}

// RowVM is what changes for a collection. Without options, State says why.
type RowVM struct {
	Name, Now, With string
	Stripe          ui.Fill
	Field, Label    string
	Options         []OptionVM
	State           string
	Note            string
}

// OldVM asks what happens to the old tapes. It is empty if there are none.
type OldVM struct {
	Title, Text string
	Choices     []ui.ChoiceProps
	TapesURL    string // the page with the new tapes
}

// FooterVM is the end of both pages.
type FooterVM struct {
	ID   string
	Back ui.Link
	Text string
	// Next leads to the next page, and Do is what changes something. One of them may be
	// empty.
	Next ui.Link
	Do   ui.Action
}

const (
	footerID    = "migration-footer"
	driveFormID = "migration-drive"
	tapesFormID = "migration-tapes"
)

func newDrive(d data, now time.Time) DrivePageVM {
	p := d.plan
	to := format.Generation(p.Request.Generation)
	vm := DrivePageVM{Footer: FooterVM{ID: footerID, Back: ui.Link{Label: copy.MigrationToDrives, Href: routes.SettingsDrives()}}}
	back := ui.Link{Label: copy.SettingsDrives, Href: routes.SettingsDrives()}
	if len(p.Generations) == 0 {
		vm.Form = DriveFormVM{Header: ui.HeaderProps{Back: back, Title: copy.MigrationNoNewer, Sub: copy.MigrationNoNewerNote}}
		return vm
	}
	f := DriveFormVM{
		Header: ui.HeaderProps{Back: back, Title: copy.MigrationTitle(to), Sub: copy.MigrationWhatIf(to)}, To: to,
		Drives: newDrives(d), Tiles: newTiles(d), Old: newOld(d),
	}
	switch {
	case p.AppliedAt != nil:
		f.Header.Sub = copy.MigrationApplied(format.Date(*p.AppliedAt, now))
	case p.Drive != nil:
		old := ""
		if p.OldDrive != nil {
			old = format.Generation(p.OldDrive.Generation)
		}
		f.Header.Sub = copy.MigrationFound(strings.TrimSpace(p.Drive.Vendor+" "+p.Drive.Model), old, to, p.Drive.State == drives.StateNew)
	}
	for _, g := range p.Generations {
		f.Generations = append(f.Generations, OptionVM{
			Value: strconv.Itoa(int(g)), Label: copy.MigrationOption(format.Generation(g), capacity(g), slices.Contains(p.Connected, g)), Chosen: g == p.Request.Generation,
		})
	}
	for _, m := range p.Collections {
		f.Rows = append(f.Rows, newRow(d, m, now))
	}
	f.Kept = kept(d.asked, fieldMove, fieldChosen, fieldFrom)
	vm.Form = f

	if p.OldDrive != nil {
		vm.Footer.Back.Label = copy.MigrationOldOnly(format.Generation(p.OldDrive.Generation))
	}
	vm.Footer.Text = copy.MigrationNeedsNothing
	if p.Buy > 0 {
		chain := slices.ContainsFunc(p.Collections, func(m app.MigratingCollection) bool {
			return m.Begins > 0 && d.collections[m.Collection].Kind == collection.Snapshot
		})
		vm.Footer.Text = copy.MigrationNeeds(format.CountOf(p.Buy, "blank "+to+" tape", "blank "+to+" tapes"), chain)
	}
	if p.Drive == nil {
		vm.Footer.Text += ". " + copy.MigrationNoDrive(to)
		return vm
	}
	vm.Footer.Do = ui.Action{Label: copy.MigrationApply, URL: routes.MigrationApply(), Name: "version", Value: p.Version, Key: "plan", Target: "#" + changedID, Form: driveFormID, Kind: ui.BtnPrimary, Size: ui.Size40}
	if p.AppliedAt != nil {
		vm.Footer.Do.Label = copy.MigrationApplyAgain
	}
	return vm
}

// kept returns the named fields of what was asked for.
func kept(r app.MigrationRequest, fields ...string) (all []HiddenVM) {
	q := address(r)
	for _, name := range slices.Sorted(maps.Keys(q)) {
		for _, value := range q[name] {
			if slices.ContainsFunc(fields, func(f string) bool { return name == f || f == fieldChoice && strings.HasPrefix(name, f) }) {
				all = append(all, HiddenVM{name, value})
			}
		}
	}
	return all
}

// capacity writes the nominal size of a tape as it is printed on the box: "6 TB".
func capacity(g tape.Generation) string {
	size, _ := g.Native()
	number, unit, _ := strings.Cut(format.Bytes(size), " ")
	return strings.TrimSuffix(strings.TrimRight(number, "0"), ".") + " " + unit
}

// oldName is the generation of the old tapes, or the newest if there are several.
func oldName(p app.MigrationPlan) string {
	if len(p.Old) > 0 {
		return format.Generation(p.Old[len(p.Old)-1].Generation)
	}
	if p.OldDrive != nil {
		return format.Generation(p.OldDrive.Generation)
	}
	return ""
}

// oldTapes counts them: "11 LTO-5 tapes", or "14 LTO-5 and LTO-6 tapes".
func oldTapes(p app.MigrationPlan) string {
	n := 0
	var names []string
	for _, g := range p.Old {
		n += g.Tapes
		names = append(names, format.Generation(g.Generation))
	}
	name := copy.And(names...)
	return format.CountOf(n, name+" tape", name+" tapes")
}

func volume(n int) string { return "Vol. " + strconv.Itoa(n) }

func (d data) name(id string) string {
	if c, ok := d.collections[id]; ok {
		return c.Name
	}
	return id
}

func newDrives(d data) (vm DrivesVM) {
	p := d.plan
	if p.OldDrive == nil {
		return vm
	}
	to, old := format.Generation(p.Request.Generation), format.Generation(p.OldDrive.Generation)
	vm.Choices = []ui.ChoiceProps{
		{Radio: true, Name: fieldDrives, Value: "keep", Title: copy.MigrationBoth, Note: copy.MigrationBothNote(old), Card: true, Checked: !p.Request.Replace},
		{Radio: true, Name: fieldDrives, Value: replace, Title: copy.MigrationOne(to), Note: copy.MigrationOneNote, Card: true, Checked: p.Request.Replace},
	}
	vm.IfOne = copy.MigrationIfOne(to)
	say := func(text string) { vm.Points = append(vm.Points, PointVM{Text: text}) }
	if len(p.Old) > 0 && !p.Reads() {
		vm.Points = append(vm.Points, PointVM{copy.MigrationStopsReading(to, old), true})
	}
	if p.Writes() {
		if len(p.Old) > 0 {
			say(copy.MigrationKeepsWriting(to, old))
		}
	} else {
		if p.Reads() {
			say(copy.MigrationReadOnly(old))
		}
		for _, m := range p.Collections {
			switch {
			case m.Open == nil || m.Open.Generation >= p.Request.Generation:
			case !p.Request.Generation.Reads(m.Open.Generation):
				say(copy.MigrationStays(m.Open.Name, m.Open.ID, format.Generation(m.Open.Generation), to))
			case d.collections[m.Collection].Kind == collection.Snapshot:
				say(copy.MigrationChainEnds(d.name(m.Collection), m.Open.ID, to))
			default:
				say(copy.MigrationCloses(m.Open.Name, m.Open.ID, format.Bytes(m.Free), volume(m.Next), to))
			}
		}
		if p.Uncopied > 0 {
			vm.Points = append(vm.Points, PointVM{copy.MigrationUncopied(format.CountOf(p.Uncopied, "copy", "copies"), p.Uncopied == 1), true})
		}
		if p.Blank > 0 && p.BlankOf == p.OldDrive.Generation {
			say(copy.MigrationBlankOld(format.CountOf(p.Blank, "blank "+old+" tape", "blank "+old+" tapes"), old))
		}
	}
	if len(p.Old) > 0 && p.Reads() {
		say(copy.MigrationKeepsReading(to))
	}
	return vm
}

func newTiles(d data) (tiles []TileVM) {
	p := d.plan
	g, to := p.Request.Generation, format.Generation(p.Request.Generation)
	size := TileVM{Label: copy.MigrationPerTape, Value: capacity(g), Note: copy.MigrationLabels(p.NextBarcode[len(p.NextBarcode)-2:], p.NextBarcode)}
	if p.OldDrive != nil {
		size.Small = copy.MigrationWas(capacity(p.OldDrive.Generation))
	}
	tiles = append(tiles, size)

	if len(p.Old) > 0 {
		old := oldName(p)
		one := TileVM{Label: copy.MigrationYours(oldTapes(p)), Value: copy.MigrationReadable, Small: copy.MigrationNotWritable, Note: copy.MigrationOldReadOnly(to, old, !p.Request.Replace && p.OldDrive != nil)}
		switch {
		case !p.Reads():
			one.Value, one.Small, one.Warn, one.Note = copy.MigrationUnreadable, "", true, copy.MigrationOldUnreadable(to, old, !p.Request.Replace && p.OldDrive != nil)
		case p.Writes():
			one.Small, one.Note = copy.MigrationWritable, copy.MigrationOldWritable(to)
		}
		tiles = append(tiles, one)
	}

	_, rate := g.Native()
	speed := TileVM{Label: copy.MigrationSpeed, Value: format.Rate(rate), Note: copy.MigrationSpeedOpen, Warn: p.ThroughStaging}
	if p.ThroughStaging {
		speed.Note = copy.MigrationTooSlow(format.Rate(p.Source), to, format.Rate(g.Slowest()))
	} else if p.Source > 0 {
		speed.Note = copy.MigrationFastEnough(format.Rate(p.Source))
	}
	tiles = append(tiles, speed)

	blank := TileVM{Label: copy.MigrationBlank, Value: copy.MigrationBuyNothing}
	if p.Buy > 0 {
		blank.Value = copy.MigrationBuy(format.Count(p.Buy), to)
	}
	merged := ""
	if p.CanMerge && p.Request.OldTapes == app.KeepOldTapes {
		merged = format.Count(p.IfMerged)
	}
	blank.Note = copy.MigrationBuyNote(begins(d), merged)
	if p.BuyOld > 0 && p.OldDrive != nil {
		old := format.Generation(p.OldDrive.Generation)
		blank.Note += ". " + copy.MigrationBuyOld(format.CountOf(p.BuyOld, old+" tape", old+" tapes"))
	}
	if p.Freed > 0 && p.OldDrive != nil {
		old := format.Generation(p.OldDrive.Generation)
		freed := format.Count(p.Freed)
		if p.Freed == p.Blank {
			freed = ""
		}
		blank.Note += ". " + copy.MigrationFrees(freed, format.CountOf(p.Blank, "blank "+old+" tape", "blank "+old+" tapes"))
	}
	return append(tiles, blank)
}

// begins returns what the new tapes are for.
func begins(d data) (tapes []string) {
	copies := d.plan.Needed // the rest of them
	for _, m := range d.plan.Collections {
		if moved := d.plan.Merged(m.Collection); moved != nil {
			for _, t := range moved.New {
				tapes = append(tapes, t.Name)
			}
			copies -= len(moved.New)
		}
		copies -= m.Begins
		switch {
		case m.Begins == 0:
		case d.collections[m.Collection].Kind == collection.Snapshot:
			tapes = append(tapes, copy.MigrationChainOf(d.name(m.Collection)))
		default:
			tapes = append(tapes, d.name(m.Collection)+" "+volumes(m.Next, m.Next+m.Begins-1))
		}
	}
	if copies > 0 {
		tapes = append(tapes, format.CountOf(copies, "second copy", "second copies"))
	}
	return tapes
}

func newRow(d data, m app.MigratingCollection, now time.Time) RowVM {
	p, g := d.plan, d.plan.Request.Generation
	to, next, c := format.Generation(g), volume(m.Next), d.collections[m.Collection]
	row := RowVM{Name: d.name(m.Collection), Stripe: stripe(c.Kind), Field: fieldChoice + m.Collection, State: copy.MigrationNoDecision}
	row.Label = copy.MigrationYourChoice + ": " + row.Name
	chain := c.Kind == collection.Snapshot
	var open, old string
	if m.Open != nil {
		open, old = volume(m.Open.Volume), format.Generation(m.Open.Generation)
	}

	switch {
	case chain && m.Open != nil:
		row.Now = copy.MigrationChainNow(old, m.Open.ID, format.Bytes(m.Free))
	case m.Open != nil:
		row.Now = copy.MigrationFilling(open, old, format.Bytes(m.Free))
	case m.Full == 1:
		row.Now = copy.MigrationFull(volume(m.Next-1), true)
	case m.Full > 1:
		row.Now = copy.MigrationFull(format.Count(m.Full), false)
	default:
		row.Now = copy.MigrationNothingYet
	}
	if !chain && m.Open == nil && m.Full > 0 && m.Waiting > 0 {
		row.Now += ", " + copy.MigrationWaiting(format.Bytes(m.Waiting))
	}

	moved := p.Merged(m.Collection)
	switch {
	case moved != nil:
		var names, codes []string
		for _, t := range moved.New {
			names, codes = append(names, t.Name), append(codes, t.Barcode)
		}
		row.With = copy.MigrationMerged(copy.And(names...), copy.And(codes...))
		return row
	case chain && m.Open == nil:
		row.With = copy.MigrationStraight(next, to)
	case chain && g.Writes(m.Open.Generation):
		row.With = copy.MigrationChainGoesOn(to)
	case chain:
		row.With = copy.MigrationNoChain(to)
	case m.Open != nil && g.Writes(m.Open.Generation):
		row.With = copy.MigrationEither(open)
	case m.Open != nil && len(m.Options) > 0:
		row.With = copy.MigrationOnlyOld(open, old)
	case m.Stuck:
		row.With = copy.MigrationStuck(open, next, to)
	case m.Open != nil:
		row.With = copy.MigrationClosed(open, next, to)
	case m.Full == 0:
		row.With = copy.MigrationStraight(next, to)
	case m.Waiting > 0:
		row.With = copy.MigrationStarts(next, to, format.Bytes(p.PerTape))
	default:
		row.With = copy.MigrationNext(to)
	}

	for _, choice := range m.Options {
		row.Options = append(row.Options, OptionVM{Value: string(choice), Label: optionLabel(choice, m, to, now), Chosen: choice == m.Choice})
	}
	if m.Open == nil || g.Writes(m.Open.Generation) {
		return row
	}
	both := !p.Request.Replace && p.OldDrive != nil
	switch {
	case chain && m.Choice == app.NewChain:
		row.Note = copy.MigrationHistory(m.Open.ID, old, both && g.Reads(m.Open.Generation))
		if !both && g.Reads(m.Open.Generation) {
			row.Note = copy.MigrationHistory(m.Open.ID, to, false)
		}
	case len(row.Options) > 0:
		row.Note = copy.MigrationBothNeeded
	}
	return row
}

func optionLabel(choice app.MigrationChoice, m app.MigratingCollection, to string, now time.Time) string {
	next, open, tape, old := volume(m.Next), "", "", ""
	if m.Open != nil {
		open, tape, old = volume(m.Open.Volume), m.Open.ID, format.Generation(m.Open.Generation)
	}
	switch choice {
	case app.FinishOpen:
		return copy.MigrationFinishOpen(open, old, next, to)
	case app.CloseOpen:
		return copy.MigrationCloseOpen(open, next, to)
	case app.StartAtAmount:
		return copy.MigrationStartAt(next, to, format.Bytes(m.StartAt))
	case app.StartNow:
		return copy.MigrationStartNow(next, to)
	case app.NewChain:
		day := ""
		if m.Snapshot != nil {
			day = format.Date(*m.Snapshot, now)
		}
		return copy.MigrationNewChain(to, day)
	case app.KeepChain:
		return copy.MigrationKeepChain(tape, old)
	}
	return string(choice)
}

func stripe(kind collection.Kind) ui.Fill {
	switch kind {
	case collection.Snapshot:
		return ui.FillAccent
	case collection.Photos:
		return ui.FillViolet
	}
	return ui.FillGreen
}

func newOld(d data) (vm OldVM) {
	p := d.plan
	if len(p.Old) == 0 {
		return vm
	}
	to, old := format.Generation(p.Request.Generation), oldName(p)
	never := "" // the first generation that does not read the oldest tapes
	for _, g := range p.Generations {
		if p.Reads() && g > p.Request.Generation && !g.Reads(p.Old[0].Generation) {
			never = format.Generation(g)
			break
		}
	}
	vm.Title = copy.MigrationYours(oldTapes(p))
	vm.Text = copy.MigrationLater(to, never, old)
	if !p.Reads() {
		vm.Text = copy.MigrationNeedsOld(to, old)
	}

	merge, keepNote := "", copy.MigrationMergeKeep
	if p.CanMerge {
		var volumes []string
		tapes := 0
		var time time.Duration
		for _, m := range p.Moves {
			if !m.Usual {
				continue
			}
			for _, t := range m.New {
				volumes = append(volumes, t.Name)
			}
			tapes += len(m.New)
			time += m.Copy
		}
		merge = copy.MigrationMergeNote(volumes, format.CountOf(tapes, to+" tape", to+" tapes"), format.About(time), p.Direct)
		vm.TapesURL = routes.MigrationPlanChosen(address(d.asked))
	} else {
		switch {
		case !slices.ContainsFunc(p.Moves, func(m app.Move) bool { return len(m.Old) > 0 }):
			merge = copy.MigrationNothingToMerge
		case !p.Reads() && !p.Direct:
			merge = copy.MigrationCannotMerge(to)
		default:
			merge = copy.MigrationNoGain(to)
		}
		keepNote = ""
	}
	choice := func(value app.OldTapes, title, note string, possible bool) {
		vm.Choices = append(vm.Choices, ui.ChoiceProps{
			Radio: true, Name: fieldOld, Value: string(value), Title: title, Note: note, Card: true, Checked: p.Request.OldTapes == value, Disabled: !possible,
		})
	}
	keep := copy.MigrationKeepNote(never)
	if !p.Reads() && p.Request.Replace {
		keep = copy.MigrationUnchecked(old)
	}
	choice(app.KeepOldTapes, copy.MigrationKeep, keep, true)
	choice(app.MergeTapes, copy.MigrationMerge(to), merge, p.CanMerge)
	choice(app.MergeAndKeep, copy.MigrationMergeAndKeep(old), keepNote, p.CanMerge)
	return vm
}
