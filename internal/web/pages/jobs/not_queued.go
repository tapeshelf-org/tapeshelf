package jobs

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// NotQueuedVM is what no tape has and no job is going to write, the copies that are missing, and
// the tapes to check.
type NotQueuedVM struct{ Rows []NotQueuedRowVM }

type NotQueuedRowVM struct {
	ID, Title, Caption string
	Later              ui.Link // to the choice of the items; its label is "" without any
	Pill               string
	Tone               ui.Tone
	Link               ui.Link // in place of the actions; its label is "" without any
	Actions            []ui.Action
	// IfAdded is what the first action does besides, for the caption of somebody who may use
	// it, or "".
	IfAdded string
}

func (h *Handler) notQueued(ctx context.Context) (templ.Component, error) {
	all, err := h.app.NotQueuedYet(ctx)
	if err != nil {
		return nil, err
	}
	vm := newNotQueued(all, h.now())
	if slices.ContainsFunc(all.Copies, func(c app.CopyDue) bool { return c.Reason == collection.NotBlank }) ||
		slices.ContainsFunc(all.Chains, func(d app.ChainDue) bool { return d.Reason == collection.NotBlank }) {
		o, err := h.app.Overview(ctx)
		if err != nil {
			return nil, err
		}
		withBlank(&vm, o)
	}
	return NotQueued(vm), nil
}

// withBlank completes the rows that wait for a blank tape: the button says how many there are,
// and a row that can be added all the same says that the jobs in the queue get them first,
// because a job that somebody adds goes to the end of the queue.
func withBlank(vm *NotQueuedVM, o app.Overview) {
	for i := range vm.Rows {
		row := &vm.Rows[i]
		if row.Link.Href == "" {
			continue
		}
		row.Link.Label = copy.JobsBlankCount(countOfBlank(o.BlankTapes))
		if len(row.Actions) > 0 && !o.NotCounted && o.Planned > 0 {
			numbers := plannedFor(o)
			if len(numbers) != o.Planned {
				numbers = nil // some jobs have no number yet
			}
			row.IfAdded = copy.NotQueuedBlankAfter(numbers)
		}
	}
}

func newNotQueued(all app.NotQueuedYet, now time.Time) NotQueuedVM {
	var vm NotQueuedVM
	for _, n := range all.Collections {
		why := WhyNot(n)
		row := NotQueuedRowVM{ID: notQueuedID + "-" + n.Collection, Title: n.Name, Caption: why.Note, Pill: why.Short, Tone: why.Tone}
		if n.Waiting > 0 {
			row.Title = copy.NotQueuedWaits(n.Name, format.Bytes(n.Waiting))
		}
		if n.Later.Items > 0 {
			items := format.CountOf(n.Later.Items, copy.CollectionItem, copy.CollectionItems)
			row.Later = ui.Link{Label: copy.CollectionForLater(items) + " · " + format.Bytes(n.Later.Bytes), Href: routes.CollectionItems(n.Collection)}
		}
		if n.CanForce() {
			row.Actions = []ui.Action{Archive(n, notQueuedID)}
		}
		vm.Rows = append(vm.Rows, row)
	}
	for _, d := range all.Chains {
		vm.Rows = append(vm.Rows, newChainRow(d, now))
	}
	for _, c := range all.Copies {
		vm.Rows = append(vm.Rows, newCopyRow(c))
	}
	for _, c := range all.Checks {
		vm.Rows = append(vm.Rows, newCheckRow(c, now))
	}
	return vm
}

func newCopyRow(c app.CopyDue) NotQueuedRowVM {
	number := strconv.Itoa(c.Copy)
	why := WhyNoCopy(c)
	row := NotQueuedRowVM{
		ID: notQueuedID + "-copy-" + c.From.ID + "-" + number, Title: copy.NotQueuedCopy(number, c.From.Name), Pill: why.Short, Tone: why.Tone,
		Caption: copy.NotQueuedKeeps(c.Name, format.CountOf(c.Plan.Keeps, "copy", "copies")) + " · " + why.Note,
	}
	if c.Plan.To != "" {
		row.Title = copy.NotQueuedBecomes(row.Title, c.Plan.To)
	}
	if c.At != "" {
		row.Caption += " · " + copy.NotQueuedFor(c.At)
	}
	if c.Reason == collection.NotBlank {
		row.Link = ui.Link{Href: "#" + blankID} // it gets its label with the number of tapes
	}
	if c.CanQueue() {
		row.Actions = []ui.Action{{Label: copy.NotQueuedAdd, Of: row.Title, URL: routes.TapeCopy(c.From.ID), Name: "copy", Value: number, Target: "#" + notQueuedID}}
	}
	return row
}

