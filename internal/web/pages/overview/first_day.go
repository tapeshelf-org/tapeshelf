package overview

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// The first day is a state of the page, from the end of the setup until something is on
// tape. The fragments are the same, with the plan in place of the history that is not
// there yet, and there is one more, the card "Setup is done".

// FirstDayVM is the card. Without a Title it is hidden.
type FirstDayVM struct {
	Title, Text string
	Start       ui.Link // for a user who has ended the setup without a tape
	Tasks       []TaskVM
	Hide        ui.Action
}

// TaskVM is something to do, or done.
type TaskVM struct {
	Done        bool
	Title, Text string
	Link        ui.Link
}

func newFirstDay(d *app.FirstDay, connected []drives.Drive, under []job.Job) FirstDayVM {
	if d == nil || d.Hidden {
		return FirstDayVM{}
	}
	vm := FirstDayVM{
		Title: copy.FirstDayTitle, Text: firstDayText(d.Plan, connected, under), Tasks: newTasks(d),
		Hide: ui.Action{Label: copy.FirstDayHide, URL: routes.HideChecklist(), Target: "#" + firstDayID},
	}
	if vm.Text == copy.FirstDaySkipped || vm.Text == copy.FirstDayLoaded {
		vm.Start = ui.Link{Label: copy.FirstDayStart, Href: routes.SetupFirstTape()}
	}
	return vm
}

func firstDayText(p app.FirstPlan, connected []drives.Drive, under []job.Job) string {
	switch {
	case slices.ContainsFunc(under, working):
		return copy.FirstDayWriting
	case len(p.Order) == 0 && len(p.Later) == 0:
		return copy.FirstDayNoCollection
	case len(p.Order) == 0:
		return copy.FirstDayAllLater
	case !canWrite(connected):
		return copy.FirstDayNoDrive
	case slices.ContainsFunc(under, func(j job.Job) bool { return !jobs.WaitsForTape(j) }):
		return copy.FirstDayStopped
	case slices.ContainsFunc(under, jobs.AsksAboutTape):
		return copy.FirstDayAsks
	case len(under) > 0:
		return copy.FirstDayWaiting
	case p.InDrives > 0:
		return copy.FirstDayLoaded
	}
	return copy.FirstDaySkipped
}

// canWrite reports whether there is a drive for the plan.
func canWrite(connected []drives.Drive) bool {
	return slices.ContainsFunc(connected, func(d drives.Drive) bool {
		return d.State != drives.StateGone && d.State != drives.StateNew
	})
}

func newTasks(d *app.FirstDay) []TaskVM {
	var tasks []TaskVM
	for _, c := range d.Checklist() {
		var task TaskVM
		switch c.ID {
		case app.CheckNotifications:
			task = newTested(d.Tested)
		case app.CheckLabels:
			task = newLabels(d.Plan, c.Done)
		case app.CheckBlankTapes:
			task = newBuy(d.Plan)
		}
		task.Done = c.Done
		tasks = append(tasks, task)
	}
	return tasks
}

func newTested(channel notify.Channel) TaskVM {
	if channel == "" {
		return TaskVM{Title: copy.FirstDayNotify, Text: copy.FirstDayUntested, Link: ui.Link{Label: copy.FirstDayTest, Href: routes.SettingsNotify()}}
	}
	name := map[notify.Channel]string{notify.Ntfy: copy.FirstDayNtfy, notify.Email: copy.FirstDayEmail, notify.Extra: copy.FirstDayExtra}[channel]
	return TaskVM{Title: copy.FirstDayNotify, Text: copy.FirstDayTested(name)}
}

func newLabels(p app.FirstPlan, printed bool) TaskVM {
	labels := TaskVM{Title: copy.FirstDayLabels(copy.PlanTapeRange("1", format.Count(p.Labelled()))), Text: copy.FirstDayLabelsHow}
	if printed {
		labels.Text = copy.FirstDayLabelsDone
	} else {
		labels.Link = ui.Link{Label: copy.FirstDayPrint, Href: routes.Labels()}
	}
	return labels
}

