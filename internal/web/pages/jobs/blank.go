package jobs

import (
	"strconv"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// BlankVM is how many blank tapes there are, and what for.
type BlankVM struct {
	ID          string // the ids in it begin with it
	Count       string // "" if nobody has counted them
	Fewer, More ui.Action
	Notes       []string
	Warn        bool // some have to be bought, which the last note says
}

// NewBlank has the number and its buttons. fragment is the one that shows it.
func NewBlank(have int, counted bool, id, fragment string) BlankVM {
	vm := BlankVM{ID: id}
	if counted {
		vm.Count = strconv.Itoa(have)
	} else {
		have = 0
	}
	button := func(label, glyph, key string, to int) ui.Action {
		return ui.Action{
			Label: label, Glyph: glyph, URL: routes.BlankTapes(), Method: "PUT",
			Name: "count", Value: strconv.Itoa(max(to, 0)), Key: key, Target: "#" + fragment, Size: ui.Size36, Disabled: to < 0, Repeats: true,
		}
	}
	vm.Fewer, vm.More = button(copy.BlankTapesFewer, "−", "fewer", have-1), button(copy.BlankTapesMore, "+", "more", have+1)
	return vm
}

// BlankOf also says what the tapes are planned for, and how many to buy.
func BlankOf(o app.Overview, id, fragment string) BlankVM {
	vm := NewBlank(o.Blank, !o.NotCounted, id, fragment)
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
