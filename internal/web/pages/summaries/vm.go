package summaries

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// PageVM is the whole page. Its two parts change by themselves.
type PageVM struct {
	Shell      layout.ShellVM
	Head, Body templ.Component
}

// HeadVM is what is above the frame.
type HeadVM struct {
	ID, Name, Sub string
	SettingsURL   string
	Update        *ui.Action // nil without an exporter, and if the box has the button
	Note          *NoteVM
	Tapes         *TapesVM // nil if no tape has an entry
}

// TapesVM is the menu for one tape, and what there is to say about it.
type TapesVM struct {
	// ID is another one for other tapes in the menu, so a choice that is not sent yet stays until
	// then.
	ID, URL string
	Options []OptionVM
	// The rest is empty for all tapes.
	Tape, Is string // "T007", "is at Home"
	Bad      bool   // nobody can read the tape now
	Entries  string
	Own      string // which summary the tape itself has, if it is not this one
}

// OptionVM is a tape in the menu. Value is empty for all of them.
type OptionVM struct {
	Value, Label string
	Selected     bool
}

// NoteVM is a box that says why the summary is not as it should be.
type NoteVM struct {
	Kind        ui.BoxKind
	Title, Text string
	Action      *ui.Action
}

// BodyVM is the frame, or with an empty FrameURL what is there in place of it.
type BodyVM struct {
	ID, FrameURL, FrameTitle string
	Sandbox                  string // what the frame may do
	EntryURL                 string
	Chosen                   ChosenVM
	Empty                    EmptyVM
}

// ChosenVM is the line about the entry that was chosen in the frame.
type ChosenVM struct {
	ID, Hint                string
	Title, Path, RestoreURL string
}

// EmptyVM is for a collection without a summary.
type EmptyVM struct {
	Title, Text, How string
	AddURL           string
}

// chosenID is the line about a chosen entry, which the form in the body asks for.
const chosenID = "summary-chosen"

func newHead(d data, now time.Time) HeadVM {
	c, s := d.collection, d.summary
	vm := HeadVM{ID: sse.ID(headID, d.arg), Name: c.Name, SettingsURL: routes.CollectionSettings(c.ID), Sub: copy.SummaryNoOne}
	last, good := s.Last, d.good() != nil
	if good {
		vm.Sub = sub(c, s, now)
	}
	if s.Exporter == nil {
		if good && last.Kept > 0 {
			one, many := last.Called()
			entries := format.CountOf(last.Kept, one, many)
			vm.Note = &NoteVM{Kind: ui.BoxInfo, Title: copy.SummaryKept, Text: copy.SummaryKeptText(entries, last.Kept == 1)}
		}
		return vm
	}
	if !good {
		vm.Sub = copy.Summary + "."
	}
	vm.Update = &ui.Action{Label: copy.ExporterUpdate, URL: routes.CollectionSummaryUpdate(c.ID), Target: "#" + vm.ID, Size: ui.Size44}
	if r := s.Running; r != nil {
		// What was wrong before says nothing about this question.
		vm.Update.Busy = true
		vm.Sub += " " + copy.SummaryAsking(format.DateTime(r.Since, now)) + "."
		return vm
	}
	if last == nil || last.Failure == nil {
		return vm
	}
	again := *vm.Update
	again.Label, again.Kind, again.Size = copy.SummaryTryAgain, ui.BtnPrimary, ui.Size36
	vm.Update = nil
	note := NoteVM{Kind: ui.BoxWarn, Title: copy.SummaryFirstFailed, Action: &again}
	stays := copy.SummaryFirstGoesOn
	if good {
		note.Title, stays = copy.SummaryFrom(format.Date(last.At, now)), copy.SummaryGoesOn
	}
	note.Text = copy.SummaryFailed(format.Date(last.Failure.At, now), last.Failure.Message) + " " + stays
	vm.Note = &note
	return vm
}

// newTapes returns nil if there is nothing to choose.
func newTapes(d data, tapes []library.Tape, places []library.Place, trips []library.Trip, now time.Time) *TapesVM {
	if d.tape != nil && !slices.ContainsFunc(tapes, func(t library.Tape) bool { return t.ID == d.tape.Tape.ID }) {
		tapes = append(slices.Clone(tapes), d.tape.Tape) // the menu always says what is chosen
	}
	if len(tapes) == 0 {
		return nil
	}
	id := d.collection.ID
	vm := &TapesVM{URL: routes.CollectionSummary(id), Options: []OptionVM{{Label: copy.SummaryAllTapes, Selected: d.tape == nil}}}
	ids := []string{d.arg}
	for _, t := range tapes {
		label := t.ID + " · " + t.Name
		if t.Copy > 1 {
			label += ", " + copy.SummaryTapeCopy(strconv.Itoa(t.Copy))
		}
		vm.Options = append(vm.Options, OptionVM{t.ID, label, d.tape != nil && t.ID == d.tape.Tape.ID})
		ids = append(ids, t.ID)
	}
	vm.ID = sse.ID("summary-tapes", strings.Join(ids, " "))
	last := d.good()
	if d.tape == nil || last == nil {
		return vm
	}
	t := d.tape.Tape
	one, many := last.Called()
	vm.Tape, vm.Entries = t.ID, format.CountOf(d.tape.Entries, one, many)
	vm.Is, vm.Bad = whereIs(t, places, trips)
	if d.tape.Entries > 0 {
		vm.Own = ownSummary(*d.tape, *last, now)
	}
	return vm
}

