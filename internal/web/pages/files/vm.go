package files

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM is the page By collection. Without a collection it has only Shell.
type PageVM struct {
	Shell              layout.ShellVM
	Pick               PickVM
	Folders, List, One templ.Component
	Chosen             bool // a file, which takes the place of the list in a narrow window
	BackURL            string
	Note               NoteVM
}

// PickVM chooses the collection or the tape.
type PickVM struct {
	URL, Name, Label string
	Options          []OptionVM
	SummaryURL       string // of a collection with an exporter
	SnapshotsURL     string // of a collection with snapshots
}

type OptionVM struct {
	Value, Label string
	Selected     bool
}

// NoteVM says what an item is.
type NoteVM struct {
	Text      string
	ChooseURL string // "" for a collection without a choice
}

// FoldersVM is the tree: the folders of the collection, and what is in one of them.
type FoldersVM struct {
	ID     string
	AllURL string // "" if there is only one folder
	All    bool   // is shown
	Top    []FolderVM
	More   string
}

type FolderVM struct {
	Name, URL string
	Count     string
	Note      string
	NoteTone  ui.Tone
	Current   bool
	Inside    []FolderVM
}

// ListVM is the table.
type ListVM struct {
	ID        string
	Crumbs    []ui.Link // the folders above
	Name      string    // of this one
	Summary   string
	URL       string // of the collection
	Folder    string
	Status    []OptionVM
	Search    SearchVM
	Wrong     string
	Empty     string
	Rows      []RowVM
	Shown     string
	Partly    string // not everything was looked through
	FirstURL  string
	NextURL   string
	NextLabel string
}

// SearchVM leads to Find and restore.
type SearchVM struct {
	Label                        string
	Collection, Folder, TapeOnly string
}

type RowVM struct {
	ID        string
	Name, URL string
	IsFolder  bool
	Inside    bool // of the row above that is open
	Current   bool
	OpenURL   string // shows the files of the folder in the list, or hides them
	OpenLabel string
	Opened    bool
	Size      string
	Tapes     []string
	OnTape    string // after Tapes
	Status    string
	Tone      ui.Tone
	// For a tape.
	Note, Where string
}

func number(n int64) string { return strconv.FormatInt(n, 10) }

func countFiles(n int64) string { return format.CountOf(n, "file", "files") }
func countItems(n int64) string { return format.CountOf(n, "item", "items") }

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

func newCollectionPicker(all []collection.Collection, id string) PickVM {
	vm := PickVM{URL: routes.Files(), Name: "collection", Label: copy.FilesCollection}
	for _, c := range all {
		vm.Options = append(vm.Options, OptionVM{c.ID, c.Name, c.ID == id})
		if c.ID == id && c.Settings.Exporter != nil {
			vm.SummaryURL = routes.CollectionSummary(id)
		}
		if c.ID == id && c.Kind == collection.Snapshot {
			vm.SnapshotsURL = routes.Snapshots(id)
		}
	}
	return vm
}

func newTapePicker(all []library.Tape, id string) PickVM {
	vm := PickVM{URL: routes.FilesOnTape(), Name: "tape", Label: copy.FilesTape}
	for _, t := range all {
		label := join(t.ID, t.Name)
		if t.Copy > 1 {
			label += ", copy " + strconv.Itoa(t.Copy)
		}
		vm.Options = append(vm.Options, OptionVM{t.ID, label, t.ID == id})
	}
	return vm
}

func noteOf(c collection.Collection) string {
	if c.Settings.Archive == nil {
		return ""
	}
	return copy.FilesNotes(format.CountOf(c.Settings.Archive.ItemDepth, "level", "levels"))
}

func chooseURL(c collection.Collection) string {
	if _, ok := app.ItemChoiceOf(c); !ok {
		return ""
	}
	return routes.CollectionItems(c.ID)
}

// The tree.

type foldersData struct {
	collection collection.Collection
	shown      string
	top        []collection.FolderEntry // those that the catalog knows
	around     string                   // the folder of inside
	inside     []collection.Entry
	more       bool
}

func isTop(c collection.Collection, folder string) bool {
	return slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Path == folder })
}

func below(folder, top string) bool {
	return folder == top || strings.HasPrefix(folder, strings.TrimSuffix(top, "/")+"/")
}

func newFolders(d foldersData) FoldersVM {
	id := d.collection.ID
	link := func(folder string) string { return routes.CollectionFilesWith(id, routes.FilesView{Folder: folder}) }
	vm := FoldersVM{}
	if len(d.collection.Folders) > 1 {
		vm.AllURL, vm.All = link("/"), d.shown == "/"
	}
	row := func(f collection.FolderEntry, name string) FolderVM {
		one := FolderVM{Name: format.Path(name) + "/", URL: link(f.Path), Count: countFiles(f.Files), Current: f.Path == d.shown}
		if f.Items > 0 && f.ListedFolder.Item == 0 {
			one.Count = countItems(f.Items)
		}
		one.Note, one.NoteTone = folderNote(f)
		return one
	}
	for _, f := range d.top {
		top := row(f, f.Name)
		if below(d.around, f.Path) {
			if d.around != f.Path {
				top.Inside = append(top.Inside, FolderVM{
					Name: format.Path(strings.TrimPrefix(d.around, strings.TrimSuffix(f.Path, "/")+"/")) + "/", URL: link(d.around), Current: d.around == d.shown,
				})
			}
			for _, e := range d.inside {
				if e.Folder != nil {
					top.Inside = append(top.Inside, row(*e.Folder, e.Folder.Name))
				}
			}
			if d.more {
				vm.More = copy.FilesOther
			}
		}
		vm.Top = append(vm.Top, top)
	}
	return vm
}

