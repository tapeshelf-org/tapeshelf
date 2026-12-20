package jobs

import (
	"context"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// NotQueuedVM is what no tape has and no job is going to write.
type NotQueuedVM struct{ Rows []NotQueuedRowVM }

type NotQueuedRowVM struct {
	ID, Title, Caption string
	Later              ui.Link // to the choice of the items; its label is "" without any
	Pill               string
	Tone               ui.Tone
	Actions            []ui.Action
}

func (h *Handler) notQueued(ctx context.Context) (templ.Component, error) {
	all, err := h.app.NotQueued(ctx)
	if err != nil {
		return nil, err
	}
	return NotQueued(newNotQueued(all)), nil
}

func newNotQueued(all []collection.NotQueued) NotQueuedVM {
	var vm NotQueuedVM
	for _, n := range all {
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
	return vm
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
		if n.Missing > 0 {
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
	case collection.NotBlank:
		return Why{copy.NotQueuedBlank, copy.NotQueuedBlankNote, ui.Bad}
	case collection.NotDrivable:
		return Why{copy.NotQueuedDrive, copy.NotQueuedDriveNote, ui.Bad}
	case collection.NotTapeSized:
		return Why{copy.NotQueuedLarge, copy.NotQueuedLargeNote, ui.Bad}
	}
	return Why{Short: strings.ReplaceAll(string(n.Reason), "_", " "), Tone: ui.Muted}
}

func notQueuedClass(vm NotQueuedVM) string {
	if len(vm.Rows) == 0 {
		return "visually-hidden"
	}
	return ""
}
