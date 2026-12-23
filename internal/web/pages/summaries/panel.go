package summaries

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/files"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// This file has the panel of an entry that somebody has chosen in the frame. All of it comes from
// the catalog. The frame only names a path.

// sideID is what stands beside the frame.
const sideID = "summary-side-in"

// SideVM is what stands beside the frame, or over the page in a narrow window.
type SideVM struct {
	ID string
	// Name is the id of the heading that names all of it, or "" if there is nothing.
	Name string
	// Back is the name of the collection, for the button that closes the panel in a narrow window.
	Back  string
	Panel *PanelVM // nil if no entry is open
	// Picked is what somebody has selected, or nil. Selected says it to a screen reader.
	Picked   *PickedVM
	Selected string
}

// PickedVM is the box with everything that is selected.
type PickedVM struct {
	Title, Size string
	Tapes       []files.NeededVM
	Notes       []string
	Problem     string
	Fields      [][2]string // for the page Restore
	Ready       bool        // something can be restored
}

// TickVM is a checkbox that selects an entry. Value is "" if nothing of it can be restored.
type TickVM struct {
	ID, Value, Label string
	Checked          bool
}

// PanelVM is everything about one entry.
type PanelVM struct {
	Entry            string // its path, as it stands in the address of the page
	Title, Sub, Says string
	Picture, Letter  string // the address, or what is there in place of a picture
	State            string
	Tone             ui.Tone // of State. Without one it is no pill.
	Versions         string  // "3 versions", or "" for an entry without any
	Groups           []VersionsVM
	MoreVersions     string
	All              bool   // there are several to select
	Tick             TickVM // of an entry without versions
	Tapes            []EntryTapeVM
	Asks, Why, Wait  string
	Lost             []LostVM
	Restore          *ui.BtnProps // nil if nothing can be restored
	Path, Size       string
	FilesURL         string
	Notes            []string
	Description      string
	Tags             []string
	Fields, Links    []PanelFieldVM
}

// VersionsVM is a part of the versions.
type VersionsVM struct {
	Heading string // "" for the first part, and "Not on T007"
	All     []VersionVM
}

// VersionVM is a line in the list of versions.
type VersionVM struct {
	ID, URL             string
	Entry               string // the path
	Edition, File, Year string
	Tapes               []string
	State               string // if no tape can be read that has it
	Tone                ui.Tone
	Open                bool
	Tick                TickVM
}

// EntryTapeVM is a tape that has something of an entry.
type EntryTapeVM struct {
	ID, Text string
	Bad      bool // nobody can read it now
}

// LostVM is the way to the page where a tape that was lost is marked as found.
type LostVM struct{ Tape, URL string }

// PanelFieldVM is a field of an entry, or a link with URL.
type PanelFieldVM struct{ Label, Text, URL string }

// readable says whether something can be the path of an entry at all.
func readable(path string) bool {
	return path != "" && len(path) <= maxPath && utf8.ValidString(path) && !strings.ContainsRune(path, 0)
}

// asked is what the page wants to show beside the frame.
type asked struct {
	collection string
	tape       string // the one that is chosen above the frame, or ""
	// path is the entry that somebody has chosen just now, and open the one that is open. A path
	// without an entry changes nothing.
	path, open string
	picks      changes
}

// changes is what is selected, and what somebody has done with it since the last answer: "Select nothing",
// "Select all" in the panel of an entry, and the ticks that he has set or taken away after that.
type changes struct {
	files.Picks
	clear     bool
	all       string
	add, drop []string
}

func readChanges(q url.Values) changes {
	c := changes{Picks: files.ReadPicks(q), clear: q.Has("clear"), all: q.Get("all"), add: q["add"], drop: q["drop"]}
	if c.clear {
		c.Picks = files.Picks{}
	}
	return c
}