// folderNote says in a few words what the tapes have of a folder, such as "484 on T007" and
// "120 new".
func folderNote(f collection.FolderEntry) (string, ui.Tone) {
	var tapes []string
	for _, t := range f.Tapes {
		if t.Tape.Condition == library.OK && t.Tape.Copy <= 1 {
			tapes = append(tapes, t.Tape.ID)
		}
	}
	if len(tapes) > 3 {
		tapes = append(tapes[:3], "…")
	}
	// Items are what the mockup counts. A snapshot has none.
	all, waiting, later := f.Files, f.WaitingFiles, f.LaterFiles
	if f.Items > 0 {
		all, waiting, later = f.Items, f.WaitingItems, f.LaterItems
	}
	on, note, kept, tone := "", "", "", ui.Muted
	if written := all - waiting - later; len(tapes) > 0 && written > 0 {
		on = copy.FilesOnTapes(format.Count(written), strings.Join(tapes, ", "))
	}
	if waiting > 0 {
		note, tone = copy.FilesNew(format.Count(waiting)), ui.Info
	}
	if later > 0 {
		kept = copy.CollectionForLater(format.Count(later))
	}
	return join(on, note, kept), tone
}

// The list.

type listData struct {
	collection collection.Collection
	shown      string
	view       routes.FilesView
	folder     collection.FolderEntry
	page       paging.Page[collection.Entry]
	open       paging.Page[collection.Entry]
	wrong      string
}

func statusOptions(status string) []OptionVM {
	var all []OptionVM
	for _, one := range []struct {
		filter catalog.Filter
		label  string
	}{
		{catalog.AllFiles, copy.FilesStatusAll}, {catalog.OnlyOnTape, copy.FilesStatusOnTape}, {catalog.NotOnTape, copy.FilesStatusWaits},
		{catalog.KeptForLater, copy.FilesStatusLater}, {catalog.DeletedFiles, copy.FilesStatusGone},
	} {
		all = append(all, OptionVM{string(one.filter), one.label, string(one.filter) == status})
	}
	return all
}

// crumbs returns the folders above one, from the folder of the collection on.
func crumbs(c collection.Collection, folder string, link func(folder string) string) (above []ui.Link, name string) {
	if len(c.Folders) != 1 && folder != "/" {
		above = append(above, ui.Link{Label: copy.FilesAllFolders, Href: link("/")})
	}
	if folder == "/" {
		return above, copy.FilesAllFolders
	}
	i := slices.IndexFunc(c.Folders, func(f collection.Folder) bool { return below(folder, f.Path) })
	if i < 0 {
		return above, format.Path(folder)
	}
	top := c.Folders[i].Path
	if folder == top {
		return above, format.Path(path.Base(top))
	}
	above = append(above, ui.Link{Label: format.Path(path.Base(top)), Href: link(top)})
	names := strings.Split(strings.TrimPrefix(folder, strings.TrimSuffix(top, "/")+"/"), "/")
	for i, one := range names[:len(names)-1] {
		above = append(above, ui.Link{Label: format.Path(one), Href: link(path.Join(top, path.Join(names[:i+1]...)))})
	}
	return above, format.Path(names[len(names)-1])
}

