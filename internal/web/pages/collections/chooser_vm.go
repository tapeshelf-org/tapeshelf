package collections

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// ChooserVM is the dialog.
type ChooserVM struct {
	Dialog  ui.DialogProps
	For     string // see fieldFor
	URL     string // of the action, which says who may use the dialog
	Tree    LevelVM
	Scan    ChooserScanVM
	NoMount bool
	Chosen  ChosenVM
}

func newChooser(v url.Values) ChooserVM {
	return ChooserVM{
		Dialog: ui.DialogProps{ID: chooserID, Title: copy.FoldersAdd, Close: copy.FoldersClose},
		For:    v.Get(fieldFor), URL: routes.Collections(),
	}
}

func (vm *ChooserVM) title(all []collection.Collection) {
	if vm.For == routes.FoldersToNew {
		vm.Dialog.Title = copy.CollectionNew
	} else if name := nameOf(vm.For, all); name != "" {
		vm.Dialog.Title = copy.FoldersTitle(name)
	}
}

// ChooseBtn is a button that opens the dialog over a page. to and the folders are those of
// routes.ChooseFolders.
func ChooseBtn(b ui.DialogBtnProps, page, to string, folders ...string) ui.DialogBtnProps {
	b.URL, b.Place = routes.ChooseFolders(page, to, folders...), ChooserPlaceID
	return b
}

// ChosenVM is what is known about the chosen folders, and what becomes of them.
type ChosenVM struct {
	Chosen  []string // all of them, as the form sends them
	Folders []ChosenFolderVM
	More    string // how many are not in Folders
	Alone   bool   // without their subfolders
	Sum     string
	Facts   string
	Kinds   []KindShareVM
	Guess   string // of the only folder
	None    string // what to do, if nothing is chosen

	To []ui.ChoiceProps // empty if it is known who gets the folders
	// Others are the collections that probably do not get the folders, in a shorter list
	// below To.
	Others []ui.ChoiceProps
	New    *NewVM  // the fields of a new collection
	Sub    FieldVM // the question about the subfolders

	// Warning is about a collection of snapshots that is too large for a tape, or nearly.
	Warning *ChainNoteVM
	to      string // who gets the folders, or ""

	Wrong   string // why the button does nothing
	Summary string
	Action  ui.Action
}

// ChosenFolderVM is one of the chosen folders.
type ChosenFolderVM struct {
	ID, Path, Value, Size string
	Notes                 []string
	Wrong                 string // why nobody can have it
}

// KindShareVM is a part of the bar. It begins at From and is Width wide, of 100.
type KindShareVM struct {
	Text        string
	From, Width int
}

// NewVM are the questions about a new collection. Everything that somebody has typed is in it
// again.
type NewVM struct {
	Suggested, SuggestedKind string
	Kinds                    []KindVM
	Fields                   FieldsVM
	Chain                    ChainVM
	values                   url.Values // of the fields
	MoreOpen                 bool       // because an error is there
	// SuggestTwo is for the kinds Archive and Photos, which have the same suggestion.
	SuggestTwo  *SuggestVM
	ShowPreview ui.Action
}

// PreviewVM is what the settings in the form would do.
type PreviewVM struct {
	Text  string // instead of numbers, or about them
	Facts []FactVM
}

type FactVM struct{ Label, Value string }

// knownFolders is what is known about the chosen folders.
type knownFolders struct {
	info      *collection.FoldersInfo
	guesses   Guesses
	all       []collection.Collection
	places    []library.Place
	tapeBytes int64
	now       time.Time
	unread    map[string]bool // the folders of which withoutUnread has taken the size away
}

// withoutUnread takes the size away from folders in which the last scan has counted nothing, but
// could not read everything. unread is from unreadFolders.
func (k *knownFolders) withoutUnread(unread map[string]string) {
	k.unread = map[string]bool{}
	for i := range k.info.Folders {
		f := &k.info.Folders[i]
		if f.Amount != nil && *f.Amount == (catalog.Amount{}) && unreadIn(unread, f.Path) {
			f.Amount, k.unread[f.Path] = nil, true
		}
	}
}