// Entry answers with what stands beside the frame after somebody has chosen something there. The
// path is whatever the view has sent, so only one that has an entry changes anything.
func (h *Handler) Entry(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	vm, err := h.side(r.Context(), asked{collection: r.PathValue("id"), tape: q.Get("tape"), path: q.Get("path"), open: q.Get("open"), picks: readChanges(q)})
	if err != nil {
		// What is open and what is selected stays, so the message comes beside it.
		h.render.FailAction(w, r, sideID, err)
		return
	}
	h.render.OK(w, r, Side(*vm))
}

func (h *Handler) side(ctx context.Context, ask asked) (*SideVM, error) {
	c, err := h.app.Collection(ctx, ask.collection)
	if err != nil {
		return nil, err
	}
	vm := &SideVM{ID: sideID, Back: c.Name}
	var e *app.EntryDetails
	for _, at := range []string{ask.path, ask.open} {
		if e == nil && readable(at) {
			if e, err = h.app.SummaryEntry(ctx, ask.collection, at); err != nil {
				return nil, err
			}
		}
	}
	picks, err := h.picks(ctx, ask, e)
	if err != nil {
		return nil, err
	}
	d := panelData{ask: ask, entry: e, picks: picks}
	if d.places, err = h.app.Places(ctx); err != nil {
		return nil, err
	}
	if d.trips, err = h.app.Trips(ctx); err != nil {
		return nil, err
	}
	vm.Selected = copy.PhotosNoSelection
	if d.picks.Count() > 0 {
		var reading *restoring.Reading
		if !d.picks.TooMany() {
			if reading, err = h.app.RestoreReads(ctx, d.picks.Selection()); err != nil {
				return nil, err
			}
			d.picks.Keep(reading.Entries)
		}
		vm.Picked = newPicked(d, reading)
	}
	if vm.Picked != nil {
		vm.Name, vm.Selected = "summary-selected", join(vm.Picked.Title, vm.Picked.Size)
		for _, t := range vm.Picked.Tapes {
			vm.Selected = join(vm.Selected, t.Tape)
		}
	}
	if e != nil {
		vm.Name, vm.Panel = "summary-title", newPanel(d)
	}
	return vm, nil
}

// picks makes the changes to what is selected. e is the open entry, or nil.
func (h *Handler) picks(ctx context.Context, ask asked, e *app.EntryDetails) (files.Picks, error) {
	picks := ask.picks.Picks
	add := ask.picks.add
	if at := ask.picks.all; readable(at) {
		of := e
		if of == nil || of.Entry.Path != at {
			var err error
			if of, err = h.app.SummaryEntry(ctx, ask.collection, at); err != nil {
				return picks, err
			}
		}
		if of != nil {
			for _, v := range of.Versions {
				if one := files.PickOf(v.Files); one != "" {
					add = append(slices.Clip(add), one)
				}
			}
		}
	}
	for _, one := range ask.picks.drop {
		add = slices.DeleteFunc(slices.Clone(add), func(other string) bool { return other == one })
		picks.Drop(one)
	}
	if len(add) > 0 {
		picks.Add(add...)
	}
	return picks, nil
}

// newPicked is the box, or nil if the catalog has nothing of it any more. reading is nil if there
// is too much to look it up.
func newPicked(d panelData, reading *restoring.Reading) *PickedVM {
	n := d.picks.Count()
	if n == 0 {
		return nil
	}
	vm := &PickedVM{Title: copy.SummarySelected(format.Count(n)), Fields: d.picks.Fields()}
	if d.picks.Full {
		vm.Problem = copy.SummaryNotMore(strconv.Itoa(routes.MaxSelected))
	}
	if reading == nil {
		vm.Problem = copy.RestoreTooMany(strconv.Itoa(routes.MaxSelected))
		return vm
	}
	vm.Ready = reading.Files+reading.Rest.Files > 0
	bytes, about, tapes := reading.Bytes, reading.About, reading.Tapes
	if reading.Files == 0 {
		bytes, about, tapes = reading.Rest.Bytes, reading.Rest.About, reading.Rest.Tapes
	}
	if vm.Size = format.Bytes(bytes); about {
		vm.Size = copy.RestoreAbout(vm.Size)
	}
	vm.Tapes = files.Needed(tapes, reading.InDrive, reading.CannotRead, d.places, d.trips)
	none := 0
	for _, e := range reading.Entries {
		if e.Files+e.Rest.Files == 0 {
			none++
		}
	}
	if reading.Rest.Files > 0 {
		vm.Notes = append(vm.Notes, copy.FilesOnlyDamagedSome(files.And(reading.Rest.Damaged())))
	}
	if none > 0 {
		vm.Notes = append(vm.Notes, copy.SummaryCannotNow(format.Count(none), none == 1))
	}
	return vm
}