func newList(d listData, now time.Time) ListVM {
	id, v := d.collection.ID, d.view
	link := func(folder string) string {
		return routes.CollectionFilesWith(id, routes.FilesView{Folder: folder, Status: v.Status})
	}
	vm := ListVM{URL: routes.CollectionFiles(id), Folder: fieldPath(d.shown), Status: statusOptions(v.Status), Wrong: d.wrong}
	vm.Crumbs, vm.Name = crumbs(d.collection, d.shown, link)
	vm.Search = SearchVM{Label: copy.FilesIn(vm.Name), Collection: id, Folder: fieldPath(asked(d.shown))}
	if d.wrong != "" {
		return vm
	}
	vm.Summary = countFiles(d.folder.Files)
	if d.folder.Items > 0 && d.folder.ListedFolder.Item == 0 {
		vm.Summary = countItems(d.folder.Items)
	}
	vm.Summary = join(vm.Summary, format.Bytes(d.folder.Bytes))
	if d.folder.WentTo != "" {
		vm.Summary = join(vm.Summary, copy.FilesMovedSuchAs(format.Path(d.folder.WentTo)))
	}

	v.Folder = d.shown
	for _, e := range d.page.Items {
		row := newRow(e, v, id)
		vm.Rows = append(vm.Rows, row)
		if !row.Opened {
			continue
		}
		for _, inside := range d.open.Items {
			row := newRow(inside, v, id)
			row.Inside, row.OpenURL = true, ""
			vm.Rows = append(vm.Rows, row)
		}
	}
	if len(vm.Rows) > 0 {
		vm.Shown = copy.FilesShown(format.Count(len(d.page.Items)))
	}
	v.Open, v.File = "", 0
	if v.Cursor != "" {
		first := v
		first.Cursor = ""
		vm.FirstURL = routes.CollectionFilesWith(id, first)
	}
	if d.page.Next != "" {
		v.Cursor = d.page.Next
		vm.NextURL, vm.NextLabel = routes.CollectionFilesWith(id, v), copy.FilesNext
	}
	vm.Empty, vm.Partly = emptyList(len(d.page.Items), d.page.Next, v.Status != "")
	if vm.Partly != "" || vm.Empty == copy.FilesLooking {
		vm.NextLabel = copy.FilesGoOn
	}
	return vm
}

// emptyList says why a list is empty or short. With a cursor it has not come to its end,
// so there can be more.
func emptyList(entries int, next string, filtered bool) (empty, partly string) {
	switch {
	case next != "" && entries == 0:
		return copy.FilesLooking, ""
	case next != "" && entries < atOnce:
		return "", copy.FilesPartly
	case entries > 0:
		return "", ""
	case filtered:
		return copy.FilesNoMatch, ""
	}
	return copy.FilesEmpty, ""
}

// newRow is a line for a file or a folder. v is the list, with the file that is chosen.
func newRow(e collection.Entry, v routes.FilesView, id string) RowVM {
	if e.File != nil {
		f := *e.File
		row := RowVM{ID: "files-row-" + number(f.ID), Name: format.Path(path.Base(f.Path)), Current: f.ID == v.File, Size: format.Bytes(f.Size)}
		v.File = f.ID
		row.URL = routes.CollectionFilesWith(id, v)
		row.Tapes, row.OnTape = fileTapes(f)
		row.Status, row.Tone = fileStatus(f)
		return row
	}
	f := *e.Folder
	row := RowVM{ID: "files-folder-" + number(f.ID), Name: format.Path(f.Name) + "/", IsFolder: true, Size: format.Bytes(f.Bytes), Opened: v.Open == f.Name}
	row.URL = routes.CollectionFilesWith(id, routes.FilesView{Folder: f.Path, Status: v.Status})
	v.Open, row.OpenLabel = f.Name, copy.FilesOpenHere(format.Path(f.Name))
	if row.Opened {
		v.Open, row.OpenLabel = "", copy.FilesCloseHere(format.Path(f.Name))
	}
	row.OpenURL = routes.CollectionFilesWith(id, v)
	one := onOneCopy(f.Tapes)
	if f.Files == 0 && f.Gone > 0 {
		row.Size = format.Bytes(one.Bytes) // nothing of it is on the NAS
	}
	for _, t := range inCopyOrder(f.Tapes, func(on collection.OnTapes) library.Tape { return on.Tape }) {
		if t.Tape.Condition == library.OK {
			row.Tapes = append(row.Tapes, t.Tape.ID)
		}
	}
	switch {
	case f.Writer != nil && f.WaitingFiles > 0:
		row.OnTape = writtenBy(*f.Writer)
	case len(row.Tapes) == 0:
		row.OnTape = copy.FilesNone
	}
	row.Status, row.Tone = folderStatus(f)
	if f.Files == 0 && f.Moved < f.Gone && len(row.Tapes) > 0 && row.Tone == ui.Bad {
		row.OnTape = copy.FilesOnlyCopy
	}
	return row
}

// WrittenBy is writtenBy for the other pages.
func WrittenBy(w collection.Writer) string { return writtenBy(w) }

// writtenBy says which tape gets something.
func writtenBy(w collection.Writer) string {
	switch {
	case w.Tape == "":
		return copy.FilesQueued
	case w.Begun:
		return copy.FilesWriting(w.Tape)
	}
	return copy.FilesQueuedFor(w.Tape)
}

// onOneCopy adds up what the tapes have that count, each volume once.
func onOneCopy(all []collection.OnTapes) (sum catalog.Amount) {
	seen := map[int]bool{}
	for _, t := range all {
		if t.Tape.Condition == library.OK && !seen[t.Tape.Volume] {
			seen[t.Tape.Volume] = true
			sum.Add(t.Amount)
		}
	}
	return sum
}