func newBuy(p app.FirstPlan) TaskVM {
	if p.NotCounted {
		count := countThem(p.Needed())
		return TaskVM{Title: count.Title, Text: count.Text, Link: count.Link}
	}
	if p.ToBuy() == 0 {
		return TaskVM{Title: copy.OverviewBlank, Text: copy.FirstDayEnough}
	}
	buy := TaskVM{Title: copy.OverviewBuy(countBlank(p.ToBuy()))}
	var finish, spare string
	if p.Missing() > 0 {
		finish = format.Count(p.Missing())
		if have := p.Labelled(); have > 0 {
			buy.Text = copy.FirstDayEnoughFor(copy.PlanTapeRange("1", format.Count(have)))
		}
	}
	if p.Spare() > 0 {
		spare = format.Count(p.Spare())
	}
	buy.Text = format.Dots(buy.Text, copy.FirstDayBuyWhy(finish, spare))
	return buy
}

func newFirstStatus(p app.FirstPlan, collections int) StatusVM {
	vm := StatusVM{NoChanges: true}
	begun := copy.FirstDayNoTape
	if p.Begun > 0 {
		begun = copy.FirstDayInProgress(format.CountOf(p.Begun, "tape", "tapes"))
	}
	vm.Text = format.Dots(begun, format.CountOf(collections, "collection", "collections"))
	if n := p.Needed(); n > 0 {
		vm.Text = format.Dots(vm.Text, copy.FirstDayPlan(format.CountOf(n, "tape", "tapes")))
	}
	return vm
}

// newFirstTiles has the time in place of the copies, which do not exist yet.
func newFirstTiles(o app.Overview) TilesVM {
	p := o.FirstDay.Plan
	if p.Needed() == 0 {
		return TilesVM{[]ui.TileProps{onTape(o), waiting(o), oneCopy(o), blankTapes(o)}}
	}
	write := ui.TileProps{
		Label: copy.OverviewWaiting, Value: format.Bytes(p.Bytes()), Warn: true,
		Note: format.Dots(format.CountOf(len(p.Order), "collection", "collections"), copy.FirstDayPlanned(format.CountOf(p.Needed(), "tape", "tapes"))),
	}
	left := ui.TileProps{Label: copy.FirstDayLeft, Value: format.About(o.FirstDay.Left), Note: copy.FirstDayDaily(inDays(p.Needed()))}
	const day = 24 * time.Hour
	if days := int((o.FirstDay.Left + day - 1) / day); days > p.Needed() {
		left.Note = copy.FirstDayNonstop(inDays(days)) // with a large tape, writing and checking takes longer than a day
	}
	blank := ui.TileProps{Label: copy.OverviewBlank, Value: format.Count(p.Blank)}
	more := p.Needed() - p.Begun
	if p.NotCounted {
		blank.Value = copy.OverviewNotCounted
	}
	switch {
	case more == 0:
		blank.Note = copy.FirstDayNeedsNone
	case !p.NotCounted && p.Missing() == 0:
		blank.Note = copy.FirstDayEnough
	case p.Begun > 0:
		blank.Note = copy.FirstDayNeedsMore(format.Count(more))
	default:
		blank.Note = copy.FirstDayNeeds(format.Count(more))
	}
	switch {
	case p.NotCounted:
		blank.Note = format.Dots(copy.OverviewNobodyCounted, blank.Note)
	case p.Begun > 0:
		blank.Note = format.Dots(copy.FirstDayAfterThis(p.Begun == 1), blank.Note)
	}
	blank.Note = format.Dots(notCounted(p.Blank, p.InDrives), blank.Note)
	return TilesVM{[]ui.TileProps{onTape(o), partly(write, o), left, blank}}
}

// inDays says how long one tape a day takes, and is no more exact than that.
func inDays(n int) string {
	if n < 10 {
		return format.CountOf(n, "day", "days")
	}
	return format.CountOf((n+3)/7, "week", "weeks")
}

