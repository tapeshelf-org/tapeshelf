package setup

import (
	"path"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PlanPageVM is the step. Its fragment loads itself.
type PlanPageVM struct {
	Shell layout.SetupVM
	Scan  templ.Component // collections.ScanID
	Plan  templ.Component
}

// PlanVM is the plan for the first archive.
type PlanVM struct {
	// Status has a sentence for each place in the order, so that a screen reader reads out
	// only the places that have changed.
	Status  []string
	Tiles   []ui.TileProps
	Blank   jobs.BlankVM
	Guess   string
	Reset   ui.Action // without a Label if there is no order to reset
	Version string    // of the plan, which every change sends
	Rows    []PlanRowVM
	Later   []PlanRowVM
	Empty   string // why there are no Rows
	// None means that there is no collection at all.
	None      bool
	Reminders []ReminderVM
	Phone     PhoneVM
}

// PlanRowVM is a collection in the plan.
type PlanRowVM struct {
	ID, Collection string
	Number         string // the place
	Name           string
	Kind           string
	KindTone       ui.Tone
	Stripe         ui.Fill
	Facts          string
	Problem        ui.Link // where somebody can change what no tape has room for
	Tapes          string  // "tapes 3–4"
	Up, Down       ui.Action
}

type ReminderVM struct {
	Fill       ui.Fill
	What, When string
}

// PhoneVM says whether reminders go to a phone.
type PhoneVM struct {
	Title  string
	Topic  string // without its scheme; empty for none
	Locked bool   // it is from the environment
	EnvVar string
	Text   string
	Test   settings.TestVM // empty without a topic
}

func countTapes(n int) string  { return format.CountOf(n, "tape", "tapes") }
func countMonths(n int) string { return format.CountOf(n, "month", "months") }

func newPlan(p app.FirstPlan, all []collection.Collection, s config.Settings, scanning bool) PlanVM {
	vm := PlanVM{Version: p.Version, Tiles: []ui.TileProps{toWrite(p, len(all)), tapesNeeded(p), writingTime(p)}, Blank: newBlank(p), Phone: newPhone(s.Notify)}
	var planned []collection.Collection
	for i, r := range p.Order {
		c, ok := find(all, r.Collection)
		if !ok {
			continue // it was deleted a moment ago
		}
		planned = append(planned, c)
		row := newPlanRow(r, c, scanning)
		row.Number = format.Count(i + 1)
		if first, last := p.Tapes(i); first > 0 {
			row.Tapes = copy.PlanTapeRange(format.Count(first), format.Count(last))
		}
		row.Up = move(copy.PlanMoveUp, "↑", "up", c, i == 0)
		row.Down = move(copy.PlanMoveDown, "↓", "down", c, i == len(p.Order)-1)
		vm.Rows = append(vm.Rows, row)
		vm.Status = append(vm.Status, copy.PlanPlace(format.Ordinal(i+1), c.Name, row.Tapes))
	}
	var later []string
	for _, r := range p.Later {
		if c, ok := find(all, r.Collection); ok {
			vm.Later = append(vm.Later, newPlanRow(r, c, scanning))
			later = append(later, c.Name)
		}
	}

	counting := slices.ContainsFunc(planned, collection.Collection.Unscanned)
	if counting { // the places stay, and nobody wants to hear the numbers every second
		vm.Status = nil
		for i, row := range vm.Rows {
			vm.Status = append(vm.Status, copy.PlanPlace(format.Ordinal(i+1), row.Name, ""))
		}
	} else if len(vm.Rows) > 0 && p.Generation > 0 {
		vm.Status = append(vm.Status, copy.PlanTapesInAll(countTapes(p.Needed())))
	}
	if len(later) > 0 {
		vm.Status = append(vm.Status, copy.PlanLaterAre(strings.Join(later, ", ")))
	}
	switch {
	case len(vm.Rows) == 0 && len(vm.Later) == 0:
		vm.None, vm.Empty = true, copy.PlanNone
	case len(vm.Rows) == 0:
		vm.Empty = copy.PlanEmpty
	}
	if !vm.None {
		vm.Reset = ui.Action{Label: copy.PlanReset, URL: routes.PlanReset(), Target: "#" + planID, Size: ui.Size32, Disabled: p.Suggested && len(p.Later) == 0}
	}
	if p.Suggested {
		vm.Guess = copy.PlanGuess
	}
	if counting {
		vm.counting(p, scanning)
	}
	vm.Reminders = newReminders(planned, s.Checks.EveryMonths.Value)
	return vm
}

// counting is for a plan with a collection that no scan has gone through. Its numbers are too
// small, so they must not look like the answer.
func (vm *PlanVM) counting(p app.FirstPlan, scanning bool) {
	unknown, note := copy.PlanNotScanned, copy.PlanScanFirst
	if scanning {
		unknown, note = copy.ScanCounting, copy.PlanWhileScanning
	}
	for i := range vm.Tiles {
		t := &vm.Tiles[i]
		switch {
		case p.Generation == 0 && i > 0: // nobody can say without a drive
			continue
		case p.Bytes() == 0 || i > 0 && p.Needed() == 0:
			t.Value = unknown
		default:
			t.Value = copy.ScanSoFar(t.Value)
		}
		t.Note = note
	}
	if p.Generation != 0 {
		vm.Blank.Notes, vm.Blank.Warn = []string{copy.PlanBuyLater}, false
	}
}

func find(all []collection.Collection, id string) (collection.Collection, bool) {
	i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id })
	if i < 0 {
		return collection.Collection{}, false
	}
	return all[i], true
}