// inCopyOrder returns the tapes of a file or a folder in the order in which the pages list them:
// copy 1 first, then copy 2 and 3, each by its volume. The order in which they were written would
// put copy 2 first where copy 1 was rebuilt or moved to new tapes later. The pieces of a file on
// one tape keep their order.
func inCopyOrder[T any](all []T, tape func(T) library.Tape) []T {
	sorted := slices.Clone(all)
	slices.SortStableFunc(sorted, func(a, b T) int {
		x, y := tape(a), tape(b)
		return cmp.Or(cmp.Compare(x.Copy, y.Copy), cmp.Compare(x.Volume, y.Volume), cmp.Compare(x.ID, y.ID))
	})
	return sorted
}

func tapeOf(l collection.Location) library.Tape { return l.Tape }

func unreadable(l collection.Location) int {
	if l.Readable {
		return 0
	}
	return 1
}

// folderStatus says what no tape has, and otherwise whether the NAS still has it. What was moved is
// said apart from what was deleted, because it is not missing.
func folderStatus(f collection.FolderEntry) (string, ui.Tone) {
	counting, copies := 0, map[int]int{}
	for _, t := range f.Tapes {
		if t.Tape.Condition == library.OK {
			counting++
			copies[t.Tape.Volume]++
		}
	}
	moved := ""
	if f.Moved > 0 {
		moved = copy.FilesMovedAway(format.Count(f.Moved))
	}
	others := f.Gone - f.Moved
	if f.Files == 0 && f.Gone > 0 {
		switch {
		case f.MovedAway():
			return copy.FilesMoved, ui.Muted
		case counting == 0 && moved != "":
			return join(moved, copy.FilesLostOf(format.Count(others))), ui.Bad
		case counting == 0:
			return copy.FilesLost, ui.Bad
		}
		status, tone := copy.FilesGone, ui.Muted
		if slices.Min(slices.Collect(maps.Values(copies))) == 1 {
			tone = ui.Bad
		}
		if moved != "" {
			status = join(moved, copy.FilesDeleted(format.Count(others)))
		}
		return status, tone
	}
	switch {
	case counting == 0 && f.WaitingFiles > 0:
		return join(copy.FilesWaits, moved), ui.Warn
	case counting == 0 && f.LaterFiles > 0:
		return join(copy.FilesLater, moved), ui.Muted
	}
	parts, tone := []string{copy.FilesOnNAS}, ui.Muted
	if moved != "" {
		parts = append(parts, moved)
	}
	if others > 0 {
		parts = append(parts, copy.FilesDeleted(format.Count(others)))
	}
	if f.WaitingFiles > 0 {
		parts, tone = append(parts, copy.FilesNew(format.Count(f.WaitingFiles))), ui.Info
	}
	if f.LaterFiles > 0 {
		parts = append(parts, copy.CollectionForLater(countFiles(f.LaterFiles)))
	}
	return join(parts...), tone
}

// fileTapes returns the tapes that have the current version of a file, and says why there
// is none.
func fileTapes(f collection.File) (tapes []string, text string) {
	var lost []string
	for _, v := range f.Versions {
		if v.N != f.N {
			continue
		}
		packed := false
		for _, l := range inCopyOrder(v.Locations, tapeOf) {
			switch {
			case l.Readable && !slices.Contains(tapes, l.Tape.ID):
				tapes, packed = append(tapes, l.Tape.ID), packed || l.Pack != 0
			case !l.Readable && !slices.Contains(lost, l.Tape.ID):
				lost = append(lost, l.Tape.ID)
			}
		}
		if packed {
			text = copy.FilesInPack
		}
	}
	if len(tapes) > 0 {
		if f.TapeStatus == catalog.OnlyCopy {
			text = join(copy.FilesOnlyCopy, text)
		}
		return tapes, text
	}
	text = copy.FilesNone
	if f.Writer != nil {
		text = writtenBy(*f.Writer)
	}
	if len(lost) > 0 {
		text = join(text, strings.Join(lost, ", ")+" "+copy.FilesUnreadable)
	}
	return nil, text
}

// fileStatus does the same for a file.
func fileStatus(f collection.File) (string, ui.Tone) {
	switch {
	case f.TapeStatus == catalog.Lost:
		return copy.FilesLost, ui.Bad
	case f.NAS == catalog.Moved:
		return copy.FilesMoved, ui.Muted
	case f.NAS == catalog.Left:
		return copy.FilesLeft, ui.Muted
	case f.NAS == catalog.Deleted && f.TapeStatus == catalog.OnlyCopy:
		return copy.FilesGone, ui.Bad
	case f.NAS == catalog.Deleted:
		return copy.FilesGone, ui.Muted
	}
	switch f.TapeStatus {
	case catalog.Waiting, catalog.Queued:
		return copy.FilesWaits, ui.Warn
	case catalog.Later:
		return copy.FilesLater, ui.Muted
	}
	return copy.FilesOnNAS, ui.Muted
}

// The details of a file.

type oneData struct {
	file       collection.File
	collection collection.Collection
	item       *collection.Item // nil if it is in none
	places     []library.Place
	trips      []library.Trip
}

