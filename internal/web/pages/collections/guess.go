package collections

import (
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// What tapeshelf suggests, in words. The list of collections and the setup say the same.

// Why says what the files of a suggestion or of a folder look like.
func Why(reason collection.Reason, f collection.Facts) string {
	share := func(files int64) string { return format.Count(format.Percent(files, f.Files)) + " %" }
	m := copy.Measured{Files: format.CountOf(f.Files, copy.CollectionFile, copy.CollectionFileMany), OldItems: format.Count(f.OldItems())}
	if f.Newest > 0 {
		m.Newest = format.Day(time.Unix(f.Newest, 0), time.Time{}) // always with the year
	}
	if f.ChangedItems > 0 {
		m.Changed = format.Count(f.ChangedItems)
	}
	switch reason {
	case collection.ShortLived:
		m.Share = share(f.LastQuarter)
	case collection.Pictures:
		m.Share = share(f.Images)
		if f.Videos*100 >= f.Files {
			m.Videos = share(f.Videos)
		}
	case collection.SmallFiles:
		m.Share = share(f.Small)
	case collection.GrowingItems:
		m.NewItems = format.CountOf(f.NewItems, copy.CollectionItem, copy.CollectionItems)
	case collection.Quiet:
		if f.LastYear > 0 {
			m.Recent = format.Count(f.LastYear)
		}
	case collection.Replaced:
		m.Share = share(f.LastQuarter)
	case collection.OftenChanged:
		m.Share, m.InFolders = share(f.LastQuarter), f.LastQuarter*2 < f.Files
		if m.InFolders {
			m.Changed = format.Count(f.WorkedOn)
		}
	case collection.PartlyChanging:
		m.Share = share(f.Files - f.LastYear)
	}
	return copy.SuggestReason(string(reason), m)
}

// GuessFor returns the guess for a folder, or nil.
func GuessFor(folder string, s *collection.Suggestions) *collection.FolderGuess {
	i := slices.IndexFunc(s.Folders, func(f collection.FolderGuess) bool { return f.Path == folder })
	if i < 0 {
		return nil
	}
	return &s.Folders[i]
}

// shownInside is how many folders inside the guess for a folder names.
const shownInside = 3

// Guess says what a folder looks like, and what would follow. It is "" if nothing is known.
func Guess(folder string, s *collection.Suggestions, all []collection.Collection) string {
	g := GuessFor(folder, s)
	if g == nil {
		return ""
	}
	text, inside := []string{Why(g.Reason, g.Facts)}, guessInside(folder, s, all)
	switch {
	case g.Reason == collection.NotScanned:
		text = append(text, copy.GuessAfterScan)
	case g.Reason == collection.Mixed:
		if inside != "" {
			text = append(text, copy.GuessInside(inside))
		}
		inside = ""
	case g.Action == collection.GuessLeaveOut:
		text = append(text, copy.GuessLeaveOut)
	case g.Cloud:
		text = append(text, copy.GuessCloud)
	case g.With != "":
		text = append(text, copy.GuessWith(format.Path(g.With)))
	case g.Action == collection.GuessAdd:
		text = append(text, copy.GuessAddTo(nameOf(g.To, all)))
	case g.Action == collection.GuessNew:
		text = append(text, copy.GuessNew(copy.CollectionKind(string(g.Kind))))
	}
	if inside != "" {
		text = append(text, copy.GuessAlsoInside(inside))
	}
	return strings.Join(text, " ")
}

// guessInside names the folders in a folder that have guesses of their own, or is "".
func guessInside(folder string, s *collection.Suggestions, all []collection.Collection) string {
	var parts []string
	more := 0
	for _, g := range s.Folders {
		inside, ok := strings.CutPrefix(g.Path, folder+"/")
		inside = format.Path(inside)
		switch {
		case !ok || g.Action == collection.GuessNothing || g.With != "":
		case len(parts) == shownInside:
			more++
		case g.Action == collection.GuessAdd:
			parts = append(parts, copy.GuessInsideAdd(inside, nameOf(g.To, all)))
		case g.Action == collection.GuessLeaveOut:
			parts = append(parts, copy.GuessInsideLeaveOut(inside))
		default:
			parts = append(parts, copy.GuessInsideNew(inside, copy.CollectionKind(string(g.Kind))))
		}
	}
	if more > 0 {
		parts = append(parts, copy.GuessInsideMore(format.Count(more)))
	}
	return strings.Join(parts, ", ")
}

func nameOf(id string, all []collection.Collection) string {
	for _, c := range all {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}

// SuggestionVM is a collection that somebody can add as it is here.
type SuggestionVM struct {
	ID       string
	Kind     string
	KindTone ui.Tone
	Name     string
	Amount   string
	Folders  []ValueVM // Name is the path, and Label the size
	Settings string
	Why      string
	Check    string // for a suggestion to think about first
	Apart    []ApartVM
	Add      ui.Action
}

// ApartVM is a folder inside that calls for something else. LeaveOut is nil if that is a
// collection of its own.
type ApartVM struct {
	Text     string
	LeaveOut *ui.Action
}

// NewSuggestion describes a suggestion. target is the id of the fragment that has it.
func NewSuggestion(s collection.Suggestion, all *collection.Suggestions, target string) SuggestionVM {
	vm := SuggestionVM{
		ID: target + "-" + s.ID, Kind: copy.CollectionKind(string(s.Kind)), KindTone: kindTone(s.Kind),
		Name: s.Name, Amount: folderAmounts(s.Facts.Files, s.Facts.Bytes), Why: Why(s.Reason, s.Facts),
		Settings: settings(collection.Collection{Settings: s.Settings, Copies: 1}, listFacts{}),
		Add:      ui.Action{Label: copy.SuggestAdd, Of: s.Name, URL: routes.SuggestionAccept(s.ID), Target: "#" + target, Kind: ui.BtnSolid},
	}
	if a := s.Settings.Archive; a != nil {
		if a.PackBelow > 0 {
			vm.Settings += " · " + copy.SuggestPacks(format.BinaryBytes(a.PackBelow))
		}
		start := ""
		if a.StartVolumeAt > 0 {
			start = format.Bytes(a.StartVolumeAt)
		}
		vm.Settings += " · " + copy.SuggestStart(start)
	}
	switch s.Reason {
	case collection.Replaced:
		vm.Check = copy.SuggestCheck
	case collection.PartlyChanging, collection.FewFiles, collection.SameDate, collection.Unclear:
		vm.Why += " " + copy.SuggestGuess
	}
	if len(s.Folders) == 1 && s.Small() {
		vm.Why += " " + copy.SuggestOwnTape
	}
	for _, in := range s.Apart {
		path, size := format.Path(in.Path), format.Bytes(in.Bytes)
		if in.Kind != "" {
			vm.Apart = append(vm.Apart, ApartVM{Text: copy.SuggestApart(path, size, copy.CollectionKind(string(in.Kind)))})
			continue
		}
		vm.Apart = append(vm.Apart, ApartVM{copy.SuggestPasses(path, size), &ui.Action{
			Label: copy.CollectionUndecidedLeaveOut, Of: path, URL: routes.Exclusions(), Method: "PUT", Name: fieldLeaveOut, Value: in.Path, Target: "#" + target, Size: ui.Size32,
		}})
	}
	for _, folder := range s.Folders {
		one := ValueVM{Name: format.Path(folder)}
		if len(s.Folders) == 1 {
			one.Label = format.Bytes(s.Facts.Bytes)
		} else if g := GuessFor(folder, all); g != nil {
			one.Label = format.Bytes(g.Facts.Bytes)
		}
		vm.Folders = append(vm.Folders, one)
	}
	return vm
}

// AcceptedAs adds to a QuickVM from which suggestion it came, and the way back.
func (vm *QuickVM) AcceptedAs(s collection.AcceptedSuggestion, target string) {
	vm.Origin, vm.Why = copy.DataSuggested, Why(s.Reason, s.Facts)
	if s.CanUndo {
		vm.Undo = &ui.Action{Label: copy.SuggestUndo, Of: vm.Name, URL: routes.SuggestionAccept(s.ID), Method: "DELETE", Target: "#" + target, Size: ui.Size32}
	}
}