// newChainRow is like newCopyRow, for a snapshot on another chain.
func newChainRow(d app.ChainDue, now time.Time) NotQueuedRowVM {
	number := strconv.Itoa(d.Copy)
	why := WhyNoChain(d)
	row := NotQueuedRowVM{
		ID: notQueuedID + "-snapshot-" + d.Collection + "-" + number, Title: copy.NotQueuedChain(d.Name, number, format.Date(d.Snapshot.TakenAt, now)),
		Pill: why.Short, Tone: why.Tone, Caption: copy.NotQueuedKeeps(d.Name, format.CountOf(d.Keeps, "copy", "copies")) + " · " + why.Note,
	}
	if d.Tape != "" {
		row.Title = copy.NotQueuedBecomes(row.Title, d.Tape)
	}
	if d.At != "" {
		row.Caption += " · " + copy.NotQueuedFor(d.At)
	}
	if d.Reason == collection.NotBlank {
		row.Link = ui.Link{Href: "#" + blankID}
	}
	if d.CanQueue() {
		row.Actions = []ui.Action{{Label: copy.NotQueuedAdd, Of: row.Title, URL: routes.SnapshotCopy(d.Collection), Name: "copy", Value: number, Target: "#" + notQueuedID}}
	}
	return row
}

// WhyNoChain puts into words why no job writes a snapshot to another chain.
func WhyNoChain(d app.ChainDue) Why {
	why := WhyNot(collection.NotQueued{Reason: d.Reason, Waiting: 1, Job: d.Job})
	switch d.Reason {
	case collection.NotYet:
		why.Note = copy.NotQueuedChainSoon
	case collection.NotStopped:
		why.Note = copy.NotQueuedCopyStopped
	case collection.NotTapeSized:
		why.Note = copy.NotQueuedChainSize
	case collection.NotHere:
		why = Why{copy.NotQueuedAwayPill, copy.NotQueuedChainAway(d.Tape, d.Now, d.Travels), ui.Warn}
	}
	return why
}

// WhyNoCopy puts into words why no job makes a copy.
func WhyNoCopy(c app.CopyDue) Why {
	// Most words are those for a collection, and only some sentences are about its files.
	why := WhyNot(collection.NotQueued{Reason: c.Reason, Waiting: 1, Job: c.Job})
	switch c.Reason {
	case collection.NotYet:
		why.Note = copy.NotQueuedCopySoon
	case collection.NotStopped:
		why.Note = copy.NotQueuedCopyStopped
	case collection.NotDrivable:
		why.Note = copy.NotQueuedCopyDrive(c.From.ID)
	case collection.NotTapeSized:
		why.Note = copy.NotQueuedCopyLarge(c.From.ID)
	case copying.NotChecked:
		why = Why{copy.NotQueuedSuspect, copy.NotQueuedCopySuspect(c.From.ID), ui.Bad}
	case copying.NotStaged:
		why = Why{copy.NotQueuedStaging, copy.NotQueuedStagingNote(format.Bytes(c.Plan.Needed), format.Bytes(c.Plan.Free)), ui.Bad}
	}
	return why
}

func newCheckRow(c app.CheckDue, now time.Time) NotQueuedRowVM {
	takes := format.Duration(c.Takes.Round(time.Minute))
	if c.Takes >= 2*time.Hour {
		takes = format.Duration(c.Takes.Round(time.Hour))
	}
	volume := c.Name
	if c.Copy > 1 {
		volume = copy.OverviewCopyOf(format.Count(c.Copy), volume)
	}
	row := NotQueuedRowVM{
		ID: notQueuedID + "-check-" + c.ID, Title: copy.OverviewCheck(volume), Pill: copy.NotQueuedDue, Tone: ui.Warn,
		Actions: []ui.Action{{Label: copy.TapeCheckAdd, Of: c.ID, URL: routes.TapeCheck(c.ID), Target: "#" + notQueuedID}},
	}
	last, read := c.FormattedAt, false
	if c.CheckedAt != nil {
		last, read = *c.CheckedAt, true
	}
	row.Caption = copy.NotQueuedDueNote(format.Date(last, now), read)
	if every := checkEvery(c.Every); every != "" {
		row.Caption = copy.NotQueuedEvery(c.ID, every) + " · " + row.Caption
	}
	if c.Suspect {
		row.Pill, row.Tone, row.Caption = copy.NotQueuedSuspect, ui.Bad, copy.NotQueuedSuspectNote
	}
	if c.CannotRead {
		row.Caption, row.Actions = row.Caption+" · "+copy.NotQueuedCannotRead(c.ID), nil
		return row
	}
	first := copy.NotQueuedInsert(c.ID)
	if c.At != "" {
		first = copy.NotQueuedAway(c.ID, c.At)
	}
	row.Caption = strings.Join([]string{row.Caption, copy.NotQueuedTakes(takes), first}, " · ")
	return row
}