// OneVM is the details of a file, or only Hint.
type OneVM struct {
	ID         string
	Hint       string
	Name       string
	InCopies   string
	Facts      []FactVM
	Where      []WhereVM // the current version
	Nowhere    string
	OnNAS      string
	NASTone    ui.Tone
	Versions   []VersionVM // more than one, the newest first
	RestoreURL string      // "" if there is nothing to restore
	Why        string      // there is nothing to restore, or only an earlier version
	ShowOn     []ui.Link
}

type FactVM struct {
	Label, Text string
	Href        string
	After       string // after the link
	Code        bool
}

type WhereVM struct {
	Tape, URL string
	Text      string // the volume, and where the tape is
	Hint      string // the pack
	Details   string // the version, and when it was written and checked
	Out       string // why the tape does not count
}

type VersionVM struct {
	Name, Text string
	Where      string
	RestoreURL string
}

func newOne(d oneData, now time.Time) OneVM {
	f := d.file
	vm := OneVM{Name: format.Path(path.Base(f.Path))}
	folder := path.Dir(f.Path)
	in := FactVM{Label: copy.FilesItem, Text: copy.FilesNone}
	if d.item != nil {
		in.Text = format.Path(path.Base(d.item.Path))
		if d.item.Path != f.Path {
			in.Text += "/"
			in.Href = routes.CollectionFilesWith(f.Collection, routes.FilesView{Folder: d.item.Path})
		}
	}
	hash := FactVM{Label: copy.FilesHash, Text: copy.FilesNotRead}
	if f.SHA256 != nil {
		hash.Text, hash.Code = f.SHA256.String(), true
	}
	if d.item != nil || d.collection.Kind != collection.Snapshot { // which has no items
		vm.Facts = append(vm.Facts, in)
	}
	vm.Facts = append(vm.Facts, FactVM{Label: copy.FilesColumnSize, Text: format.Bytes(f.Size)}, FactVM{Label: copy.FilesModified, Text: format.DateTime(f.ModTime, now)})
	vm.Facts = append(append(vm.Facts, newDetails(f.Version)...), hash)

	current, earlier, damaged, copies := false, false, false, 0
	for _, v := range slices.Backward(f.Versions) {
		one := VersionVM{Name: copy.FilesVersion(number(v.N)), Text: join(format.Bytes(v.Size), format.Date(v.ModTime, now))}
		selected := routes.RestoreWith(routes.RestoreView{Files: []string{selectFile(f, v.N)}})
		var tapes []string
		for _, l := range inCopyOrder(v.Locations, tapeOf) {
			if l.Readable && !slices.Contains(tapes, l.Tape.ID) {
				tapes = append(tapes, l.Tape.ID)
			}
		}
		one.Where = copy.FilesNowhere
		if len(tapes) > 0 {
			one.Where = copy.FilesOn(strings.Join(tapes, ", "))
		}
		if v.N == f.N {
			one.Name += ", " + copy.FilesCurrent
			vm.Where = newWhere(f, v, d.places, d.trips, now)
			copies = len(tapes)
		}
		if v.Restorable() {
			one.RestoreURL = selected
			if v.N == f.N {
				current, vm.RestoreURL = true, selected
			} else {
				earlier = true
			}
		} else if v.InRest() {
			one.RestoreURL = selected
			if v.N == f.N {
				damaged, vm.RestoreURL = true, selected
			}
		}
		if len(f.Versions) > 1 {
			vm.Versions = append(vm.Versions, one)
		}
	}
	if len(vm.Where) == 0 {
		vm.Nowhere = copy.FilesNowhere
		if f.Writer != nil {
			vm.Nowhere = copy.FilesNowhereYet + writtenBy(*f.Writer) + "."
		}
	}
	switch {
	case current:
	case damaged:
		vm.Why = copy.FilesOnlyDamaged
	case earlier:
		vm.Why = copy.FilesOnlyEarlier
	case f.NeverHere:
		vm.Why = copy.FilesNeverHere
	case f.NAS == catalog.Present:
		vm.Why = copy.FilesCannotYet
	default:
		vm.Why = copy.FilesCannot
	}
	vm.OnNAS = copy.FilesSame
	if at := seenAt(d.collection, f.Path); at != nil {
		vm.OnNAS = join(vm.OnNAS, copy.FilesSeen(format.DateTime(*at, now)))
	}
	switch {
	case f.NAS == catalog.Moved:
		vm.OnNAS = copy.FilesMovedTo(format.Path(f.MovedTo))
	case f.NAS == catalog.Left:
		vm.OnNAS = copy.FilesLeft
	case f.NAS == catalog.Deleted:
		vm.OnNAS, vm.NASTone = copy.FilesNASGone, ui.Warn
	}
	vm.InCopies = copy.FilesCopiesOf(strconv.Itoa(copies), strconv.Itoa(d.collection.Copies), copies >= d.collection.Copies)
	for _, w := range vm.Where {
		if w.Out == "" && !slices.ContainsFunc(vm.ShowOn, func(l ui.Link) bool { return l.Label == copy.FilesShowOn(w.Tape) }) {
			vm.ShowOn = append(vm.ShowOn, ui.Link{Label: copy.FilesShowOn(w.Tape), Href: routes.TapeFilesWith(w.Tape, routes.TapeFilesView{Folder: folder})})
		}
	}
	return vm
}