// shownChosen is how many chosen folders have a line of their own.
const shownChosen = 100

func newChosen(v url.Values, k knownFolders, wrong problem) ChosenVM {
	folders := k.info.Folders
	vm := ChosenVM{
		Alone: !withSubfolders(v),
		Sub:   FieldVM{Name: fieldInclude, Label: copy.FoldersInclude, Hint: copy.FoldersIncludeNot, Checked: withSubfolders(v)},
	}
	var guesses []*collection.FolderGuess
	for _, f := range folders {
		vm.Chosen = append(vm.Chosen, f.Path)
		guesses = append(guesses, k.guesses.For(f.Path))
	}
	vm.sum(folders, k.now)
	if len(folders) == 1 && guesses[0] != nil && guesses[0].Reason != collection.NotScanned { // which the line says already
		vm.Guess = k.guesses.Text(folders[0].Path, k.all)
	}
	guess := alike(guesses)
	to := vm.offer(v, k, guess)
	vm.to = to
	vm.act(v, k, to, guess, wrong)
	if wrong.field == fieldFolder {
		vm.Wrong = wrong.message
	}
	for _, f := range folders[:min(len(folders), shownChosen)] {
		vm.Folders = append(vm.Folders, newChosenFolder(f, to, k.all, k.unread[f.Path]))
	}
	if more := len(folders) - len(vm.Folders); more > 0 {
		vm.More = copy.FoldersNotShown(format.Count(more))
	}
	return vm
}

// alike is what is guessed for all folders alike, or nil.
func alike(guesses []*collection.FolderGuess) *collection.FolderGuess {
	if len(guesses) == 0 || guesses[0] == nil {
		return nil
	}
	for _, g := range guesses[1:] {
		if g == nil || g.Action != guesses[0].Action || g.Kind != guesses[0].Kind || g.To != guesses[0].To {
			return nil
		}
	}
	return guesses[0]
}

// sum fills in how much it is.
func (vm *ChosenVM) sum(folders []collection.FolderInfo, now time.Time) {
	if len(folders) == 0 {
		vm.Sum = copy.FoldersNone
		return
	}
	var total catalog.Amount
	var newest int64
	uncounted := 0
	kinds := map[string]catalog.Amount{}
	for _, f := range folders {
		if f.Amount == nil {
			uncounted++
		} else {
			total.Files += f.Amount.Files
			total.Bytes += f.Amount.Bytes
		}
		if f.Details == nil {
			continue
		}
		newest = max(newest, f.Details.Newest)
		for name, a := range f.Details.Kinds {
			kinds[name] = catalog.Amount{Files: kinds[name].Files + a.Files, Bytes: kinds[name].Bytes + a.Bytes}
		}
	}
	vm.Sum = countFolders(len(folders))
	switch {
	case uncounted == 0:
		vm.Sum = copy.FoldersSum(vm.Sum, format.Bytes(total.Bytes))
	case uncounted < len(folders):
		vm.Sum = copy.FoldersSumWithout(copy.FoldersSum(vm.Sum, format.Bytes(total.Bytes)), countFolders(uncounted))
	default:
		vm.Sum = copy.FoldersSum(vm.Sum, copy.FoldersUncounted)
	}
	var facts []string
	if total.Files > 0 {
		facts = append(facts, format.CountOf(total.Files, copy.CollectionFile, copy.CollectionFileMany))
	}
	if newest > 0 {
		facts = append(facts, copy.FoldersLastChange(format.Day(time.Unix(newest, 0), now)))
	}
	vm.Facts, vm.Kinds = strings.Join(facts, " · "), kindShares(kinds)
}

func countFolders(n int) string { return format.CountOf(n, copy.FoldersFolder, copy.FoldersFolders) }