// The tiles.

func toWrite(p app.FirstPlan, collections int) ui.TileProps {
	t := ui.TileProps{Label: copy.PlanToWrite, Value: copy.PlanNothing, Note: copy.PlanAllLater}
	switch {
	case len(p.Order) > 0:
		t.Value, t.Note = format.Bytes(p.Bytes()), copy.PlanInOrder(format.CountOf(len(p.Order), "collection", "collections"))
	case collections == 0:
		t.Note = copy.PlanNoneAtAll
	}
	return t
}

func tapesNeeded(p app.FirstPlan) ui.TileProps {
	t := ui.TileProps{Label: copy.PlanTapes, Value: copy.PlanNoTape}
	switch {
	case p.Generation == 0:
		t.Value, t.Note = copy.PlanUnknown, copy.PlanNoDrive
	case p.Needed() > 0:
		t.Value = copy.PlanTapesOf(format.Count(p.Needed()), format.Generation(p.Generation))
		if spare := p.Spare(); spare > 0 {
			t.Note = copy.PlanSpare(format.Count(spare))
		}
	}
	return t
}

func writingTime(p app.FirstPlan) ui.TileProps {
	t := ui.TileProps{Label: copy.PlanTime, Value: copy.PlanNothing}
	switch {
	case p.Generation == 0:
		t.Value, t.Note = copy.PlanUnknown, copy.PlanNoDrive
	case p.Needed() > 0:
		t.Value = format.About(p.Time())
		t.Note = copy.PlanEachTape(format.About(p.FullWrite), format.About(p.FullRead), p.FullWrite+p.FullRead < 20*time.Hour)
		if usual, longest := p.Generation.Calibration(); usual > 0 {
			t.Note += ". " + copy.PlanCalibrates(format.Generation(p.Generation), format.About(usual), format.Duration(longest))
		}
	}
	return t
}

func newBlank(p app.FirstPlan) jobs.BlankVM {
	vm := jobs.NewBlank(p.Blank, !p.NotCounted, "setup-plan-blank", planID)
	note := ""
	switch {
	case p.Generation == 0:
		vm.Notes = []string{copy.PlanNoDrive}
		return vm
	case p.Needed() == 0:
		vm.Notes = []string{copy.PlanNoneNeeded}
		return vm
	case p.ToBuy() == 0:
		vm.Notes = []string{copy.PlanEnough + " " + copy.PlanLeftOver(format.Count(p.Have()-p.Needed()))}
		return vm
	}
	var finish, spare string
	if n := p.Missing(); n > 0 {
		finish = format.Count(n)
	} else {
		note = copy.PlanEnough + " "
	}
	if n := p.Spare(); n > 0 {
		spare = format.Count(n)
	}
	if have := p.Have(); finish != "" && have > 0 {
		note = copy.PlanEnoughFor(copy.PlanTapeRange("1", format.Count(have))) + " "
	}
	note += copy.PlanBuy(format.Count(p.ToBuy()), finish, spare)
	vm.Notes = []string{note}
	vm.Warn = finish != ""
	return vm
}

// The order.

// move is an arrow. It sends the same request as dragging, with what it moves and where.
func move(label, glyph, to string, c collection.Collection, disabled bool) ui.Action {
	return ui.Action{
		Label: label, Of: c.Name, Glyph: glyph, URL: routes.Plan(), Method: "PUT", Name: "move", Value: to + ":" + c.ID,
		Target: "#" + planID, Size: ui.Size32, Disabled: disabled, Repeats: true,
	}
}