// newDetails returns what the user keeps about a file, as far as it is known.
func newDetails(v catalog.Version) (all []FactVM) {
	if v.Type != "" {
		all = append(all, FactVM{Label: copy.FilesType, Text: copy.FilesFromContents(v.Type)})
	}
	if v.Owner != nil {
		all = append(all, FactVM{Label: copy.FilesOwner, Text: v.Owner.Numbers() + " " + v.Owner.Octal(), Code: true})
	}
	// The values can be secret, so they are not here. See api.FileDetails.
	var attributes []string
	for _, a := range v.Attributes.List {
		attributes = append(attributes, copy.FilesAttribute(format.Path(a.Name), format.Bytes(int64(len(a.Value)))))
	}
	if v.Attributes.LeftOut > 0 {
		attributes = append(attributes, copy.FilesMoreAttributes(strconv.Itoa(v.Attributes.LeftOut)))
	}
	if len(attributes) > 0 {
		all = append(all, FactVM{Label: copy.FilesAttributes, Text: strings.Join(attributes, ", ")})
	}
	return all
}

// selectFile is a version of a file in a routes.RestoreView.
func selectFile(f collection.File, version int64) string {
	if version == f.N {
		return number(f.ID)
	}
	return number(f.ID) + ":" + number(version)
}

// together makes one place of the pieces that follow each other on a tape, if the file is
// larger than a tape. They are only there so that the end of the tape costs less.
func together(pieces []collection.Location) (all []collection.Location) {
	for _, l := range pieces {
		if n := len(all) - 1; n >= 0 && l.PartSHA256 != nil && all[n].Tape.ID == l.Tape.ID && all[n].PartOffset+all[n].Size == l.PartOffset && all[n].Readable == l.Readable {
			all[n].Size += l.Size
			continue
		}
		all = append(all, l)
	}
	return all
}

// seenAt returns when a scan saw the folder of a file the last time, or nil.
func seenAt(c collection.Collection, file string) (at *time.Time) {
	deepest := ""
	for _, f := range c.Folders {
		if below(path.Dir(file), f.Path) && len(f.Path) > len(deepest) {
			deepest, at = f.Path, f.ScannedAt
		}
	}
	return at
}

func newWhere(f collection.File, v collection.FileVersion, places []library.Place, trips []library.Trip, now time.Time) (all []WhereVM) {
	at := inCopyOrder(together(v.Locations), tapeOf)
	slices.SortStableFunc(at, func(a, b collection.Location) int { return cmp.Compare(unreadable(a), unreadable(b)) }) // what counts first
	for _, l := range at {
		one := WhereVM{Tape: l.Tape.ID, URL: routes.TapesWith(routes.TapesView{Tape: l.Tape.ID})}
		one.Text = join(l.Tape.Name, where(l.Tape, places, trips))
		parts := []string{copy.FilesVersionOf(number(v.N), strconv.Itoa(len(f.Versions)))}
		if l.Partition != "" {
			parts = append(parts, copy.FilesBlock(format.Count(l.Block)))
		}
		if l.Pack != 0 {
			one.Hint = copy.FilesInPackOf(format.Bytes(l.PackSize), format.Count(l.Offset), format.Bytes(l.Size))
		}
		if l.Size < v.Size {
			parts = append(parts, copy.FilesPart(format.Bytes(l.Size)))
		}
		written := copy.FilesWritten(format.Date(l.WrittenAt, now))
		if l.Job != 0 {
			written = copy.FilesWrittenBy(format.Date(l.WrittenAt, now), number(l.Job))
		}
		parts = append(parts, written)
		// The whole tape can have been read again since then.
		checked := l.VerifiedAt
		if at := l.Tape.CheckedAt; at != nil && (checked == nil || at.After(*checked)) {
			checked = at
		}
		if checked != nil {
			parts = append(parts, copy.FilesChecked(format.Date(*checked, now)))
		}
		one.Details = join(parts...)
		if !l.Readable {
			one.Out = copy.FilesUnreadable
			if l.Tape.Condition == library.Lost {
				one.Out = copy.FilesLostTape
			}
		}
		all = append(all, one)
	}
	return all
}

// By tape.

// TapePageVM is the page By tape. Without a tape it has only Shell.
type TapePageVM struct {
	Shell       layout.ShellVM
	Pick        PickVM
	List, Panel templ.Component
}

type TapeListVM struct {
	ID     string
	URL    string
	Count  string
	Folder string
	Orders []OptionVM
	Search SearchVM
	Crumbs []ui.Link
	Name   string
	Wrong  string
	Empty  string
	Partly string
	Own    bool // the folder of tapeshelf itself
	// OwnSize is that of the folder, or "" if nobody knows it yet.
	OwnSize string
	Rows    []RowVM
	// Where says whether a row has a place on the tape. The catalog has none for a folder.
	Where     bool
	Note      string
	FirstURL  string
	NextURL   string
	NextLabel string
}