// newChosenFolder says what is special about a folder. to is who gets it, or "" if nobody has
// decided. unread says that it has no size because the last scan could not read everything.
func newChosenFolder(f collection.FolderInfo, to string, all []collection.Collection, unread bool) ChosenFolderVM {
	vm := ChosenFolderVM{ID: treeID(f.Path) + "-chosen", Path: format.Path(f.Path), Value: f.Path}
	if reason, ok := strings.CutPrefix(f.Gone, "path "); ok {
		vm.Wrong = copy.CollectionNewFolderWord + " " + reason // which names the field of the API
	} else {
		vm.Wrong = f.Gone
	}
	if to != "" && vm.Wrong == "" {
		vm.Wrong = f.Refused[idOf(to)]
	}
	if vm.Wrong != "" {
		return vm
	}
	note := func(text string) { vm.Notes = append(vm.Notes, text) }
	if f.Owner != "" && f.Of != f.Path {
		note(copy.FoldersMoves(nameOf(f.Owner, all), format.Path(f.Of)))
	}
	if len(f.Inside) > 0 {
		var names []string
		for _, id := range f.Inside {
			names = append(names, nameOf(id, all))
		}
		note(copy.FoldersKeep(strings.Join(names, ", "), len(names) == 1))
	}
	if f.LeftOut != "" && f.LeftOut != f.Path {
		note(copy.FoldersInLeftOut(format.Path(f.LeftOut)))
	}
	if f.MountKind == storage.Cloud {
		note(copy.FoldersCloud)
	}
	switch {
	case unread:
		note(copy.FoldersUnread)
	case f.Amount == nil && f.Deep:
		note(copy.FoldersDeep)
	case f.Amount == nil:
		note(copy.FoldersUnseen)
	case *f.Amount == catalog.Amount{}:
		note(copy.FoldersEmpty)
	default:
		vm.Size = format.Bytes(f.Amount.Bytes)
	}
	return vm
}

// idOf is the id of a collection in FoldersInfo.Refused.
func idOf(to string) string {
	if to == routes.FoldersToNew {
		return ""
	}
	return to
}

// shownKinds is how many of them have a name. The others are together.
const shownKinds = 3

func kindShares(kinds map[string]catalog.Amount) []KindShareVM {
	var names []string
	var total int64
	for name, a := range kinds {
		total += a.Bytes
		if name != "" {
			names = append(names, name)
		}
	}
	if total == 0 {
		return nil
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(kinds[b].Bytes, kinds[a].Bytes), cmp.Compare(a, b)) })
	var all []KindShareVM
	from := 0
	add := func(name string, width int) {
		if width > 0 {
			all = append(all, KindShareVM{copy.FoldersShare(name, strconv.Itoa(width)), from, width})
			from += width
		}
	}
	for _, name := range names[:min(len(names), shownKinds)] {
		add(name, format.Percent(kinds[name].Bytes, total))
	}
	add(copy.FoldersOther, 100-from)
	return all
}

// offer returns who gets the folders, or "". If the dialog was not opened for a certain
// collection, it says which ones can have them, and proposes one.
func (vm *ChosenVM) offer(v url.Values, k knownFolders, guess *collection.FolderGuess) string {
	if to := v.Get(fieldFor); to == routes.FoldersToNew || nameOf(to, k.all) != "" {
		return to
	}
	if len(vm.Chosen) == 0 {
		return ""
	}
	can := func(id string) bool { return k.info.Refused[idOf(id)] == "" }
	var open []collection.Collection
	for _, c := range k.all {
		if c.State != collection.Stopped {
			open = append(open, c)
		}
	}
	wish := "" // who probably gets them
	if guess != nil && guess.To != "" {
		wish = guess.To
	} else if guess != nil && guess.Action == collection.GuessNew || len(open) == 0 {
		wish = routes.FoldersToNew
	}
	to := v.Get(fieldTo)
	if to != routes.FoldersToNew && !slices.ContainsFunc(open, func(c collection.Collection) bool { return c.ID == to }) {
		to = ""
	}
	if to == "" && can(wish) {
		to = wish
	}

	// What probably gets them comes first, with what it is, and the others follow in a short
	// list with only their names. Neither depends on the choice, or the options would move
	// under the pointer.
	for _, c := range open {
		choice := ui.ChoiceProps{Radio: true, Name: fieldTo, Value: c.ID, Title: c.Name, Note: k.info.Refused[c.ID], Checked: to == c.ID, Disabled: !can(c.ID) && to != c.ID}
		if wish != c.ID {
			vm.Others = append(vm.Others, choice)
			continue
		}
		choice.Card = true
		if choice.Note == "" {
			choice.Note = copy.CollectionKind(string(c.Kind)) + " · " + format.Bytes(c.Statistics.Bytes) + " · " + copy.FoldersGuess
		}
		vm.To = append(vm.To, choice)
	}
	vm.To = append(vm.To, ui.ChoiceProps{
		Radio: true, Card: true, Name: fieldTo, Value: routes.FoldersToNew, Title: copy.FoldersToNew,
		Note:    cmp.Or(k.info.Refused[""], copy.FoldersToNewHow),
		Checked: to == routes.FoldersToNew, Disabled: !can(routes.FoldersToNew) && to != routes.FoldersToNew,
	})
	return to
}

