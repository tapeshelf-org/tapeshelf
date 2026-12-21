package jobs

import (
	"context"
	"strconv"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
)

// BlankVM is how many blank tapes there are, and what for. The form is the same as on the page
// Plan of the setup.
type BlankVM struct {
	Count string // "" if nobody has counted them
	Notes []string
	Warn  bool // some have to be bought
}

// NotifyVM has a line for every channel that gets messages.
type NotifyVM struct{ Lines []NotifyLineVM }

type NotifyLineVM struct{ Channel, What string }

func (h *Handler) blank(ctx context.Context) (templ.Component, error) {
	o, err := h.app.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return Blank(newBlank(o)), nil
}

func (h *Handler) notify(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Messages(ctx)
	if err != nil {
		return nil, err
	}
	return Notify(newNotify(all)), nil
}

func countOfBlank(b app.BlankTapes) string {
	if b.NotCounted {
		return copy.JobsBlankNone
	}
	return format.Count(b.Blank)
}

func newBlank(o app.Overview) BlankVM {
	var vm BlankVM
	note := func(text string) { vm.Notes = append(vm.Notes, text) }
	if o.InDrives > o.Blank {
		note(copy.JobsBlankInDrive(format.Count(o.InDrives), o.InDrives == 1))
	}
	if o.NotCounted {
		note(copy.JobsBlankUncounted)
		if n := o.Needed(); n > 0 {
			note(copy.JobsBlankNeeded(format.CountOf(n, "blank tape", "blank tapes")))
		}
		return vm
	}
	vm.Count = strconv.Itoa(o.Blank)
	numbers := plannedFor(o)
	switch {
	case o.Planned == 0 && o.Blank > 0:
		note(copy.JobsBlankUnplanned)
	case o.Planned == 0:
	case o.Planned > max(o.Blank, o.InDrives):
		note(copy.JobsBlankQueue(format.Count(o.Planned)))
	case o.Planned == len(numbers):
		note(copy.JobsBlankPlannedFor(numbers))
	default:
		note(copy.JobsBlankPlanned(format.Count(o.Planned), o.Planned == 1))
	}
	if o.ToBuy > 0 {
		what := ""
		switch short := o.ToBuy - o.Spare; {
		case short == 0:
			what = copy.JobsBlankToSpare
		case short == 1 && len(o.MissingCopies) == 1: // without it, there would be enough
			what = copy.JobsBlankForCopy(format.Count(o.MissingCopies[0].Copy), o.MissingCopies[0].Name)
		}
		vm.Warn = o.ToBuy > o.Spare
		note(copy.JobsBlankBuy(format.Count(o.ToBuy), what))
	}
	return vm
}

// plannedFor returns the numbers of the blank tapes that the jobs in the queue were promised, in
// the order of the queue. They are known for the next volume of each job only.
func plannedFor(o app.Overview) (numbers []string) {
	for _, c := range o.TapeChanges {
		if c.Blank && c.Tape != "" {
			numbers = append(numbers, c.Tape)
		}
	}
	return numbers
}

func newNotify(all []app.Messages) NotifyVM {
	var vm NotifyVM
	for _, m := range all {
		var what []string
		for _, e := range m.Events {
			what = append(what, copy.JobsNotifyEvent(string(e)))
		}
		vm.Lines = append(vm.Lines, NotifyLineVM{Channel: copy.JobsNotifyChannel(string(m.Channel)), What: copy.JobsNotifyWhat(what)})
	}
	return vm
}