// newFirstCollections has them in the order of the plan, then those for later.
func newFirstCollections(o app.Overview, d rowData) CollectionsVM {
	p, jobs := o.FirstDay.Plan, ofCollections(d.known.Jobs)
	vm := CollectionsVM{Note: copy.FirstDayOrder, Link: ui.Link{Label: copy.FirstDayChange, Href: routes.Jobs()}}
	if !slices.ContainsFunc(jobs, func(j job.Job) bool { return j.State == job.Queued }) {
		vm.Link.Href = routes.SetupPlan() // the jobs come later, in the order of the plan
	}
	if len(p.Order) == 0 {
		vm.Note, vm.Link = "", ui.Link{Label: copy.OverviewManage, Href: routes.Collections()}
	}
	find := func(id string) int {
		return slices.IndexFunc(d.known.All, func(c collection.Collection) bool { return c.ID == id })
	}
	numbers := firstNumbers(o, d.known.All)
	for i, r := range p.Order {
		at := find(r.Collection)
		if at < 0 {
			continue // it was deleted a moment ago
		}
		c := d.known.All[at]
		row := newRow(c, d)
		row.Volumes = nil
		next := false // it gets the next blank tape
		for n := range r.Tapes {
			if v := slices.IndexFunc(c.Volumes, func(v library.Volume) bool { return v.Number == n+1 && v.State != library.VolumePlanned }); v >= 0 {
				row.Volumes = append(row.Volumes, newVolume(c, c.Volumes[v], d))
				continue
			}
			number := numbers[volumeOf{r.Collection, n + 1}]
			note := copy.FirstDayNumber(format.Count(number.place))
			if number.next {
				note, next = format.Dots(note, copy.FirstDayNext), true
			}
			row.Volumes = append(row.Volumes, ui.VolumeProps{Title: copy.CollectionVolumeName(format.Count(n + 1)), State: ui.VolumePlanned, Note: note})
		}
		begun := slices.ContainsFunc(jobs, func(j job.Job) bool {
			return j.Collection == c.ID && j.State != job.Queued && j.State != job.Scheduled
		})
		if !begun && r.Bytes > 0 && !d.known.Scanning { // during a scan, nobody knows how much it is
			row.StateVM = StateVM{State: copy.FirstDayToWrite(format.Bytes(r.Bytes)), Pill: copy.FirstDayPlace(format.Ordinal(i + 1)), Planned: true}
			switch {
			case r.Missing > 0:
				row.Note = copy.PlanWaitsFor(format.Bytes(r.Missing))
			case next && p.Begun == 0 && len(jobs) == 0:
				row.Note = copy.FirstDayWhenStarted
			case next:
				row.Note = copy.FirstDayWhenInserted
			}
			row.Note = format.Dots(row.Note, previewsNote(c, d.previews))
		}
		vm.Rows = append(vm.Rows, row)
	}
	for _, r := range p.Later {
		if at := find(r.Collection); at >= 0 {
			vm.Rows = append(vm.Rows, newRow(d.known.All[at], d))
		}
	}
	return vm
}

type volumeOf struct {
	collection string
	number     int
}

// firstNumber is the place of a tape in the plan.
type firstNumber struct {
	place int
	next  bool // it is the next blank one
}

// firstNumbers returns which tape each volume of the plan gets. A job that is in the queue was
// promised a number, and that is the place of its volume: if the first collection takes two
// tapes, the second one can be T002 all the same, because jobs of several collections wait at
// once. The other volumes get what is left, in the order of the plan.
func firstNumbers(o app.Overview, all []collection.Collection) map[volumeOf]firstNumber {
	p := o.FirstDay.Plan
	next := "" // the number of the next blank tape, if a job has it
	if i := slices.IndexFunc(o.TapeChanges, func(c app.TapeChange) bool { return c.Blank && c.Tape != "" }); i >= 0 {
		next = o.TapeChanges[i].Tape
	}
	numbers, taken := map[volumeOf]firstNumber{}, map[int]bool{}
	for _, c := range all {
		for _, v := range c.Volumes {
			if len(v.Copies) == 0 {
				continue
			}
			tape := v.Copies[0].Tape
			if n := placeOf(tape); n > 0 && n <= p.Needed() && !taken[n] {
				numbers[volumeOf{c.ID, v.Number}], taken[n] = firstNumber{n, tape == next}, true
			}
		}
	}
	place := 1
	for _, r := range p.Order {
		for n := range r.Tapes {
			at := volumeOf{r.Collection, n + 1}
			if _, ok := numbers[at]; ok {
				continue
			}
			for taken[place] {
				place++
			}
			numbers[at], taken[place] = firstNumber{place, next == "" && place == p.Begun+1}, true
		}
	}
	return numbers
}

