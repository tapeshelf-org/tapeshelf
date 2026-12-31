package collections

import (
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// KeepTwoVM is the button with which a collection keeps two copies from now on. Pages about
// tapes have it, and it answers with a fragment of theirs. What follows is in the question.
type KeepTwoVM struct {
	ID     string
	Values []ValueVM
	Button ui.Action // without a label if there is nothing to offer
}

// SuggestVM suggests a second copy.
type SuggestVM struct{ Title, Why string }

// newSuggestTwo returns the suggestion for a collection of a kind with a number of copies, or nil
// if the kind gets none or keeps as many already. A new collection has 1 copy all the same; see
// "Settings and their defaults" in docs/product.md.
func newSuggestTwo(kind collection.Kind, copies int) *SuggestVM {
	if copies >= app.SuggestedCopies(kind) {
		return nil
	}
	return &SuggestVM{Title: copy.CollectionSuggestTwo, Why: copy.CollectionSuggestTwoWhy}
}

// CanKeepTwo says whether a collection has the button. A stopped one gets no new tapes. The
// second copy of snapshots is a chain of its own, so its settings explain that.
func CanKeepTwo(c collection.Collection) bool {
	return c.Copies == 1 && c.State == collection.Active && c.Kind != collection.Snapshot
}

// NewKeepTwo returns the button for a collection that CanKeepTwo. fragment is the id of the
// fragment with which it answers.
func NewKeepTwo(c collection.Collection, follows app.SecondCopies, places []library.Place, fragment string) KeepTwoVM {
	vm := KeepTwoVM{ID: fragment + "-keep-two-" + c.ID}
	// Only what the user changes here is stored, and not if somebody else was faster: see
	// SettingsHandler.read.
	send := func(field, was, value string) {
		vm.Values = append(vm.Values, ValueVM{Name: wasPrefix + field, Value: was}, ValueVM{Name: field, Value: value})
	}
	send(fieldCopies, "1", "2")
	place := ""
	if len(c.CopyPlaces) > 0 && c.CopyPlaces[0] != "" {
		place = format.PlaceName(places, c.CopyPlaces[0])
	} else {
		for _, p := range places {
			if !p.HasDrive {
				place = p.Name
				send(fieldCopyPlaces, "", p.ID)
				break
			}
		}
	}
	vm.Button = ui.Action{
		Label: copy.TapeKeepTwo(c.Name), URL: routes.Collection(c.ID), Method: "PATCH", Target: "#" + fragment, Form: vm.ID, Kind: ui.BtnSolid,
		Confirm: whatFollows(c.Name, follows, place),
	}
	return vm
}

// whatFollows says it with numbers as far as anybody knows them.
func whatFollows(name string, s app.SecondCopies, place string) string {
	text := []string{copy.KeepTwoAsk(name)}
	if place != "" {
		text = append(text, copy.KeepTwoPlace(place))
	} else {
		text = append(text, copy.KeepTwoNoPlace)
	}
	if s.Full > 0 {
		takes := ""
		if s.Takes > 0 {
			takes = format.About(s.Takes)
		}
		tapes := copy.KeepTwoNoTape
		if s.Tapes() > 0 {
			tapes = format.CountOf(s.Tapes(), "blank tape", "blank tapes")
		}
		text = append(text, copy.KeepTwoFull(format.CountOf(s.Full, "full volume", "full volumes"), tapes, takes, s.Full == 1))
		switch buy := s.Blank.ToBuy - s.Blank.Spare; {
		case s.Tapes() == 0:
		case s.Blank.NotCounted:
			text = append(text, copy.KeepTwoNotCounted)
		case buy > 0:
			text = append(text, copy.KeepTwoBuy(format.CountOf(s.Blank.Blank, "blank tape", "blank tapes"), format.Count(buy)))
		default:
			text = append(text, copy.KeepTwoEnough(format.CountOf(s.Blank.Blank, "blank tape", "blank tapes")))
		}
	}
	text = append(text, copy.KeepTwoLater(s.Full > 0))
	return strings.Join(text, " ")
}
