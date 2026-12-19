package overview

import (
	"slices"
	"strconv"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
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
	if vm.Text == copy.FirstDaySkipped {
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
	case slices.ContainsFunc(under, func(j job.Job) bool { return !waitsForTape(j) }):
		return copy.FirstDayStopped
	case len(under) > 0:
		return copy.FirstDayWaiting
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
	buy.Text = join(buy.Text, copy.FirstDayBuyWhy(finish, spare))
	return buy
}

func newFirstStatus(p app.FirstPlan, collections int) StatusVM {
	vm := StatusVM{NoChanges: true}
	begun := copy.FirstDayNoTape
	if p.Begun > 0 {
		begun = copy.FirstDayInProgress(format.CountOf(p.Begun, "tape", "tapes"))
	}
	vm.Text = join(begun, format.CountOf(collections, "collection", "collections"))
	if n := p.Needed(); n > 0 {
		vm.Text = join(vm.Text, copy.FirstDayPlan(format.CountOf(n, "tape", "tapes")))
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
		Note: join(format.CountOf(len(p.Order), "collection", "collections"), copy.FirstDayPlanned(format.CountOf(p.Needed(), "tape", "tapes"))),
	}
	left := ui.TileProps{Label: copy.FirstDayLeft, Value: format.About(o.FirstDay.Left), Note: copy.FirstDayDaily(inDays(p.Needed()))}
	blank := ui.TileProps{Label: copy.OverviewBlank, Value: format.Count(p.Blank)}
	more := p.Needed() - p.Begun
	switch {
	case more == 0:
		blank.Note = copy.FirstDayNeedsNone
	case more <= p.Blank:
		blank.Note = copy.FirstDayEnough
	case p.Begun > 0:
		blank.Note = copy.FirstDayNeedsMore(format.Count(more))
	default:
		blank.Note = copy.FirstDayNeeds(format.Count(more))
	}
	if p.Begun > 0 {
		blank.Note = join(copy.FirstDayAfterThis(p.Begun == 1), blank.Note)
	}
	return TilesVM{[]ui.TileProps{onTape(o), write, left, blank}}
}

// inDays says how long one tape a day takes, and is no more exact than that.
func inDays(n int) string {
	if n < 10 {
		return format.CountOf(n, "day", "days")
	}
	return format.CountOf((n+3)/7, "week", "weeks")
}

// newFirstCollections has them in the order of the plan, then those for later.
func newFirstCollections(p app.FirstPlan, all []collection.Collection, list []job.Job, connected []drives.Drive, now time.Time) CollectionsVM {
	vm := CollectionsVM{Note: copy.FirstDayOrder, Link: ui.Link{Label: copy.FirstDayChange, Href: routes.Jobs()}}
	if len(p.Order) == 0 {
		vm.Note, vm.Link = "", ui.Link{Label: copy.OverviewManage, Href: routes.Collections()}
	}
	find := func(id string) int {
		return slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id })
	}
	for i, r := range p.Order {
		at := find(r.Collection)
		if at < 0 {
			continue // it was deleted a moment ago
		}
		c := all[at]
		row := newRow(c, all, list, connected, now)
		row.Volumes = nil
		first, _ := p.Tapes(i)
		next := false // it gets the next blank tape
		for n := range r.Tapes {
			if v := slices.IndexFunc(c.Volumes, func(v library.Volume) bool { return v.Number == n+1 && v.State != library.VolumePlanned }); v >= 0 {
				row.Volumes = append(row.Volumes, newVolume(c.Volumes[v], connected))
				continue
			}
			note := copy.PlanTapeRange(format.Count(first+n), format.Count(first+n))
			if first+n == p.Begun+1 {
				note, next = join(note, copy.FirstDayNext), true
			}
			row.Volumes = append(row.Volumes, ui.VolumeProps{Title: copy.OverviewVolume(format.Count(n + 1)), State: ui.VolumePlanned, Note: note})
		}
		if !slices.ContainsFunc(list, func(j job.Job) bool { return j.Collection == c.ID && j.State != job.Queued && j.State != job.Scheduled }) {
			row.StateVM = StateVM{State: copy.FirstDayToWrite(format.Bytes(r.Bytes)), Pill: copy.FirstDayPlace(format.Ordinal(i + 1)), Planned: true}
			switch {
			case next && p.Begun == 0 && len(list) == 0:
				row.Note = copy.FirstDayWhenStarted
			case next:
				row.Note = copy.FirstDayWhenInserted
			}
		}
		vm.Rows = append(vm.Rows, row)
	}
	for _, r := range p.Later {
		if at := find(r.Collection); at >= 0 {
			vm.Rows = append(vm.Rows, newRow(all[at], all, list, connected, now))
		}
	}
	return vm
}

// insertTape is what the box of the drive says while the plan waits for its first tape.
func insertTape(d *app.FirstDay, connected []drives.Drive, under []job.Job) string {
	if d == nil || d.Plan.Needed() == 0 || !canWrite(connected) || slices.ContainsFunc(under, func(j job.Job) bool { return !waitsForTape(j) }) {
		return ""
	}
	return copy.FirstDayInsert
}

// newFirstNext has what happens to the tape in the drive, the next blank one, and when the
// shelf is empty.
func newFirstNext(o app.Overview, under []job.Job) NextVM {
	var vm NextVM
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
		tape := under[writing].Tapes[0]
		add("done", copy.FirstDayTapeDone(when, format.Count(p.Begun)), copy.FirstDayPutAway(tape))
	}
	if len(o.TapeChanges) > 0 {
		c := o.TapeChanges[0]
		title := copy.FirstDayInsert
		if writing >= 0 {
			title = copy.FirstDayInsertAnyTime
		}
		text := copy.OverviewBecomes(c.Tape, c.Name)
		if len(o.TapeChanges) > 1 && o.TapeChanges[1].In > c.In {
			text += ", " + format.About(o.TapeChanges[1].In-c.In)
		}
		add("job-"+strconv.FormatInt(c.Job, 10), title, text)
	}
	switch {
	case p.Missing() > 0:
		add("buy", copy.FirstDayBuyBefore(format.Count(p.Have()+1)), copy.FirstDayOnShelf(format.Count(p.Blank)))
	case p.ToBuy() > 0:
		add("buy", copy.OverviewBuy(countBlank(p.ToBuy())), copy.FirstDayBuySpare)
	}
	return vm
}