// act says what the button does.
func (vm *ChosenVM) act(v url.Values, k knownFolders, to string, guess *collection.FolderGuess, wrong problem) {
	vm.Action = ui.Action{Label: copy.FoldersAddWhich, URL: routes.Collections(), Target: "#" + chosenID, Kind: ui.BtnPrimary, Size: ui.Size44}
	inTheWay := slices.ContainsFunc(k.info.Folders, func(f collection.FolderInfo) bool {
		return f.Gone != "" || to != "" && f.Refused[idOf(to)] != ""
	})
	if inTheWay {
		vm.Wrong = copy.FoldersInTheWay
	}
	vm.Action.Disabled = inTheWay || to == "" || len(vm.Chosen) == 0 && to != routes.FoldersToNew
	vm.Summary = copy.FoldersNothing
	none := copy.FoldersNoneAdd
	switch to {
	case "":
		none, vm.Summary = copy.FoldersNoneTo, ""
	case routes.FoldersToNew:
		none = copy.FoldersNoneNew
		vm.Action.Label = copy.FoldersCreate
		vm.New = newNew(v, k, guess, wrong)
	default:
		i := slices.IndexFunc(k.all, func(c collection.Collection) bool { return c.ID == to })
		vm.Action.Label, vm.Action.URL = copy.FoldersAddWhich, routes.CollectionFoldersBatch(to)
		if n := len(vm.Chosen); n > 0 {
			vm.Action.Label = copy.FoldersAddTo(countFolders(n), k.all[i].Name)
		}
		if !inTheWay {
			vm.Summary = addsTo(k.all[i], k.info.Folders, k.tapeBytes)
		}
	}
	if len(vm.Chosen) == 0 {
		vm.None = none
	}
}

// newNew has the fields of a new collection. The name and the kind follow what is suggested
// for the folders until somebody chooses another one.
func newNew(given url.Values, k knownFolders, guess *collection.FolderGuess, wrong problem) *NewVM {
	kind := string(collection.Archive)
	if guess != nil && guess.Kind != "" {
		kind = string(guess.Kind)
	}
	v := withDefaults(given)
	copies, _ := strconv.Atoi(v.Get(fieldCopies)) // app refuses what is not a number
	vm := &NewVM{Suggested: k.info.Name, SuggestedKind: kind, SuggestTwo: newSuggestTwo(collection.Archive, copies)}
	if name := strings.TrimSpace(given.Get(fieldName)); name == "" || name == given.Get(fieldSuggested) {
		v.Set(fieldName, vm.Suggested)
	}
	if chosen := given.Get(fieldKind); chosen == "" || chosen == given.Get(fieldSuggestedKind) {
		v.Set(fieldKind, vm.SuggestedKind)
	}
	more := around{places: k.places, used: map[string][]string{}}
	for _, c := range k.all {
		more.used[string(c.Colour)] = append(more.used[string(c.Colour)], c.Name)
	}
	for _, f := range k.info.Folders {
		more.folders = append(more.folders, f.Path)
	}
	vm.values = v
	vm.Kinds, vm.Fields = newKinds(kindOf(v)), newFields("collections-new", v, more, wrong)
	vm.MoreOpen = wrong.field != "" && wrong.field != fieldName && wrong.field != fieldKind
	vm.ShowPreview = ui.Action{Label: copy.CollectionPreviewShow, URL: routes.CollectionPreview(), Target: "#" + newPreviewID}
	return vm
}

