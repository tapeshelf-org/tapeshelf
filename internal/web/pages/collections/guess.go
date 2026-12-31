package collections

import (
	"path"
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

// Guesses finds the guesses for folders, of which there can be tens of thousands.
type Guesses struct {
	of map[string]*collection.FolderGuess // by the path
	// inside are those that say what to do with a folder of their own, by the paths of all
	// folders around it.
	inside map[string][]*collection.FolderGuess
}

func NewGuesses(s *collection.Suggestions) Guesses {
	all := Guesses{map[string]*collection.FolderGuess{}, map[string][]*collection.FolderGuess{}}
	for i := range s.Folders {
		g := &s.Folders[i]
		all.of[g.Path] = g
		if g.Action == collection.GuessNothing || g.With != "" {
			continue
		}
		for up := path.Dir(g.Path); up != path.Dir(up); up = path.Dir(up) {
			all.inside[up] = append(all.inside[up], g)
		}
	}
	return all
}

// For returns the guess for a folder, or nil.
func (s Guesses) For(folder string) *collection.FolderGuess { return s.of[folder] }

// shownInside is how many folders inside the guess for a folder names.
const shownInside = 3

// Text says what a folder looks like, and what would follow. It is "" if nothing is known.
func (s Guesses) Text(folder string, all []collection.Collection) string {
	g := s.For(folder)
	if g == nil {
		return ""
	}
	text, inside := []string{Why(g.Reason, g.Facts)}, s.insideOf(folder, all)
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

// insideOf names the folders in a folder that have guesses of their own, or is "".
func (s Guesses) insideOf(folder string, all []collection.Collection) string {
	var parts []string
	guesses := s.inside[folder]
	for _, g := range guesses[:min(len(guesses), shownInside)] {
		inside := format.Path(strings.TrimPrefix(g.Path, folder+"/"))
		switch {
		case g.Action == collection.GuessAdd:
			parts = append(parts, copy.GuessInsideAdd(inside, nameOf(g.To, all)))
		case g.Action == collection.GuessLeaveOut:
			parts = append(parts, copy.GuessInsideLeaveOut(inside))
		default:
			parts = append(parts, copy.GuessInsideNew(inside, copy.CollectionKind(string(g.Kind))))
		}
	}
	if more := len(guesses) - len(parts); more > 0 {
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
	More     string    // folders that are not shown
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

// shownFolders is how many folders of a suggestion or of a card have a name on the page. There can be
// thousands of small ones.
const shownFolders = 100

// NewSuggestion describes a suggestion. target is the id of the fragment that has it.
func NewSuggestion(s collection.Suggestion, all Guesses, target string) SuggestionVM {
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
		shown, size := format.Path(in.Path), format.Bytes(in.Bytes)
		if in.Kind != "" {
			vm.Apart = append(vm.Apart, ApartVM{Text: copy.SuggestApart(shown, size, copy.CollectionKind(string(in.Kind)))})
			continue
		}
		vm.Apart = append(vm.Apart, ApartVM{copy.SuggestPasses(shown, size), &ui.Action{
			Label: copy.CollectionUndecidedLeaveOut, Of: shown, URL: routes.Exclusions(), Method: "PUT", Name: fieldLeaveOut, Value: in.Path, Target: "#" + target, Size: ui.Size32,
		}})
	}
	for _, folder := range s.Folders[:min(len(s.Folders), shownFolders)] {
		one := ValueVM{Name: format.Path(folder)}
		if len(s.Folders) == 1 {
			one.Label = format.Bytes(s.Facts.Bytes)
		} else if g := all.For(folder); g != nil {
			one.Label = format.Bytes(g.Facts.Bytes)
		}
		vm.Folders = append(vm.Folders, one)
	}
	if more := len(s.Folders) - len(vm.Folders); more > 0 {
		vm.More = copy.FoldersNotShown(format.Count(more))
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
