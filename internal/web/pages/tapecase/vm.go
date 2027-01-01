package tapecase

import (
	"strconv"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM is the page about a tape.
type PageVM struct {
	Number string
	Name   string // what the tape is
	Label  string // which cartridge belongs into the case
	Error  string // of the last click
	Done   string // what the last click did
	// Notice is about a tape that does not count any more. Tone is its box.
	Notice string
	Tone   ui.BoxKind
	Found  FoundVM // the way back of a tape that is in somebody's hand; empty if there is none

	Where, WhereNote     string
	Belongs, BelongsNote string // empty if nobody has an opinion
	WrongPlace           bool
	Facts                []Fact

	ArriveURL string
	Here      Choice // the likely place; empty if nobody can say where the tape is
	Others    []Choice

	SummaryURL string // of what is on the tape; "" if there is nothing to show
}

// FoundVM leads to the page with the button for a tape that can count again.
type FoundVM struct {
	Label     string
	ActionURL string // of that button; who may not press it gets no link to the page
	PageURL   string
}

// Fact is a line about the tape.
type Fact struct{ Label, Text string }

// Choice is a place where the tape can be.
type Choice struct{ Place, Label string }

// MessageVM is the page about a number without a tape.
type MessageVM struct{ Number, Title, Text string }

// justNow is how long the page says what the click did. After it, the page is loaded
// again with a GET, which cannot know that there was a click.
const justNow = 2 * time.Minute

func newPage(c library.Case, problem string, now time.Time) PageVM {
	t := c.Tape
	vm := PageVM{
		Number: c.Number, Name: t.Name, Label: copy.CaseLabel(t.ID, t.Barcode), Error: problem,
		ArriveURL: routes.TapeArrive(c.Number),
	}
	if t.Copy > 1 {
		vm.Name = copy.CaseCopyOf(t.Name, strconv.Itoa(t.Copy), c.Original)
	}
	vm.Notice, vm.Tone = notice(t)
	if t.Condition == library.Lost {
		vm.Found = FoundVM{copy.TapeMarkFound, routes.TapeFound(c.Number), routes.TapeLost(c.Number)}
	} else if t.Condition == library.Replaced {
		vm.Found = FoundVM{copy.TapeKeep, routes.TapeKeep(c.Number), routes.TapeLost(c.Number)}
	}
	name := func(id string) string {
		for _, p := range c.Places {
			if p.ID == id {
				return p.Name
			}
		}
		return id
	}

	likely := t.Place
	if c.Trip != nil {
		vm.Where = copy.CaseOnTheWay + ": " + copy.CaseRoute(name(c.Trip.From), name(c.Trip.To))
		vm.WhereNote = copy.CasePacked(format.Date(c.Trip.Date, now), name(c.Trip.To))
		likely = c.Trip.To
	} else {
		vm.Where, vm.WhereNote = copy.CaseIsAt+" "+name(t.Place), copy.CaseNeverConfirmed
		if t.WrittenAt == nil {
			vm.WhereNote = copy.CaseEmptyThere
		}
		if t.PlacedAt != nil {
			vm.WhereNote = copy.CaseConfirmed(format.DateTime(*t.PlacedAt, now))
			if problem == "" && now.Sub(*t.PlacedAt) < justNow {
				vm.Done = copy.CaseArrived(t.ID, name(t.Place))
			}
		}
		if c.Belongs != "" && vm.Done == "" {
			likely = c.Belongs
		}
	}
	if c.Belongs != "" {
		vm.Belongs, vm.BelongsNote = copy.CaseBelongs+" "+name(c.Belongs), reason(c)
		vm.WrongPlace = c.Trip == nil && c.Belongs != t.Place
		if c.Trip == nil && !vm.WrongPlace {
			vm.Belongs = copy.CaseRight
		}
	}
	vm.Facts = facts(c, now)

	if t.Condition == library.Lost || t.Condition == library.Destroyed {
		// Nobody knows where it is, so the page must not sound as if somebody did.
		vm.Where, vm.WhereNote, vm.Belongs, vm.Done = "", "", "", ""
		return vm
	}
	for _, p := range c.Places {
		switch {
		case c.InDrive && !p.HasDrive:
			continue // it must be ejected first
		case c.InDrive && t.Place == p.ID && c.Trip == nil:
			continue // everybody knows that
		case p.ID == likely || c.InDrive:
			vm.Here = Choice{p.ID, copy.CaseHere + ": " + p.Name}
		default:
			vm.Others = append(vm.Others, Choice{p.ID, p.Name})
		}
	}
	if c.InDrive {
		vm.Where, vm.WhereNote = copy.CaseIsInDrive, ""
	}
	return vm
}

func notice(t library.Tape) (text string, tone ui.BoxKind) {
	switch t.Condition {
	case library.Lost:
		return copy.CaseLost, ui.BoxWarn
	case library.Damaged:
		return tapes.Damaged(t), ui.BoxWarn
	case library.Destroyed:
		return copy.CaseDestroyed, ui.BoxBad
	case library.Replaced:
		return copy.CaseReplaced(t.ReplacedBy), ui.BoxInfo
	case library.Retired:
		return tapes.Retired(t), ui.BoxInfo
	case library.Standby:
		return copy.CaseStandby, ui.BoxInfo
	}
	if t.Mark != nil && t.Role() != "" {
		// An old tape that still counts, as a copy of the one that has taken its place.
		return copy.CaseOlderCopy(t.Mark.Main, t.Role()), ui.BoxInfo
	}
	return "", ""
}

func reason(c library.Case) string {
	switch c.Reason {
	case library.ForCopy:
		return copy.CaseForCopy
	case library.ForCheck:
		return copy.CaseForCheck
	case library.ForJob:
		return copy.CaseForJob(strconv.FormatInt(c.Job, 10))
	case library.ForMore:
		return copy.CaseForMore
	}
	return ""
}

func facts(c library.Case, now time.Time) []Fact {
	t := c.Tape
	contents := copy.CaseEmpty
	if c.Files > 0 {
		contents = format.CountOf(c.Files, "file", "files") + ", " + format.Bytes(t.Usage.Used())
	}
	all := []Fact{{copy.CaseContents, contents}}
	if t.WrittenAt != nil {
		all = append(all, Fact{copy.CaseWrittenLast, format.Date(*t.WrittenAt, now)})
	}
	if t.Note != "" {
		all = append(all, Fact{copy.CaseNote, t.Note})
	}
	return all
}

// newMessage returns nil for a number that has a tape.
func newMessage(c library.Case) *MessageVM {
	switch c.Kind {
	case library.CaseReserved:
		return &MessageVM{c.Number, copy.CaseNoTape, copy.CaseReserved(c.Number, c.Tape.Name)}
	case library.CasePrinted:
		return &MessageVM{c.Number, copy.CaseNoTape, copy.CasePrinted(c.Number)}
	case library.CaseUnused:
		return &MessageVM{c.Number, copy.CaseNotThere, copy.CaseUnused(c.Number)}
	case library.CaseUnknown:
		return &MessageVM{c.Number, copy.CaseNotThere, copy.CaseUnknown(c.Number)}
	}
	return nil
}