type tapeListData struct {
	tape       library.Tape
	files      int64 // on the tape
	collection collection.Collection
	shown      string
	view       routes.TapeFilesView
	page       paging.Page[collection.OnTapeEntry]
	wrong      string
}

const inOrder = "written"

func newTapeList(d tapeListData) TapeListVM {
	id, v := d.tape.ID, d.view
	v.Folder = d.shown
	if v.Order != "" {
		v.Order = inOrder
	}
	link := func(folder string) string {
		return routes.TapeFilesWith(id, routes.TapeFilesView{Folder: folder, Order: v.Order})
	}
	vm := TapeListVM{
		URL: routes.TapeFiles(id), Folder: fieldPath(d.shown), Wrong: d.wrong,
		Orders: []OptionVM{{"", copy.TapeFilesByFolder, v.Order == ""}, {inOrder, copy.TapeFilesWritten, v.Order != ""}},
		Search: SearchVM{Label: copy.FilesIn(id), TapeOnly: id},
	}
	if d.files > 0 {
		vm.Count = countFiles(d.files)
	}
	vm.Crumbs, vm.Name = crumbs(d.collection, d.shown, link)
	if d.wrong != "" {
		return vm
	}
	vm.Own = v.Cursor == "" && (d.shown == "/" || isTop(d.collection, d.shown))
	if own := d.tape.OwnBytes; own != nil {
		vm.OwnSize = format.Bytes(*own)
	}
	for _, e := range d.page.Items {
		row := newTapeRow(e, v, d.tape, d.shown)
		vm.Rows, vm.Where = append(vm.Rows, row), vm.Where || row.Where != ""
	}
	if d.collection.Kind == collection.Snapshot && v.Order == "" {
		vm.Note = copy.TapeFilesSnapshot
	}
	if v.Cursor != "" {
		first := v
		first.Cursor = ""
		vm.FirstURL = routes.TapeFilesWith(id, first)
	}
	if d.page.Next != "" {
		v.Cursor = d.page.Next
		vm.NextURL, vm.NextLabel = routes.TapeFilesWith(id, v), copy.FilesNext
	}
	vm.Empty, vm.Partly = emptyList(len(d.page.Items), d.page.Next, false)
	if vm.Empty == copy.FilesEmpty {
		vm.Empty = copy.TapeFilesEmpty
	}
	if vm.Partly != "" || vm.Empty == copy.FilesLooking {
		vm.NextLabel = copy.FilesGoOn
	}
	return vm
}

func newTapeRow(e collection.OnTapeEntry, v routes.TapeFilesView, t library.Tape, folder string) RowVM {
	if f := e.Folder; f != nil {
		v.Folder, v.Cursor = f.Path, ""
		row := RowVM{ID: "files-folder-" + number(f.ID), Name: format.Path(f.Name) + "/", IsFolder: true, URL: routes.TapeFilesWith(t.ID, v)}
		for _, on := range f.Tapes {
			if on.Tape.ID == t.ID {
				row.Size, row.Note = format.Bytes(on.Bytes), join(itemsOnTape(*f, t), countFiles(on.Files))
			}
		}
		if f.Items > 0 && f.ListedFolder.Item == 0 && f.WaitingItems > 0 {
			row.Note = join(row.Note, copy.FilesNew(format.Count(f.WaitingItems)))
		}
		switch {
		case f.MovedAway():
			row.Note = join(row.Note, copy.FilesMoved)
		case f.Files == 0 && f.Gone > 0:
			row.Note = join(row.Note, copy.FilesGone)
		}
		return row
	}
	f := e.File
	name := path.Base(f.Path)
	if v.Order != "" {
		name = strings.TrimPrefix(f.Path, strings.TrimSuffix(folder, "/")+"/")
	}
	row := RowVM{
		ID: "files-row-" + number(f.ID) + "-" + number(e.Version), Name: format.Path(name), Size: format.Bytes(f.Size),
		URL: routes.CollectionFilesWith(f.Collection, routes.FilesView{Folder: path.Dir(f.Path), File: f.ID}),
	}
	if f.NAS != catalog.Present {
		row.Note, _ = fileStatus(*f)
	}
	if e.Location == nil {
		return row
	}
	row.Size = format.Bytes(e.Location.Size)
	if e.Version != f.N {
		row.Note = join(copy.TapeFilesOlder(number(e.Version)), row.Note)
	}
	if e.Location.Partition != "" {
		row.Where = copy.FilesBlock(format.Count(e.Location.Block))
	}
	if e.Location.Pack != 0 {
		row.Where = join(row.Where, copy.FilesInPackAt(format.Count(e.Location.Offset)))
	}
	return row
}