// addsTo says how much the folders add, and about how many tapes more that takes: the room in
// the open volume and on the tapes that the rest needs anyway is free. A snapshot collection
// writes full copies again and again, so one number would say little.
func addsTo(c collection.Collection, folders []collection.FolderInfo, tapeBytes int64) string {
	var bytes int64
	for _, f := range folders {
		if f.Amount == nil {
			return copy.FoldersNothing
		}
		bytes += f.Amount.Bytes
	}
	if len(folders) == 0 {
		return copy.FoldersNothing
	}
	text := copy.FoldersSummary(format.Bytes(bytes), c.Name)
	if c.Kind == collection.Snapshot || tapeBytes <= 0 {
		return text
	}
	var free int64
	for _, v := range c.Volumes {
		if v.GetsMore() {
			free = max(v.Usage.Free, 0)
		}
	}
	tapes := func(bytes int64) int64 { return (max(bytes-free, 0) + tapeBytes - 1) / tapeBytes }
	more := tapes(c.Statistics.WaitingBytes+bytes) - tapes(c.Statistics.WaitingBytes)
	if more == 0 {
		return text + " " + copy.FoldersFitsOn
	}
	return text + " " + copy.FoldersTakes(format.CountOf(more, copy.FoldersTape, copy.FoldersTapes))
}

func newPreview(p *app.CollectionPreview, kind collection.Kind) PreviewVM {
	if p == nil || len(p.Folders) == 0 {
		return PreviewVM{Text: copy.CollectionPreviewEmpty}
	}
	var vm PreviewVM
	add := func(label, value string) { vm.Facts = append(vm.Facts, FactVM{label, value}) }
	if p.Files != nil && p.Bytes != nil {
		files := format.CountOf(*p.Files, copy.CollectionFile, copy.CollectionFileMany)
		add(copy.CollectionPreviewFiles, copy.CollectionPreviewAmount(files, format.Bytes(*p.Bytes)))
		switch {
		case p.Waiting == nil:
		case p.Later != nil && *p.Later > 0:
			add(copy.ChooseNow, format.Bytes(*p.Waiting))
			add(copy.ChooseLater, format.Bytes(*p.Later))
		case *p.Waiting != *p.Bytes:
			add(copy.CollectionPreviewWaiting, format.Bytes(*p.Waiting))
		}
	}
	if kind != collection.Snapshot { // which has neither items nor packs
		if p.Items != nil {
			items := format.Count(*p.Items)
			if p.Marked != nil && *p.Marked > 0 {
				items = copy.CollectionPreviewMarked(items, format.Count(*p.Marked))
			}
			add(copy.CollectionPreviewItems, items)
		}
		if p.LargestItem != nil {
			add(copy.CollectionPreviewLargest, format.Bytes(*p.LargestItem))
		}
		if p.Packed != nil && p.Packs != nil && *p.Packs > 0 {
			files := format.CountOf(*p.Packed, copy.CollectionFile, copy.CollectionFileMany)
			add(copy.CollectionPreviewPacks, copy.CollectionPreviewInPacks(files, format.CountOf(*p.Packs, copy.CollectionPreviewPack, copy.CollectionPreviewPackN)))
		}
	}
	if p.TapesNeeded != nil && p.Generation > 0 {
		tapes := format.CountOf(*p.TapesNeeded, copy.CollectionPreviewTape, copy.CollectionPreviewTapeN)
		add(copy.CollectionPreviewTapes, copy.CollectionPreviewNeeds(tapes, format.Generation(p.Generation)))
	}
	switch {
	case len(vm.Facts) == 0:
		vm.Text = copy.CollectionPreviewUnknown
	case !p.Exact():
		vm.Text = copy.CollectionPreviewGuess
	}
	return vm
}