// whereIs says where a tape is or what has become of it, in words that follow its number.
func whereIs(t library.Tape, places []library.Place, trips []library.Trip) (is string, bad bool) {
	name := func(id string) string {
		for _, p := range places {
			if p.ID == id {
				return p.Name
			}
		}
		return id
	}
	at := ""
	if t.Place != "" {
		at = copy.SummaryTapeAt(name(t.Place))
	}
	for _, trip := range trips {
		if t.Trip != 0 && trip.ID == t.Trip {
			at = copy.SummaryTapeOnWay(name(trip.To))
		}
	}
	join := func(what string) string { return strings.TrimSuffix(what+" · "+strings.TrimPrefix(at, "is "), " · ") }
	switch t.Condition {
	case library.Lost:
		if t.Place == "" {
			return copy.SummaryTapeLost, true
		}
		return copy.SummaryTapeLostAt(name(t.Place)), true
	case library.Destroyed:
		return copy.SummaryTapeGone, true
	case library.Damaged:
		return join(copy.SummaryTapeDamaged), true
	case library.Replaced:
		if t.ReplacedBy == "" {
			return copy.SummaryTapeReplaced, true
		}
		return copy.SummaryTapeReplacedBy(t.ReplacedBy), true
	case library.Retired:
		return join(copy.SummaryTapeRetired), false
	}
	return at, false
}

// ownSummary says what somebody finds on the tape itself, if it is not what the frame shows.
func ownSummary(of describing.OfTape, last catalog.Summary, now time.Time) string {
	more := !of.Tape.Full && of.Tape.Condition == library.OK
	switch {
	case of.Own == nil && !more:
		return copy.SummaryOnlyHere
	case of.Own == nil:
		return copy.SummaryTapeNone + " " + copy.SummaryTapeNext
	case of.Own.GeneratedAt.Unix() == last.GeneratedAt.Unix():
		return ""
	}
	one, many := last.Called()
	text := copy.SummaryTapeOwn(format.Date(of.Own.GeneratedAt, now), format.CountOf(of.Own.Entries, one, many))
	switch {
	case more:
		text += " " + copy.SummaryTapeNext
	case of.Tape.Full:
		text += " " + copy.SummaryTapeKeeps
	}
	return text
}

// sub says whose summary it is, from when, and what is missing.
func sub(c collection.Collection, s describing.Summary, now time.Time) string {
	last := s.Last
	// The frame has them all, and says it in the same way.
	all := last.Entries + last.Kept
	entries := format.CountOf(all, last.Entry.One, last.Entry.Many)
	if last.Things < all {
		entries = copy.SummaryVersions(format.CountOf(last.Things, last.Entry.One, last.Entry.Many), format.Count(all))
	}
	text := copy.SummarySub(entries, last.Exporter.Name, format.DateTime(last.At, now))
	if last.ItemsWithout > 0 {
		text += " · " + copy.ExporterItemsWithout(format.Count(last.ItemsWithout), last.ItemsWithout == 1)
	}
	if p := s.Pictures; p != nil && p.Waiting > 0 {
		text += " · " + copy.ExporterPicturesWaiting(format.Count(p.Waiting), p.Waiting == 1)
	}
	text += "."
	if !c.HasTape() && s.Exporter != nil {
		text += " " + copy.SummaryNothingOnTape(queued(c))
	}
	return text
}

// queued returns the first volume that a job is going to write, and its tape.
func queued(c collection.Collection) (volume, tape string) {
	for _, v := range c.Volumes {
		for _, one := range v.Copies {
			if one.State == library.CopyQueued && one.Tape != "" {
				return strconv.Itoa(v.Number), one.Tape
			}
		}
	}
	return "", ""
}

func newBody(d data, v *app.SummaryView) BodyVM {
	c, s := d.collection, d.summary
	vm := BodyVM{ID: sse.ID(bodyID, d.arg)}
	// The first summary can have come after s was read. Then its event brings the frame.
	if v != nil && s.Last != nil {
		vm.FrameURL, vm.FrameTitle = routes.CollectionSummaryView(c.ID, v.Key), copy.SummaryFrame(c.Name)
		if d.tape != nil {
			vm.FrameTitle = copy.SummaryFrame(d.tape.Tape.ID + " " + d.tape.Tape.Name)
		}
		vm.Sandbox, vm.EntryURL = summary.ViewSandbox, routes.CollectionSummaryEntry(c.ID)
		vm.Chosen = ChosenVM{ID: sse.ID(chosenID, c.ID), Hint: copy.SummaryChoose(s.Last.Entry.One)}
		return vm
	}
	last := d.good()
	switch {
	case c.Kind == collection.Snapshot:
		vm.Empty = EmptyVM{Title: copy.SummaryNotForKind, Text: copy.SummaryNotForKind2}
	case d.tape != nil && last != nil:
		vm.Empty = EmptyVM{Title: copy.SummaryTapeEmpty(d.tape.Tape.ID), Text: copy.SummaryTapeEmptyText(last.Exporter.Name)}
	case s.Exporter == nil:
		vm.Empty = EmptyVM{Title: copy.SummaryNone, Text: copy.SummaryNoneText, How: copy.SummaryNoneHow, AddURL: routes.CollectionSettings(c.ID)}
	default:
		vm.Empty = EmptyVM{Title: copy.SummaryFirst, Text: copy.SummaryFirstText}
	}
	return vm
}
