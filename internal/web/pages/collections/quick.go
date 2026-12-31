package collections

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// QuickVM is a collection with the settings that matter at the beginning, for the setup.
// Every change is saved at once, by the same action as that of the page Collection
// settings, which has the rest.
type QuickVM struct {
	ID         string
	Collection string // its id
	Form       ui.InstantProps
	Settings   SettingsVM // its fields, with what they were before
	Kind       ValueVM
	KindTone   ui.Tone
	// They say which settings there are.
	Snapshot, Photos bool
	Stripe           ui.Fill
	Name             string
	Amount           string
	Folders          []OwnFolderVM // the largest ones, if there are many
	MoreFolders      string        // "and 7 more", or ""
	FoldersURL       string
	Counts           ui.LazyProps
	Counting         string // in place of Counts, while nobody knows them
	CountsID         string // of the element around Counts, which no update touches
	CopiesNote       string
	SuggestTwo       *SuggestVM
	Inside           []InsideVM
	SettingsURL      string
	Delete           *ui.Action
	Grows            string // how it fills its volumes, where a suggestion has Why

	// What the page adds.
	AddFolder   ui.DialogBtnProps
	Origin, Why string
	Undo        *ui.Action // of a suggestion
}

// InsideVM is a folder within one of the collection that is not a part of it.
type InsideVM struct{ Path, Note string }

// QuickContext is what a QuickVM needs besides its collection.
type QuickContext struct {
	All      []collection.Collection
	Places   []library.Place
	Excluded []string
	Scanning bool   // so the numbers are not complete
	Target   string // the id of the fragment that the buttons change
	// Counts makes the id of the fragment with QuickCounts. It has to be another one
	// whenever the numbers could be others, because it is loaded once.
	Counts func(c collection.Collection) string
}

func NewQuick(c collection.Collection, with QuickContext) QuickVM {
	target := "#" + with.Target
	vm := QuickVM{
		ID: with.Target + "-" + c.ID, Collection: c.ID, Name: c.Name, Settings: newSettings(known{collection: c, all: with.All, places: with.Places}, nil, problem{}),
		Kind: ValueVM{fieldKind, string(c.Kind), copy.CollectionKind(string(c.Kind))}, KindTone: kindTone(c.Kind),
		Snapshot: c.Kind == collection.Snapshot, Photos: c.Kind == collection.Photos, Stripe: KindFill(c.Kind),
		FoldersURL: routes.CollectionFoldersBatch(c.ID), SettingsURL: routes.CollectionSettings(c.ID),
		Delete: deleteAction(c, target),
	}
	// The amount is at the top of the card, and CopiesNote says where the tapes are.
	vm.Settings.Fields.Start.After, vm.Settings.Fields.Copies.After = copy.CollectionFieldStartAfter, ""
	vm.Form = ui.InstantProps{ID: vm.ID + "-form", URL: routes.Collection(c.ID), Method: "PATCH", Target: target}
	shown := c
	if more := len(c.Folders) - shownFolders; more > 0 {
		shown.Folders = largest(c.Folders)
		vm.MoreFolders = copy.FoldersNotShown(format.Count(more))
	}
	vm.Folders = ownFolders(shown, vm.ID, target, with.Scanning)
	vm.Amount = quickAmount(c, with.Scanning)
	switch {
	case c.Kind == collection.Snapshot:
	case with.Scanning && c.Unscanned(): // what they say would look like the answer
		vm.Counting = copy.ScanCounting
	default:
		id := with.Counts(c)
		vm.Counts, vm.CountsID = ui.LazyProps{ID: id, URL: routes.Fragment(id)}, id+"-place"
	}
	if c.Copies == 1 {
		for _, p := range with.Places {
			if p.HasDrive {
				vm.CopiesNote = copy.CollectionSettingsOnlyAt(p.Name)
			}
		}
	}
	vm.SuggestTwo = newSuggestTwo(c.Kind, c.Copies)
	vm.Inside = insideOf(c, with)
	this := currentVolume(c.Volumes)
	tapes := ""
	if s := c.Settings.Snapshot; s != nil && s.ChainTapes > 1 {
		tapes = format.Count(s.ChainTapes)
	}
	vm.Grows = copy.QuickGrows(string(c.Kind), strconv.Itoa(this), strconv.Itoa(this+1), tapes)
	return vm
}

// largest returns as many of the largest folders as a card shows. One that no scan has counted comes
// last. The page Collection settings has them all.
func largest(folders []collection.Folder) []collection.Folder {
	size := func(f collection.Folder) int64 {
		if f.Size == nil {
			return -1
		}
		return *f.Size
	}
	return slices.SortedStableFunc(slices.Values(folders), func(a, b collection.Folder) int { return cmp.Compare(size(b), size(a)) })[:shownFolders]
}

// currentVolume is the number of the volume that new files go to: the last one that is not
// full, or the one after the last.
func currentVolume(volumes []library.Volume) int {
	last := 0
	for _, v := range volumes {
		if v.State == library.VolumeOpen || v.State == library.VolumePlanned {
			return v.Number
		}
		last = max(last, v.Number)
	}
	return last + 1
}

// quickAmount is the size on the NAS, as far as anybody knows it.
func quickAmount(c collection.Collection, scanning bool) string {
	unseen := 0
	for _, f := range c.Folders {
		if f.Size == nil {
			unseen++
		}
	}
	size := format.Bytes(c.Statistics.Bytes)
	switch {
	case len(c.Folders) == 0:
		return copy.QuickNoFolder
	case scanning && c.Statistics.Totals == (catalog.Totals{}):
		return copy.ScanCounting
	case scanning:
		return copy.QuickSoFar(size)
	case unseen == len(c.Folders):
		return copy.CollectionNewUnscanned
	case unseen > 0:
		return copy.QuickWithout(size, format.CountOf(unseen, copy.QuickFolder, copy.QuickFolders))
	}
	return size
}

// insideOf lists what lies in the folders of a collection and is not a part of it.
func insideOf(c collection.Collection, with QuickContext) []InsideVM {
	var all []InsideVM
	in := func(path string) bool {
		for _, f := range c.Folders {
			if f.IncludeSubfolders && strings.HasPrefix(path, f.Path+"/") {
				return true
			}
		}
		return false
	}
	for _, other := range with.All {
		for _, f := range other.Folders {
			if other.ID == c.ID || !in(f.Path) {
				continue
			}
			note := copy.QuickInside(other.Name)
			if f.Size != nil {
				note = format.Bytes(*f.Size) + " · " + note
			}
			all = append(all, InsideVM{format.Path(f.Path), note})
		}
	}
	for _, path := range with.Excluded {
		if in(path) {
			all = append(all, InsideVM{format.Path(path), copy.QuickLeftOut})
		}
	}
	return all
}

// KindFill is the colour of a kind on a stripe or a dot.
func KindFill(kind collection.Kind) ui.Fill {
	switch kind {
	case collection.Snapshot:
		return ui.FillAccent
	case collection.Photos:
		return ui.FillViolet
	}
	return ui.FillGreen
}

// NewQuickCounts is what QuickCounts shows. id is the one that QuickContext.Counts made.
func NewQuickCounts(id, collection string, p *app.CollectionPreview) CountsVM {
	vm := newCounts(collection, p, false)
	vm.ID = id
	return vm
}

// KindsShort are the kinds with one sentence each, for a page that explains them.
func KindsShort() []KindVM { return newKinds("") }

// KindFillOf is KindFill for one of KindsShort.
func KindFillOf(k KindVM) ui.Fill { return KindFill(collection.Kind(k.Value)) }
