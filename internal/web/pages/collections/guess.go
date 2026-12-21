package collections

import (
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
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
	text := Why(g.Reason, g.Facts)
	switch {
	case g.Reason == collection.NotScanned:
		return text + " " + copy.GuessAfterScan
	case g.Reason == collection.Mixed:
		return text + " " + guessInside(folder, s, all)
	case g.Action == collection.GuessAdd:
		return text + " " + copy.GuessAddTo(nameOf(g.To, all))
	case g.Action == collection.GuessNew:
		return text + " " + copy.GuessNew(copy.CollectionKind(string(g.Kind)))
	case g.Action == collection.GuessLeaveOut:
		return text + " " + copy.GuessLeaveOut
	}
	return text
}

// guessInside names the folders in a folder that have guesses of their own.
func guessInside(folder string, s *collection.Suggestions, all []collection.Collection) string {
	var parts []string
	more := 0
	for _, g := range s.Folders {
		inside, ok := strings.CutPrefix(g.Path, folder+"/")
		switch {
		case !ok || g.Action == collection.GuessNothing:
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
	return copy.GuessInside(strings.Join(parts, ", "))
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
	Add      ui.Action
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
	for _, folder := range s.Folders {
		one := ValueVM{Name: folder}
		if g := GuessFor(folder, all); g != nil {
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