// itemsOnTape counts the items of a folder that a tape has. The catalog knows only how many of
// them are on some tape, so they are counted only if no other volume has files of the folder.
func itemsOnTape(f collection.FolderEntry, t library.Tape) string {
	if f.Items == 0 || f.ListedFolder.Item != 0 {
		return ""
	}
	for _, on := range f.Tapes {
		if on.Tape.Condition == library.OK && on.Files > 0 && on.Tape.Volume != t.Volume {
			return ""
		}
	}
	written := f.Items - f.WaitingItems - f.LaterItems
	if written == f.Items {
		return countItems(f.Items)
	}
	return copy.TapeFilesItemsOf(format.Count(written), countItems(f.Items))
}

// TapePanelVM is the tape next to its files.
type TapePanelVM struct {
	ID         string
	Tape, Name string
	Where      string
	Out        string // why nothing is restored from it
	Facts      []FactVM
	RestoreURL string
	SummaryURL string // "" if there is nothing to show
	Check      ui.Action
	// CannotCheck says why there is no button for a check, or is "".
	CannotCheck string
}

type panelData struct {
	tape       library.Tape
	collection collection.Collection
	places     []library.Place
	trips      []library.Trip
	summary    bool // the summary of the collection has an entry for the tape
	cannotRead bool // no drive here can read the tape
}

// Where is where for the other pages.
func Where(t library.Tape, places []library.Place, trips []library.Trip) string {
	return where(t, places, trips)
}

// where says where a tape is, in words that follow its number.
func where(t library.Tape, places []library.Place, trips []library.Trip) string {
	name := func(id string) string {
		for _, p := range places {
			if p.ID == id {
				return p.Name
			}
		}
		return id
	}
	for _, trip := range trips {
		if t.Trip != 0 && trip.ID == t.Trip {
			return copy.TapeFilesOnWay(name(trip.To))
		}
	}
	if t.Place == "" {
		return ""
	}
	return copy.TapeFilesAt(name(t.Place))
}

func newTapePanel(d panelData, now time.Time) TapePanelVM {
	t, c := d.tape, d.collection
	vm := TapePanelVM{ID: "", Tape: t.ID, Name: t.Name}
	generation := ""
	if t.Generation != 0 {
		generation = format.Generation(t.Generation)
	}
	vm.Where = join(generation, where(t, d.places, d.trips))
	in := FactVM{Label: copy.FilesCollection, Text: cmp.Or(c.Name, t.Name)}
	if c.ID != "" {
		in.Href = routes.CollectionFiles(c.ID)
		if t.Volume > 0 {
			in.After = copy.CollectionVolumeName(t.Volumes())
		}
	}
	state := copy.TapeFilesOpen
	if t.Full {
		state = copy.TapeFilesFull
	}
	used := FactVM{Label: copy.TapeFilesUsed, Text: join(format.BytesOf(t.Usage.Used(), t.Usage.Used()+t.Usage.Free), state)}
	vm.Facts = []FactVM{in, used}
	if t.WrittenAt != nil {
		vm.Facts = append(vm.Facts, FactVM{Label: copy.TapeFilesDate, Text: copy.TapeFilesSince(format.Date(t.FormattedAt, now), format.Date(*t.WrittenAt, now))})
	}
	var others []string
	for _, v := range c.Volumes {
		if v.Number != t.Volume || v.State == library.VolumeReplaced {
			continue
		}
		for _, one := range v.Copies {
			if one.Tape != t.ID && one.State == library.CopyWritten {
				others = append(others, one.Tape)
			}
		}
	}
	copies := FactVM{Label: copy.TapeFilesCopies, Text: strings.Join(others, ", ")}
	if len(others) == 0 {
		copies.Text = copy.TapeFilesWanted(strconv.Itoa(c.Copies))
	}
	checked := FactVM{Label: copy.TapeFilesChecked, Text: copy.TapeFilesNever}
	if t.CheckedAt != nil {
		checked.Text = format.Date(*t.CheckedAt, now)
		// A check that cannot read a file makes the tape suspect.
		if t.Condition == library.OK && !t.Suspect && t.CheckFailedAt == nil {
			checked.Text = copy.TapeFilesAllOK(checked.Text)
		}
	}
	if t.CheckFailedAt != nil {
		checked.Text = copy.TapeCheckFailed(checked.Text, format.Date(*t.CheckFailedAt, now))
	}
	vm.Facts = append(vm.Facts, copies, checked)
	switch t.Condition {
	case library.OK:
		vm.RestoreURL = routes.RestoreWith(routes.RestoreView{Tape: t.ID})
		if d.cannotRead {
			vm.CannotCheck = copy.TapeCannotCheck(t.ID)
		} else {
			vm.Check = ui.Action{Label: copy.TapeFilesCheck, Of: t.ID, URL: routes.TapeCheck(t.ID)}
		}
	case library.Lost:
		vm.Out = copy.TapeFilesLost
	case library.Damaged:
		vm.Out, vm.RestoreURL = copy.TapeFilesDamaged, routes.RestoreWith(routes.RestoreView{Tape: t.ID})
	default:
		vm.Out = copy.TapeFilesOut
	}
	if d.summary {
		vm.SummaryURL = routes.CollectionSummaryOfTape(t.Collection, t.ID)
	}
	return vm
}
