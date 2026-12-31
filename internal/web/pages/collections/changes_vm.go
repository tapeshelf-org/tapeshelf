package collections

import (
	"cmp"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// ChangesPageVM is the page What changed. Its fragments load themselves.
type ChangesPageVM struct {
	Shell                layout.ShellVM
	Scan, Numbers, Files templ.Component
}

// NumbersVM is the top of the page: the sums, and the same for each collection.
type NumbersVM struct {
	Intro, BackURL      string
	New, Moved, Deleted ui.TileProps
	Undecided           ui.TileProps // its note is below it, with a link
	UndecidedNote       string
	UndecidedURL        string
	Rows                []ChangesRowVM
}

type ChangesRowVM struct {
	Name, URL           string
	Seen                string // set if the last scan did not see all of it
	ProblemsURL         string // set if it also says why
	New, Moved, Deleted string
	Unsaved             string
	Waits               string
	WaitsTone           ui.Tone
	Why                 ui.Link // when it goes on tape; its label is "" if nobody can say
	Later, LaterURL     string  // items that are kept for later
	LaterSize           string
	Copies              []jobspage.CopyNote
}

// shownNames is how many folders a tile names.
const shownNames = 4

// newNumbers gets what is known about the collections of n, without All.
func newNumbers(n *collection.NASChanges, last scan.Status, k jobspage.Known, choices map[string]app.ItemChoice) NumbersVM {
	k.All = collectionsOf(n)
	scanned := copy.ChangesNeverRead
	if n.ScannedAt != nil {
		scanned = copy.ChangesScanned(format.RelDate(*n.ScannedAt, k.Now))
	}
	vm := NumbersVM{Intro: copy.ChangesIntro + " · " + scanned + ". " + copy.ChangesIntroEnd, BackURL: routes.Overview(), UndecidedURL: routes.Collections()}

	var items, files int64
	unscanned := false
	for _, c := range n.Collections {
		unscanned = unscanned || isUnscanned(c)
		if c.Collection.Kind == collection.Snapshot {
			files += c.NewOrChanged.Files
		} else {
			items += c.Items
		}
		row := newChangesRow(n, c, k, choices[c.Collection.ID])
		if row.Seen != "" && len(last.Problems) > 0 {
			row.ProblemsURL = routes.Problems()
		}
		vm.Rows = append(vm.Rows, row)
	}
	vm.New = ui.TileProps{Label: copy.ChangesNew, Value: format.Bytes(n.NewOrChanged.Bytes), Note: copy.ChangesNewNone}
	switch {
	case len(n.Collections) == 0:
		vm.New.Note = copy.ChangesNewNobody
	case n.NewOrChanged.Files > 0:
		vm.New.Note = copy.ChangesWhat(some(items, copy.CollectionItem, copy.CollectionItems), some(files, copy.CollectionFile, copy.CollectionFileMany))
	case n.ScannedAt == nil:
		vm.New.Note = copy.ChangesNewUnseen
	case unscanned:
		vm.New.Note = copy.SomeUnscanned
	}
	switch {
	case unscanned && n.NewOrChanged.Files > 0:
		vm.New.Value, vm.New.Note = copy.AtLeast(vm.New.Value), format.Dots(vm.New.Note, copy.SomeUnscanned)
	case unscanned:
		vm.New.Value = copy.ChangesUnknown
	}
	vm.Moved = ui.TileProps{Label: copy.ChangesMoved, Value: countFiles(n.Moved.Files), Note: copy.ChangesMovedNone}
	if n.Moved.Files > 0 {
		vm.Moved.Note = copy.ChangesMovedNote(format.Bytes(n.Moved.Bytes))
	}
	vm.Deleted = ui.TileProps{Label: copy.ChangesDeleted, Value: countFiles(n.Deleted.Files), Note: copy.ChangesMovedNone}
	switch size := format.Bytes(n.Deleted.Bytes); {
	case n.Deleted.Files == 0:
	case n.Unsaved.Files == 0:
		vm.Deleted.Note = copy.ChangesDeletedNote(size)
	case n.Unsaved.Files == n.Deleted.Files:
		vm.Deleted.Note = copy.ChangesDeletedUnsaved(size)
	default:
		vm.Deleted.Note = copy.ChangesDeletedSome(size, format.Count(n.Unsaved.Files))
	}
	vm.Undecided = newUndecidedTile(n.NotInCollection)
	vm.UndecidedNote, vm.Undecided.Note = vm.Undecided.Note, ""
	return vm
}

// isUnscanned says that nobody knows yet what is in a folder of the collection.
func isUnscanned(c collection.CollectionChanges) bool {
	return len(c.Collection.Folders) > 0 && c.ScannedAt == nil
}

func collectionsOf(n *collection.NASChanges) (all []collection.Collection) {
	for _, c := range n.Collections {
		all = append(all, *c.Collection)
	}
	return all
}

// some is a number with its unit, or "" for none.
func some(n int64, one, many string) string {
	if n == 0 {
		return ""
	}
	return format.CountOf(n, one, many)
}

func countFiles(n int64) string {
	return format.CountOf(n, copy.CollectionFile, copy.CollectionFileMany)
}

func newUndecidedTile(u collection.Unassigned) ui.TileProps {
	count := len(u.Folders) + u.More
	tile := ui.TileProps{Label: copy.ChangesUndecided, Value: format.CountOf(count, copy.ChangesFolderWord, copy.ChangesFolderWords), Note: copy.ChangesUndecidedNone}
	if count == 0 && u.Loose.Files == 0 {
		return tile
	}
	tile.Warn = true
	var names []string
	unknown := false
	for i, f := range u.Folders {
		if i < shownNames {
			names = append(names, format.Folder(u.Storage, f.Path))
		}
		unknown = unknown || f.Amount == nil
	}
	if u.Loose.Files > 0 {
		names = append(names, copy.ChangesLoose(countFiles(u.Loose.Files), format.Path(u.Storage)))
	}
	if more := count - min(len(u.Folders), shownNames); more > 0 {
		names = append(names, copy.ChangesAndMore(format.Count(more)))
	}
	size := format.Bytes(u.Bytes)
	if unknown {
		size += " · " + copy.ChangesUndecidedSizes
	}
	tile.Note = copy.ChangesFolders(size, strings.Join(names, ", "))
	return tile
}

func newChangesRow(n *collection.NASChanges, c collection.CollectionChanges, k jobspage.Known, choice app.ItemChoice) ChangesRowVM {
	col := *c.Collection
	row := ChangesRowVM{Name: col.Name, URL: routes.ChangesWith(routes.ChangesView{Collection: col.ID}), New: format.Count(c.NewOrChanged.Files), Moved: format.Count(c.Moved.Files), Deleted: format.Count(c.Deleted.Files)}
	switch {
	case len(col.Folders) == 0:
	case isUnscanned(c):
		row.Seen = copy.ChangesNotScanned
	case n.ScannedAt != nil && c.ScannedAt.Before(*n.ScannedAt):
		row.Seen = copy.ChangesLastSeen(format.RelDate(*c.ScannedAt, k.Now))
	}
	if c.NewOrChanged.Files > 0 {
		amount := countFiles(c.NewOrChanged.Files)
		if col.Kind != collection.Snapshot && c.Items > 0 {
			amount = format.CountOf(c.Items, copy.CollectionItem, copy.CollectionItems)
		}
		row.New = copy.ChangesAmount(amount, format.Bytes(c.NewOrChanged.Bytes))
	}
	if c.Moved.Files > 0 {
		row.Moved = countFiles(c.Moved.Files)
	}
	if c.Deleted.Files > 0 {
		row.Deleted = countFiles(c.Deleted.Files)
	}
	if c.Unsaved.Files > 0 {
		row.Unsaved = copy.ChangesUnsaved(format.Count(c.Unsaved.Files))
	}
	row.Waits, row.WaitsTone = copy.ChangesNoneWaits, ui.Ok
	if c.NewOrChanged.Files > 0 {
		row.Waits, row.WaitsTone = format.Bytes(c.NewOrChanged.Bytes), ui.Warn
		// The card on the page Collections has the whole reason, and the buttons.
		row.Why = ui.Link{Label: k.GoesOnTape(col), Href: routes.Collections() + "#" + listID + "-" + col.ID}
	}
	switch unscanned := isUnscanned(c); {
	case unscanned && c.NewOrChanged.Files > 0:
		row.New, row.Waits = copy.AtLeast(row.New), copy.AtLeast(row.Waits)
	case unscanned:
		row.New, row.Waits, row.WaitsTone = copy.ChangesNotKnown, copy.ChangesNotKnown, ui.Muted
	}
	if choice.Later > 0 {
		row.Later = laterItems(choice.Later)
		row.LaterURL, row.LaterSize = routes.CollectionItems(col.ID), format.Bytes(choice.LaterBytes)
	}
	row.Copies = copiesOf(col, k)
	return row
}

// changesTone is the class of a text in the table.
func changesTone(t ui.Tone) string {
	if t == ui.Muted {
		return "muted"
	}
	return "text-" + string(t)
}

// copiesOf says which volumes lack a copy, or that none does.
func copiesOf(c collection.Collection, k jobspage.Known) []jobspage.CopyNote {
	if notes := k.CopyNotes(c, false); len(notes) > 0 {
		return notes
	}
	begun := slices.ContainsFunc(c.Volumes, func(v library.Volume) bool {
		return v.State != library.VolumePlanned && v.State != library.VolumeReplaced
	})
	switch {
	case c.Copies == 1:
		return []jobspage.CopyNote{{Copy: copy.ChangesKeepsOne, Tone: ui.Muted}}
	case !begun:
		return []jobspage.CopyNote{{Copy: copy.ChangesNoVolume, Tone: ui.Muted}}
	}
	return []jobspage.CopyNote{{Copy: copy.ChangesAllCopied(copy.CollectionCopies(format.Count(c.Copies), false), c.Kind == collection.Snapshot), Tone: ui.Ok}}
}

// ChangedFilesVM is the list of files, with its filter and the folders they are in.
type ChangedFilesVM struct {
	ID, URL           string
	Shown             string
	Kinds, Of         []OptionVM
	Path              string
	Filtered          bool
	Wrong             string // what is wrong with the filter
	Up                string
	Folders           []ChangedFolderVM
	FoldersMore       string
	Rows              []ChangedRowVM
	Empty             string
	NextURL, FirstURL string
	More              []ui.Link // to the whole list of a kind of which only the beginning is here
}

type ChangedFolderVM struct{ Path, Of, URL, Files, Size string }

// ChangedRowVM is a file, or several files of one folder.
type ChangedRowVM struct {
	Path, URL, Change, Size, OnTape string
	RestoreURL                      string
}

type changesData struct {
	view    routes.ChangesView
	known   jobspage.Known
	folders collection.ChangedFolders
	lists   []paging.Page[collection.ChangedFile] // see ChangesHandler.lists
	wrong   string
	// snapshots has the time of the newest snapshot of each collection with snapshots of which
	// the list has a deleted file.
	snapshots map[string]time.Time
}

// waiting says what happens with the files of a collection that no tape has.
type waiting struct {
	text    string
	writing bool   // a job puts them on tape now, and text says which one
	newest  string // the date of the newest snapshot, if the collection has snapshots
}

func newChangedFiles(d changesData) ChangedFilesVM {
	v := d.view
	vm := ChangedFilesVM{URL: routes.Changes(), Path: v.Path, Wrong: d.wrong, Filtered: v.Change != "" || v.Collection != "" || v.Path != ""}
	for _, o := range []OptionVM{
		{Label: copy.ChangesFilterAll}, {Value: string(catalog.NewOrChanged), Label: copy.ChangesNew},
		{Value: string(catalog.MovedAway), Label: copy.ChangesFilterMoved}, {Value: string(catalog.Gone), Label: copy.ChangesFilterGone},
	} {
		o.Selected = o.Value == v.Change
		vm.Kinds = append(vm.Kinds, o)
	}
	vm.Of = []OptionVM{{Label: copy.ChangesFilterAnyOf, Selected: v.Collection == ""}}
	names := map[string]string{}
	waits := map[string]waiting{}
	for _, c := range d.known.All {
		w := waiting{text: d.known.GoesOnTape(c)}
		if j := d.known.Writing(c); j != nil && !slices.Contains([]job.State{job.Waiting, job.Paused, job.Stopped}, j.State) {
			tape := ""
			if len(j.Tapes) > 0 {
				tape = j.PresentTapes()[0]
			}
			state, _ := jobspage.WorkNow(*j)
			w = waiting{text: copy.ChangesJobOn(state, tape, format.Count(j.ID)), writing: true}
		}
		if at, ok := d.snapshots[c.ID]; ok {
			w.newest = format.Date(at, d.known.Now)
		}
		names[c.ID], waits[c.ID] = c.Name, w
		vm.Of = append(vm.Of, OptionVM{c.ID, c.Name, c.ID == v.Collection})
	}
	if v.Path != "" && path.Dir(v.Path) != "/" && path.Dir(v.Path) != "." {
		vm.Up = routes.ChangesWith(routes.ChangesView{Change: v.Change, Collection: v.Collection, Path: path.Dir(v.Path)})
	}
	for _, f := range d.folders.Folders {
		vm.Folders = append(vm.Folders, ChangedFolderVM{
			Path: format.Path(f.Path), Of: names[f.Collection], Files: countFiles(f.Files), Size: format.Bytes(f.Bytes),
			URL: routes.ChangesWith(routes.ChangesView{Change: v.Change, Collection: f.Collection, Path: f.Path}),
		})
	}
	if more := d.folders.More; more > 0 {
		vm.FoldersMore = copy.ChangesFoldersMore(format.Count(len(d.folders.Folders)), format.Count(more))
	}

	shown, goesOn := 0, false
	for _, list := range d.lists {
		shown, goesOn = shown+len(list.Items), goesOn || list.Next != ""
		vm.Rows = append(vm.Rows, newChangedRows(list, v, waits)...)
		if list.Next != "" && v.Change == "" {
			kind := list.Items[0].Kind
			vm.More = append(vm.More, ui.Link{Label: copy.ChangesAllOf(string(kind)), Href: routes.ChangesWith(routes.ChangesView{
				Change: string(kind), Collection: v.Collection, Path: v.Path,
			})})
		}
	}
	vm.Shown = copy.ChangesShown(countFiles(int64(shown)), goesOn)
	if v.Change != "" && len(d.lists) > 0 {
		if v.Cursor != "" {
			v.Cursor = ""
			vm.FirstURL = routes.ChangesWith(v)
		}
		if next := d.lists[0].Next; next != "" {
			v.Cursor = next
			vm.NextURL = routes.ChangesWith(v)
		}
	}
	if len(vm.Rows) == 0 && d.wrong == "" {
		vm.Empty = copy.ChangesEmpty
		if vm.Filtered {
			vm.Empty = copy.ChangesEmptyFiltered
		}
	}
	if len(vm.Rows) == 0 {
		vm.Shown = ""
	}
	return vm
}

// fewFiles is how many files of one folder have a line each. More of them share one.
const fewFiles = 3

// newChangedRows makes lines of files that are in the order of their folders. waits says
// for each collection when what waits there is written.
func newChangedRows(page paging.Page[collection.ChangedFile], v routes.ChangesView, waits map[string]waiting) []ChangedRowVM {
	var rows []ChangedRowVM
	for files := page.Items; len(files) > 0; {
		n := 1
		for n < len(files) && together(files[0], files[n]) {
			n++
		}
		goesOn, wait := n == len(files) && page.Next != "", waits[files[0].Collection]
		if n > fewFiles && path.Dir(files[0].Path) != v.Path {
			rows = append(rows, newChangedRow(files[:n], goesOn, v, wait))
		} else {
			for i := range n {
				rows = append(rows, newChangedRow(files[i:i+1], false, v, wait))
			}
		}
		files = files[n:]
	}
	return rows
}

// together says whether two files share a line.
func together(a, b collection.ChangedFile) bool {
	return a.Kind == b.Kind && a.Collection == b.Collection && path.Dir(a.Path) == path.Dir(b.Path) && path.Dir(a.MovedTo) == path.Dir(b.MovedTo)
}

// restoreURL leads to the folder of the files, with all of them selected. If that are too
// many, or more of them are on the next page, the user has to select what to restore.
func restoreURL(files []collection.ChangedFile, goesOn bool) string {
	v := routes.RestoreView{Collection: files[0].Collection, Path: path.Dir(files[0].Path)}
	if goesOn || len(files) > routes.MaxSelected {
		return routes.RestoreWith(v)
	}
	for _, f := range files {
		one := strconv.FormatInt(f.ID, 10)
		if f.TapeState == collection.OlderVersion {
			// The page offers the last version, which no tape has.
			for _, on := range slices.Backward(f.OnTapes) {
				if on.Tape.Condition == library.OK {
					one += ":" + strconv.FormatInt(on.Version, 10)
					break
				}
			}
		}
		v.Files = append(v.Files, one)
	}
	return routes.RestoreWith(v)
}

// newChangedRow makes a line of files from one folder. waits says when those that no tape
// has are written.
func newChangedRow(files []collection.ChangedFile, goesOn bool, v routes.ChangesView, waits waiting) ChangedRowVM {
	first := files[0]
	row := ChangedRowVM{Path: format.Path(first.Path), Change: changeOf(first), Size: format.Bytes(first.Size), OnTape: onTape(first, waits)}
	if first.Kind == catalog.Gone && restorable(files) {
		row.RestoreURL = restoreURL(files, goesOn)
	}
	if len(files) == 1 {
		return row
	}
	folder := path.Dir(first.Path)
	row.Path = format.Path(strings.TrimSuffix(folder, "/")) + "/"
	row.URL = routes.ChangesWith(routes.ChangesView{Change: cmp.Or(v.Change, string(first.Kind)), Collection: first.Collection, Path: folder})
	var bytes int64
	versions, states := false, false
	for _, f := range files {
		bytes += f.Size
		versions = versions || f.Changed != first.Changed
		states = states || sharedState(f) != sharedState(first)
	}
	count, size := countFiles(int64(len(files))), format.Bytes(bytes)
	if goesOn {
		count = copy.ChangesAtLeast(count)
		size = copy.ChangesAtLeast(size)
	}
	change := changeWord(first)
	if versions {
		change = copy.ChangeBoth
	}
	row.Change, row.Size = copy.ChangeMany(change, count), size
	if row.OnTape = onTapeTogether(files, waits); states {
		row.OnTape = copy.ChangesMixed
	}
	return row
}

func restorable(files []collection.ChangedFile) bool {
	return !slices.ContainsFunc(files, func(f collection.ChangedFile) bool {
		return f.TapeState == collection.Never || f.TapeState == collection.Lost
	})
}

func changeWord(f collection.ChangedFile) string {
	switch {
	case f.Kind == catalog.MovedAway:
		return copy.ChangeMoved
	case f.Kind == catalog.Gone:
		return copy.ChangeDeleted
	case f.Changed:
		return copy.ChangeChanged
	}
	return copy.ChangeNew
}

func changeOf(f collection.ChangedFile) string {
	if f.Kind == catalog.NewOrChanged && f.Changed {
		return copy.ChangeVersion(copy.ChangeChanged, format.Count(f.N))
	}
	return changeWord(f)
}

// sharedState is what files on one line must have in common.
func sharedState(f collection.ChangedFile) string {
	return string(f.TapeState) + " " + strings.Join(tapesOf(f, false), " ")
}

// tapesOf returns the tapes that have a file. With last, only those that have the last
// version.
func tapesOf(f collection.ChangedFile, last bool) []string {
	var tapes []string
	for _, on := range f.OnTapes {
		if on.Tape.Condition == library.OK && (!last || on.Version == f.N) && !slices.Contains(tapes, on.Tape.ID) {
			tapes = append(tapes, on.Tape.ID)
		}
	}
	return tapes
}

// onTape says what the tapes have of a file, and what happens next.
func onTape(f collection.ChangedFile, waits waiting) string {
	var versions []string
	for _, on := range f.OnTapes {
		if name := "v" + format.Count(on.Version); on.Tape.Condition == library.OK && !slices.Contains(versions, name) {
			versions = append(versions, name)
		}
	}
	older := copy.ChangesVersionsOn(strings.Join(versions, ", "), strings.Join(tapesOf(f, false), ", "))
	return tapeText(f, waits, older)
}

func onTapeTogether(files []collection.ChangedFile, waits waiting) string {
	older := copy.ChangesVersionsOn(copy.ChangesDeletedBefore, strings.Join(tapesOf(files[0], false), ", "))
	f := files[0]
	if f.MovedTo != "" {
		f.MovedTo = path.Dir(f.MovedTo) + "/"
	}
	return tapeText(f, waits, older)
}

// tapeText gets the text for a file of which only older versions are on tape.
func tapeText(f collection.ChangedFile, waits waiting, older string) string {
	on := strings.Join(tapesOf(f, true), ", ")
	saved := f.TapeState == collection.Saved || f.TapeState == collection.CopiesMissing
	switch f.Kind {
	case catalog.MovedAway:
		parts := []string{}
		if f.MovedTo != "" {
			parts = append(parts, copy.ChangesMovedTo(format.Path(f.MovedTo)))
		}
		if saved {
			parts = append(parts, copy.ChangesAlreadyOn(on), copy.ChangesMovedSaved)
		} else {
			parts = append(parts, copy.ChangesMovedUnsaved)
		}
		return strings.Join(parts, " · ")
	case catalog.Gone:
		switch f.TapeState {
		case collection.Never:
			return copy.ChangesDeletedNever
		case collection.Lost:
			return copy.ChangesDeletedLost
		case collection.OlderVersion:
			return older
		case collection.Unverified:
			return copy.ChangesUnverified
		}
		// The newest snapshot has what was deleted after it, and a restore takes it from there.
		if waits.newest != "" {
			return copy.ChangesStillInSnapshot(waits.newest)
		}
		return copy.ChangesStillOn(on)
	}
	switch {
	case saved:
		return copy.ChangesAlreadyOn(on)
	case f.TapeState == collection.OlderVersion:
		if waits.text == "" {
			return older
		}
		return older + " · " + waits.text
	case f.TapeState == collection.Unverified:
		return copy.ChangesUnverified
	case f.TapeState == collection.Lost:
		return copy.ChangesWasLost
	}
	if waits.writing {
		return waits.text
	}
	return copy.ChangesNotYetBecause(waits.text)
}