// checkEvery says how often tapes are read back, or "" if nobody has said.
func checkEvery(months int) string {
	switch {
	case months <= 0:
		return ""
	case months == 1:
		return copy.NotQueuedMonthly
	case months == 12:
		return copy.NotQueuedYearly
	case months%12 == 0:
		return copy.NotQueuedYears(format.Count(months / 12))
	}
	return copy.NotQueuedMonths(format.Count(months))
}

// Archive is the button that adds the job all the same. Every page that has it names its
// own fragment.
func Archive(n collection.NotQueued, fragment string) ui.Action {
	a := ui.Action{Label: copy.NotQueuedAdd, Of: n.Name, URL: routes.CollectionArchive(n.Collection), Name: "force", Value: "true", Target: "#" + fragment}
	if n.Reason == collection.NotEnough {
		a.Label = copy.NotQueuedStart
	}
	return a
}

// Why says why something is not queued: in a few words, and in a sentence.
type Why struct {
	Short, Note string
	Tone        ui.Tone
}

// WhyNot puts the reason into words, also for the pages about collections.
func WhyNot(n collection.NotQueued) Why {
	ended := func(short string, note func(job string) string, tone ui.Tone) Why {
		text := note(strconv.FormatInt(n.Job, 10))
		switch {
		case n.Missing == 1: // any amount is enough
			text += " " + copy.NotQueuedUnlessAny
		case n.Missing > 0:
			text += " " + copy.NotQueuedUnless(format.Bytes(n.Missing))
		}
		return Why{short, text, tone}
	}
	switch n.Reason {
	case collection.NotYet:
		return Why{copy.NotQueuedSoon, copy.NotQueuedSoonNote, ui.Info}
	case collection.NotStopped:
		return Why{copy.NotQueuedStopped, copy.NotQueuedStopNote, ui.Muted}
	case collection.NotLater:
		if n.Waiting == 0 {
			return Why{copy.NotQueuedLater, copy.NotQueuedUnticked, ui.Muted}
		}
		return Why{copy.NotQueuedLater, copy.NotQueuedLaterNote, ui.Muted}
	case collection.NotEnough:
		return Why{copy.NotQueuedMissing(format.Bytes(n.Missing)), copy.NotQueuedStartsAt(format.Bytes(n.Waiting + n.Missing)), ui.Muted}
	case collection.NotCancelled:
		return ended(copy.NotQueuedCancelled, copy.NotQueuedCancelledNote, ui.Muted)
	case collection.NotFailed:
		return ended(copy.NotQueuedFailed, copy.NotQueuedFailedNote, ui.Bad)
	case collection.NotWritten:
		return ended(copy.NotQueuedNotWritten, copy.NotQueuedNotWrittenNote, ui.Warn)
	case collection.NotReached:
		return ended(copy.NotQueuedNotReached, copy.NotQueuedNotReachedNote, ui.Warn)
	case collection.NotBegun:
		return Why{copy.NotQueuedBegun, copy.NotQueuedBegunNote, ui.Info}
	case collection.NotSettled:
		return Why{copy.NotQueuedScan, copy.NotQueuedScanNote, ui.Muted}
	case collection.NotSeen:
		return Why{copy.NotQueuedNAS, copy.NotQueuedNASNote, ui.Warn}
	case collection.NotBlank:
		return Why{copy.NotQueuedBlank, copy.NotQueuedBlankNote, ui.Bad}
	case collection.NotDrivable:
		return Why{copy.NotQueuedDrive, copy.NotQueuedDriveNote, ui.Bad}
	case collection.NotTapeSized:
		return Why{copy.NotQueuedLarge, copy.NotQueuedLargeNote, ui.Bad}
	case collection.NotMoved:
		return Why{copy.NotQueuedMoving, copy.NotQueuedMovingNote, ui.Muted}
	}
	return Why{Short: strings.ReplaceAll(string(n.Reason), "_", " "), Tone: ui.Muted}
}

// ifAdded is the text of IfAdded, if somebody may press the button.
func ifAdded(ctx context.Context, row NotQueuedRowVM) string {
	if row.IfAdded == "" || len(row.Actions) == 0 || !ui.May(ctx, "POST", row.Actions[0].URL) {
		return ""
	}
	return " · " + row.IfAdded
}

func notQueuedClass(vm NotQueuedVM) string {
	if len(vm.Rows) == 0 {
		return "visually-hidden"
	}
	return ""
}