func newPlanRow(r app.FirstPlanRow, c collection.Collection, scanning bool) PlanRowVM {
	row := PlanRowVM{ID: planID + "-" + c.ID, Collection: c.ID, Name: c.Name}
	facts := []string{format.Bytes(r.Bytes)}
	switch c.Kind {
	case collection.Photos:
		row.Kind, row.KindTone, row.Stripe = copy.OverviewPhotos, ui.Violet, ui.FillViolet
		facts = append(facts, copy.PlanPhotos)
	case collection.Snapshot:
		row.Kind, row.KindTone, row.Stripe = copy.OverviewSnapshot, ui.Warn, ui.FillAccent
		if s := c.Settings.Snapshot; s != nil {
			size, every := format.Bytes(r.Bytes), everyMonths(s.EveryMonths)
			switch {
			case s.Mode == collection.SnapshotFull:
				facts = []string{copy.PlanSnapshotFull(size, every)}
			case s.ChainTapes > 1:
				facts = []string{copy.PlanSnapshotOnTapes(size, every, format.Count(s.ChainTapes))}
			default:
				facts = []string{copy.PlanSnapshotGrows(size, every)}
			}
		}
	default: // collection.Archive
		row.Kind, row.KindTone, row.Stripe = copy.OverviewArchive, ui.Ok, ui.FillGreen
		if len(c.Folders) > 1 {
			var names []string
			for _, f := range c.Folders {
				names = append(names, path.Base(f.Path))
			}
			facts = append(facts, strings.Join(names, ", "))
		}
		if n := c.Statistics.Items; n > 0 && len(c.Folders) <= 1 {
			items := format.CountOf(n, "item", "items")
			if r.Split {
				facts = append(facts, copy.PlanItemsSplit(items))
			} else {
				facts = append(facts, copy.PlanItems(items))
			}
		}
	}
	if r.Missing > 0 {
		facts = append(facts, copy.PlanWaitsFor(format.Bytes(r.Missing)))
	}
	row.Facts = strings.Join(facts, " · ")
	if n := r.TooLarge; n > 0 {
		row.Problem = ui.Link{Label: copy.CollectionCountsTooBig(format.CountOf(n, "item", "items"), n == 1), Href: routes.CollectionSettings(c.ID)}
	}
	switch unscanned := c.Unscanned(); {
	case unscanned && scanning && r.Bytes == 0:
		row.Facts = copy.FolderBeingScanned
	case unscanned && scanning:
		row.Facts = copy.FolderBeingScanned + " · " + copy.ScanSoFar(format.Bytes(r.Bytes))
	case unscanned && r.Bytes == 0:
		row.Facts = copy.CollectionNewUnscanned
	case unscanned:
		row.Facts = copy.ScanSoFar(row.Facts)
	case r.Bytes == 0:
		row.Facts = copy.PlanEmptyRow
	}
	return row
}

func everyMonths(n int) string {
	if n == 1 {
		return copy.OverviewEveryMonth
	}
	return copy.PlanEvery(countMonths(n))
}

// What comes after the plan.

func newReminders(planned []collection.Collection, checkMonths int) []ReminderVM {
	var photos, snapshots, archives []collection.Collection
	for _, c := range planned {
		switch c.Kind {
		case collection.Photos:
			photos = append(photos, c)
		case collection.Snapshot:
			snapshots = append(snapshots, c)
		default:
			archives = append(archives, c)
		}
	}
	var all []ReminderVM
	if len(photos) > 0 {
		all = append(all, ReminderVM{ui.FillViolet, copy.PlanAddPhotos(names(photos)), piledUp(photos)})
	}
	for _, c := range snapshots {
		if s := c.Settings.Snapshot; s != nil {
			all = append(all, ReminderVM{ui.FillAccent, copy.PlanAddSnapshot(c.Name), copy.PlanSnapshotHow(everyMonths(s.EveryMonths))})
		}
	}
	if len(archives) > 0 {
		all = append(all, ReminderVM{ui.FillGreen, copy.PlanAddItems(names(archives)), piledUp(archives)})
	}
	if checkMonths > 0 {
		when := copy.PlanOnceAYear
		if checkMonths != 12 {
			when = everyMonths(checkMonths)
		}
		all = append(all, ReminderVM{ui.FillGrey, copy.PlanCheckTapes, when})
	}
	return all
}

func names(all []collection.Collection) string {
	var list []string
	for _, c := range all {
		list = append(list, c.Name)
	}
	if last := len(list) - 1; last > 0 {
		return copy.PlanAnd(strings.Join(list[:last], ", "), list[last])
	}
	return strings.Join(list, "")
}

// piledUp says how much has to wait before a new volume begins.
func piledUp(all []collection.Collection) string {
	var sizes []int64
	for _, c := range all {
		if a := c.Settings.Archive; a != nil {
			sizes = append(sizes, a.StartVolumeAt)
		}
	}
	if len(sizes) == 0 {
		return ""
	}
	least, most := slices.Min(sizes), slices.Max(sizes)
	switch {
	case most == 0:
		return copy.PlanAnyAmount
	case least == 0:
		return copy.PlanPiledUpTo(format.Bytes(most)) + copy.PlanArchivePerEach
	case least == most:
		return copy.PlanPiledUp(format.Bytes(least))
	}
	return copy.PlanPiledUp(copy.PlanFromTo(format.Bytes(least), format.Bytes(most))) + copy.PlanArchivePerEach
}

func newPhone(s config.NotificationSettings) PhoneVM {
	vm := PhoneVM{Title: copy.PlanPhone, EnvVar: s.NtfyURL.EnvVar, Text: copy.PlanPhoneOther}
	vm.Topic = s.NtfyURL.Value
	if _, rest, ok := strings.Cut(vm.Topic, "://"); ok {
		vm.Topic = rest
	}
	vm.Locked = s.NtfyURL.Source == config.FromEnv
	switch {
	case vm.Topic == "":
		vm.Title, vm.Text = copy.PlanPhoneOff, ""
	case !slices.ContainsFunc(s.Rules, func(r config.NotifyRule) bool { return r.Event == config.EventTapeNeeded && r.Phone }):
		vm.Title, vm.Text = copy.PlanPhoneOff, copy.PlanPhoneRules
	}
	return vm
}