// placeOf returns the number in the name of a tape, such as 7 for T007, or 0.
func placeOf(tape string) int {
	n, err := strconv.Atoi(strings.TrimLeftFunc(tape, func(r rune) bool { return r < '0' || r > '9' }))
	if err != nil {
		return 0
	}
	return n
}

// insertTape is what the box of the drive says while the plan waits for its first tape.
func insertTape(d *app.FirstDay, connected []drives.Drive, under []job.Job) string {
	if d == nil || d.Plan.Needed() == 0 || !canWrite(connected) || d.Plan.InDrives > 0 || slices.ContainsFunc(under, func(j job.Job) bool { return !jobs.WaitsForTape(j) || jobs.AsksAboutTape(j) }) {
		return ""
	}
	return copy.FirstDayInsert
}

// newFirstNext has what happens to the tape in the drive, the next blank one, and when the
// shelf is empty.
func newFirstNext(o app.Overview, under []job.Job) NextVM {
	vm := NextVM{None: noneNext(o)}
	add := func(id, title, text string) {
		vm.Entries = append(vm.Entries, EntryVM{ID: nextID + "-" + id, Title: title, Text: text})
	}
	p := o.FirstDay.Plan
	writing := slices.IndexFunc(under, func(j job.Job) bool { return working(j) && len(j.Tapes) > 0 })
	if writing >= 0 {
		when := ""
		if len(o.TapeChanges) > 0 && o.TapeChanges[0].In > 0 {
			when = format.About(o.TapeChanges[0].In)
		}
		say := copy.FirstDayStays
		if o.Ejects {
			say = copy.FirstDayPutAway
		}
		tapes := under[writing].PresentTapes() // of a copy, the new tape is the last one
		text := say(tapes[len(tapes)-1])
		if o.Notifies {
			text += " " + copy.OverviewNotified
		}
		add("done", copy.FirstDayTapeDone(when, format.Count(max(p.Begun, 1))), text)
	}
	if len(under)+len(o.TapeChanges) == 0 && len(p.Order) > 0 && p.Bytes() > 0 {
		// The card has the same link, but somebody may have closed it.
		title := copy.FirstDayStartFirst
		if p.InDrives > 0 {
			title = copy.FirstDayStartLoaded
		}
		vm.Entries = append(vm.Entries, EntryVM{ID: nextID + "-start", Title: title, Link: ui.Link{Label: copy.FirstDayStart, Href: routes.SetupFirstTape()}})
	}
	if len(o.TapeChanges) > 0 {
		c := o.TapeChanges[0]
		title := copy.FirstDayInsert
		if writing >= 0 {
			title = copy.FirstDayInsertAnyTime
		}
		if c.Asks {
			title = copy.FirstDayDecide
		}
		text := c.Name
		if c.Tape != "" && !c.Asks {
			text = copy.OverviewBecomes(c.Tape, c.Name)
		}
		if len(o.TapeChanges) > 1 && o.TapeChanges[1].In > c.In {
			text += ", " + format.About(o.TapeChanges[1].In-c.In)
		}
		add("job-"+strconv.FormatInt(c.Job, 10), title, text)
	}
	switch {
	case p.NotCounted:
		if more := p.Needed() - p.Begun; more > 0 {
			e := countThem(more)
			e.ID = nextID + "-buy"
			vm.Entries = append(vm.Entries, e)
		}
	case p.Missing() > 0:
		add("buy", copy.FirstDayBuyBefore(format.Count(p.Have()+1)), copy.FirstDayOnShelf(format.Count(p.Blank)))
	case p.ToBuy() > 0:
		add("buy", copy.OverviewBuy(countBlank(p.ToBuy())), copy.FirstDayBuySpare)
	}
	return vm
}