// tick is the checkbox of an entry.
func (d panelData) tick(v app.EntryFiles) TickVM {
	one := files.PickOf(v.Files)
	if one == "" {
		return TickVM{}
	}
	return TickVM{ID: "summary-tick-" + strconv.FormatInt(v.Entry.ID, 10), Value: one, Label: copy.SummarySelectOne(v.Entry.Title), Checked: d.picks.Has(one)}
}

type panelData struct {
	ask    asked
	entry  *app.EntryDetails // nil without an open one
	picks  files.Picks
	places []library.Place
	trips  []library.Trip
}

func newPanel(d panelData) *PanelVM {
	e := d.entry
	s := e.Entry
	vm := &PanelVM{Entry: s.Path, Title: s.Title, Description: s.Description, Tags: s.Tags, Path: s.Path, Letter: letter(s.Title)}
	vm.Sub = join(s.Subtitle, year(s.Year))
	if len(e.Versions) == 0 {
		vm.Sub = join(vm.Sub, s.Edition)
		vm.Tick = d.tick(e.EntryFiles)
	}
	if e.PictureTag != "" {
		vm.Picture = routes.SummaryPicture(e.Collection, s.PictureHash.String(), e.PictureTag)
	}
	held := inOrder(e.EntryFiles)
	vm.State, vm.Tone = onNAS(e.EntryFiles, held)
	for _, t := range held {
		vm.Tapes = append(vm.Tapes, newEntryTape(d, t))
	}
	asks := numbers(e.Files.Tapes)
	if size, about := e.Size(); size > 0 || e.Files.Files > 0 {
		vm.Size = format.Bytes(size)
		if about {
			vm.Size = copy.RestoreAbout(vm.Size)
		}
	}
	vm.FilesURL = filesURL(e.EntryFiles)
	says := asks
	switch {
	case len(asks) > 0:
		if len(held) > 1 {
			vm.Asks = copy.SummaryAsksFor(asks)
		}
		label := copy.SummaryRestore
		if len(e.Versions) > 0 {
			label = copy.SummaryRestoreVersion
		}
		vm.Restore = &ui.BtnProps{Label: label, Href: routes.RestorePath(s.Path), Size: ui.Size40}
		if vm.Tone == ui.Bad {
			vm.Restore.Kind = ui.BtnPrimary // the tape is the only way to get it
		}
		if n := waiting(e.EntryFiles); n > 0 {
			vm.Notes = append(vm.Notes, copy.SummaryNewer(format.Count(n), n == 1))
		}
	case e.Files.Rest.Files > 0:
		vm.Why = copy.FilesOnlyDamaged
		vm.Restore = &ui.BtnProps{Label: copy.SummaryRestore, Href: routes.RestorePath(s.Path), Size: ui.Size40}
		says = []string{vm.Why}
	default:
		vm.Why, vm.Wait, vm.Lost = cannot(e.EntryFiles, held)
		says = []string{cmp.Or(vm.State, vm.Why)}
		if len(held) > 0 {
			says = []string{vm.Why}
		}
	}
	vm.Says = s.Title + ": " + strings.Join(says, ", ")
	if s.Kept {
		var tapes []string
		for _, t := range held {
			tapes = append(tapes, t.Tape.ID)
		}
		vm.Notes = append(vm.Notes, copy.SummaryNoLongerListed(tapes))
	}
	for _, f := range e.Fields {
		if text := valueOf(s.Fields[f.Name]); text != "" {
			vm.Fields = append(vm.Fields, PanelFieldVM{Label: cmp.Or(f.Label, f.Name), Text: text})
		}
	}
	for _, label := range slices.Sorted(maps.Keys(s.Links)) {
		address := s.Links[label]
		// The reader of the bundle lets no other address through. It is a link of a stranger, so
		// this page does not rely on that alone.
		if strings.HasPrefix(address, "https://") || strings.HasPrefix(address, "http://") {
			vm.Links = append(vm.Links, PanelFieldVM{Label: label, Text: address, URL: address})
		}
	}
	versions(vm, d)
	return vm
}

