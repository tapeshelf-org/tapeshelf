package summaries

import (
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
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

func newHead(c collection.Collection, s describing.Summary, now time.Time) HeadVM {
	vm := HeadVM{ID: sse.ID(headID, c.ID), Name: c.Name, SettingsURL: routes.CollectionSettings(c.ID), Sub: copy.SummaryNoOne}
	last := s.Last
	good := last != nil && last.Run != 0
	if good {
		vm.Sub = sub(c, s, now)
	}
	if s.Exporter == nil {
		if good && last.Kept > 0 {
			entries := format.CountOf(last.Kept, last.Entry.One, last.Entry.Many)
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

// sub says whose summary it is, from when, and what is missing.
func sub(c collection.Collection, s describing.Summary, now time.Time) string {
	last := s.Last
	// The frame has them all.
	text := copy.SummarySub(format.CountOf(last.Entries+last.Kept, last.Entry.One, last.Entry.Many), last.Exporter.Name, format.DateTime(last.At, now))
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

func newBody(c collection.Collection, s describing.Summary, v *app.SummaryView) BodyVM {
	vm := BodyVM{ID: sse.ID(bodyID, c.ID)}
	// The first summary can have come after s was read. Then its event brings the frame.
	if v != nil && s.Last != nil {
		vm.FrameURL, vm.FrameTitle = routes.CollectionSummaryView(c.ID, v.Key), copy.SummaryFrame(c.Name)
		vm.Sandbox, vm.EntryURL = summary.ViewSandbox, routes.CollectionSummaryEntry(c.ID)
		vm.Chosen = ChosenVM{ID: sse.ID(chosenID, c.ID), Hint: copy.SummaryChoose(s.Last.Entry.One)}
		return vm
	}
	switch {
	case c.Kind == collection.Snapshot:
		vm.Empty = EmptyVM{Title: copy.SummaryNotForKind, Text: copy.SummaryNotForKind2}
	case s.Exporter == nil:
		vm.Empty = EmptyVM{Title: copy.SummaryNone, Text: copy.SummaryNoneText, How: copy.SummaryNoneHow, AddURL: routes.CollectionSettings(c.ID)}
	default:
		vm.Empty = EmptyVM{Title: copy.SummaryFirst, Text: copy.SummaryFirstText}
	}
	return vm
}