// versions fills in the list of the versions, with those that the chosen tape has at its top.
func versions(vm *PanelVM, d panelData) {
	e := d.entry
	if len(e.Versions) == 0 {
		return
	}
	vm.Versions = copy.SummaryPanelVersions(format.Count(len(e.Versions)))
	if e.MoreVersions {
		vm.MoreVersions = copy.SummaryMoreVersions
	}
	here, others := VersionsVM{}, VersionsVM{Heading: copy.SummaryNotOn(d.ask.tape)}
	for _, v := range e.Versions {
		s, held := v.Entry, v.Files.Held()
		one := VersionVM{
			ID: "summary-version-" + strconv.FormatInt(s.ID, 10), URL: routes.CollectionSummaryEntryOpen(e.Collection, d.ask.tape, s.Path), Entry: s.Path,
			Edition: s.Edition, File: path.Base(s.Path), Year: year(s.Year), Tapes: numbers(v.Files.Tapes), Open: s.Path == e.Entry.Path,
		}
		if one.Tick = d.tick(v); one.Tick.Value != "" {
			one.Tick.Label += " (" + cmp.Or(s.Edition, path.Base(s.Path)) + ")"
			vm.All = true
		}
		if len(one.Tapes) == 0 {
			one.State, one.Tone = unreadable(v, held)
		}
		on := func(t collection.Held) bool { return t.Tape.ID == d.ask.tape }
		if d.ask.tape == "" || slices.ContainsFunc(held, on) {
			here.All = append(here.All, one)
		} else {
			others.All = append(others.All, one)
		}
	}
	for _, group := range []VersionsVM{here, others} {
		if len(group.All) > 0 {
			vm.Groups = append(vm.Groups, group)
		}
	}
}

// inOrder returns the tapes that have something of an entry: first those for which a restore asks,
// in its order, then the others that can be read.
func inOrder(e app.EntryFiles) []collection.Held {
	held := e.Files.Held()
	place := func(t collection.Held) int {
		i := slices.IndexFunc(e.Files.Tapes, func(on collection.OnTapes) bool { return on.Tape.ID == t.Tape.ID })
		if i < 0 {
			return len(e.Files.Tapes)
		}
		return i
	}
	slices.SortStableFunc(held, func(a, b collection.Held) int { return cmp.Compare(place(a), place(b)) })
	return held
}

func numbers(tapes []collection.OnTapes) (all []string) {
	for _, t := range tapes {
		all = append(all, t.Tape.ID)
	}
	return all
}

// onNAS says whether the NAS still has the files. It is bad if only a tape can bring them back.
func onNAS(e app.EntryFiles, held []collection.Held) (string, ui.Tone) {
	if f := e.Files.File; f != nil {
		switch f.NAS {
		case catalog.Moved:
			return copy.RestoreMoved(format.Path(f.MovedTo)), ""
		case catalog.Left:
			return copy.FilesLeft, ""
		}
	}
	switch {
	case e.Files.File == nil && e.Files.Folder == nil:
		return "", ""
	case e.Files.Folder != nil && e.Files.Folder.MovedAway():
		return copy.FilesMoved, ""
	case !e.OnNAS():
		return copy.FilesGone, ui.Bad
	case len(held) == 0 && waiting(e) > 0:
		return copy.FilesWaits, ui.Warn
	}
	return copy.RestoreSame, ""
}

// waiting is how many files on the NAS no tape has, also those that are kept for later.
func waiting(e app.EntryFiles) int64 {
	switch {
	case e.Files.Folder != nil:
		return e.Files.Folder.WaitingFiles + e.Files.Folder.LaterFiles
	case e.Files.File == nil || e.Files.File.NAS != catalog.Present:
		return 0
	}
	switch e.Files.File.TapeStatus {
	case catalog.Waiting, catalog.Queued, catalog.Later:
		return 1
	}
	return 0
}

// unreadable says for a version why nobody can restore it.
func unreadable(e app.EntryFiles, held []collection.Held) (string, ui.Tone) {
	if len(held) == 0 {
		if waiting(e) > 0 {
			return copy.FilesWaits, ui.Warn
		}
		return copy.FilesNone, ""
	}
	if !slices.ContainsFunc(held, func(t collection.Held) bool { return t.Tape.Condition != library.Lost }) {
		return copy.FilesLostTape, ui.Bad
	}
	return copy.FilesUnreadable, ui.Bad
}

func newEntryTape(d panelData, t collection.Held) EntryTapeVM {
	e := d.entry
	name := t.Tape.Name
	if t.Tape.Copy > 1 {
		name += ", " + copy.SummaryTapeCopy(strconv.Itoa(t.Tape.Copy))
	}
	vm := EntryTapeVM{ID: t.Tape.ID, Bad: !t.Counts}
	at := files.Where(t.Tape, d.places, d.trips)
	switch {
	case t.Tape.Condition != library.OK:
		is, _ := whereIs(t.Tape, d.places, d.trips)
		at = strings.TrimPrefix(is, "is ")
	case !t.Counts:
		at = join(copy.FilesUnreadable, at)
	case slices.Contains(e.CannotRead, t.Tape.ID):
		at = copy.RestoreCannotRead
	case slices.Contains(e.InDrive, t.Tape.ID):
		at = copy.RestoreInDrive
	}
	vm.Text = join(name, at)
	if t.Counts && t.Bytes < e.Files.Bytes {
		vm.Text = join(vm.Text, copy.FilesPart(format.Bytes(t.Bytes)))
	}
	return vm
}

// cannot says why nothing of an entry can be restored, what is going to change that, and which
// tapes would.
func cannot(e app.EntryFiles, held []collection.Held) (why, wait string, lost []LostVM) {
	if len(held) > 0 {
		for _, t := range held {
			if t.Tape.Condition == library.Lost {
				lost = append(lost, LostVM{t.Tape.ID, routes.TapesWith(routes.TapesView{Tape: t.Tape.ID})})
			}
		}
		return copy.FilesCannot, "", lost
	}
	var w *collection.Writer
	later := false
	if f := e.Files.File; f != nil {
		w, later = f.Writer, f.TapeStatus == catalog.Later
	} else if f := e.Files.Folder; f != nil {
		w, later = f.Writer, f.WaitingFiles == 0 && f.LaterFiles > 0
	}
	switch {
	case later:
		return copy.RestoreKeptForLater, "", nil
	case waiting(e) == 0 && e.OnNAS():
		return copy.SummaryUnderOther, "", nil
	case waiting(e) == 0:
		return copy.FilesCannot, "", nil
	case w != nil:
		wait = files.WrittenBy(*w)
	}
	return copy.FilesCannotYet, wait, nil
}

// filesURL is the folder on the page Files, or the folder around a file, with its details.
func filesURL(e app.EntryFiles) string {
	if f := e.Files.File; f != nil {
		return routes.CollectionFilesWith(f.Collection, routes.FilesView{Folder: path.Dir(f.Path), File: f.ID})
	}
	if f := e.Files.Folder; f != nil {
		return routes.CollectionFilesWith(e.Files.Collection, routes.FilesView{Folder: f.Path})
	}
	return ""
}

// valueOf is the value of a field as text.
func valueOf(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case []string:
		return strings.Join(v, ", ")
	}
	return ""
}

func year(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// letter is in the place of a picture.
func letter(title string) string {
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	return ""
}

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), " · ")
}
