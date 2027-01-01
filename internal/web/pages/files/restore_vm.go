package files

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

type RestorePageVM struct {
	Shell layout.ShellVM
	Form  templ.Component
}

// RestoreVM is the form.
type RestoreVM struct {
	Find        string // the label of the field
	Text        string
	Collections []OptionVM
	Include     []OptionVM
	AsOfs       []OptionVM // the snapshots, for a collection that has some
	Only        []OptionVM // the parts of the one that is shown
	Hidden      []OptionVM // fields that nobody sees
	Note        string     // about the path in the address
	Wrong       string

	Strip *StripVM // the hits in the summaries; nil without any

	Title  string // of the list; "" if there is none
	Sub    string
	Past   *PastVM
	Crumbs []OptionVM // the folders above: where a button leads, and its text
	Name   string
	Tape   string // only files on it
	Hits   []HitVM
	// SelectAll is the button for that, or "" if nothing in the list can be selected.
	SelectAll string
	Empty     string
	More      string // why to leave something out of an empty list
	Looking   *LookingVM
	Partly    string
	First     bool
	Next      string // the cursor

	Also      []HitVM // selected, and not in the list
	Summary   string  // read out by screen readers
	Heading   string
	Size      string
	About     bool
	Notes     []string
	TooMany   string
	AsOf      string
	Tapes     []NeededVM
	TapeTitle string
	Bar       string // the tapes in short, for the lower edge of a narrow window

	Ready     bool // something is selected that can be restored
	To        []DestinationVM
	OtherPath string
	Other     string
	Plan      *ui.LazyProps // what the restore needs; nil without a selection or a folder
	PlanID    string        // of the place around it
	Queue     ui.Action
	Snapshots []ui.Link
}

// RestorePlanVM is what the drives and the disks say about a restore.
type RestorePlanVM struct {
	ID        string
	Refused   string
	Tapes     []NeededVM
	TapeTitle string
	Exact     string // what a snapshot has of the selection
	Missing   string
	// LeftOut says how many files are not in the snapshot. LeftOutFiles are their paths, and
	// LeftOutTitle says so if there are more.
	LeftOut, LeftOutTitle string
	LeftOutFiles          []string
	Damaged               *DamagedVM
	CannotRead            string // about tapes that no drive here can read
	Never                 string // why there is no button, if that is so for all of them
	Free                  string
	When                  string
}

// DamagedVM is the question whether to read tapes that are marked as damaged.
type DamagedVM struct {
	Title string
	Means string // to read them
	Queue ui.Action
	// Fields are what the button sends, if it is in no form.
	Fields [][2]string
}

// LookingVM is an answer without a hit from a search that has not come to its end.
type LookingVM struct {
	ID  string
	URL string
}

// HitVM is a line with a checkbox.
type HitVM struct {
	ID          string
	Name, Value string // of the checkbox; Value is "" if nothing can be restored
	Checked     bool
	Covered     bool   // by a folder that is selected, so it cannot be left out
	Line        string // the class of a folder above its files in the same list, or of these files
	Path        string
	Label       string // what is selected, if that is not Path
	Open        string // the folder that a button opens
	Note        string
	Collection  string
	Size        string
	Tapes       string
	Volume      string
	Picture     string // the address of a small one
}

type NeededVM struct{ Tape, Text, Size string }

// DestinationVM is a choice of where the files go. Conflict adds what happens to a file of the
// same name.
type DestinationVM struct {
	ui.ChoiceProps
	Conflict bool
}

func newRestore(d restoreData, now time.Time) RestoreVM {
	ask := d.ask
	vm := RestoreVM{
		Text: ask.Text, Note: d.note, Wrong: d.wrong, Tape: ask.Tape,
		Collections: []OptionVM{{"", copy.RestoreAll, ask.Collection == ""}},
		Include:     []OptionVM{{"", copy.RestoreGoneToo, ask.Include == ""}, {"nas", copy.RestoreNASOnly, ask.Include != ""}},
	}
	names := map[string]string{}
	vm.Find = copy.RestoreFindFiles
	for _, c := range d.collections {
		names[c.ID] = c.Name
		// Only the summary of a collection with an exporter has titles.
		if c.Settings.Exporter != nil && (ask.Collection == "" || ask.Collection == c.ID) {
			vm.Find = copy.RestoreFind
		}
		vm.Collections = append(vm.Collections, OptionVM{c.ID, c.Name, c.ID == ask.Collection})
		if c.Kind == collection.Snapshot {
			vm.Snapshots = append(vm.Snapshots, ui.Link{Label: c.Name, Href: routes.Snapshots(c.ID)})
		}
	}
	vm.Strip = newStrip(d, names)
	open := ""
	if vm.Strip != nil && vm.Strip.Open != nil {
		open = ask.Versions
	}
	for _, f := range []OptionVM{
		{Value: fieldWas, Label: ask.Collection}, {Value: fieldOf, Label: ask.listKey()}, {Value: fieldCursor, Label: ask.cursor},
		{Value: "path", Label: FieldPath(ask.Path)}, {Value: "tape", Label: ask.Tape}, {Value: fieldThen, Label: ask.AsOf},
		{Value: "versions", Label: open},
	} {
		// The server has to know that the form was sent once, so the first one is always there.
		if f.Label != "" || f.Value == fieldWas {
			vm.Hidden = append(vm.Hidden, f)
		}
	}
	snapshotFields(&vm, d, now)
	listOfHits(&vm, d, names, now)
	selection(&vm, d, names, now)
	return vm
}

// listOfHits fills in the list.
func listOfHits(vm *RestoreVM, d restoreData, names map[string]string, now time.Time) {
	ask := d.ask
	if !d.searches && !d.browses {
		vm.Empty = copy.RestoreHow
		return
	}
	vm.Title = copy.RestoreBrowsing
	if d.searches {
		vm.Title, vm.Sub = copy.RestoreResults, copy.RestoreNoTape
	}
	if c, ok := find(d.collections, ask.Collection); ok && (d.browses || ask.Path != "") {
		folder := cleaned(ask.Path)
		above, name := crumbs(c, folder, func(folder string) string { return folder })
		vm.Name = name
		for _, one := range above {
			vm.Crumbs = append(vm.Crumbs, OptionVM{Value: FieldPath(one.Href), Label: one.Label})
		}
	} else if ask.Path != "" {
		vm.Name = format.Path(ask.Path)
		vm.Crumbs = []OptionVM{{Value: "/", Label: copy.FilesAllFolders}}
	}
	if d.wrong != "" {
		return
	}
	if d.past.is() {
		pastHits(vm, d, now)
	}
	// Items count for the title, which counts the rows as the mockup does: a full page of a
	// search has atOnce files and up to itemsOfHits items. They do not count for whether the
	// page is full, because a page has an item only if it has one of its files.
	files, items, pictures := 0, 0, false
	for _, one := range d.hits {
		if one.past != nil {
			files++
			continue
		}
		hit := newHit(one, d, names, now)
		vm.Hits = append(vm.Hits, hit)
		if hit.Value != "" {
			vm.SelectAll = copy.RestoreSelectShown
		}
		if one.item == nil {
			files++
		} else {
			items++
		}
		pictures = pictures || hit.Picture != ""
	}
	vm.First = ask.cursor != ""
	if d.searches && files > 0 {
		vm.Title = copy.RestoreFound(format.Count(files+items), vm.First, d.next != "")
	}
	if d.searches && pictures {
		vm.Sub = format.Dots(vm.Sub, copy.RestorePreviews)
	}
	vm.Next = d.next
	switch {
	case files > 0 && d.next != "" && files < atOnce:
		vm.Partly = copy.FilesPartly
	case files > 0:
	case d.next == "" && !d.searches:
		vm.Empty = copy.FilesEmpty
	case d.next == "":
		vm.Empty = copy.RestoreNothing
		if ask.Include != "" {
			vm.More = copy.RestoreNothingGone
		}
	case ask.stop || ask.round >= maxRounds:
		vm.Empty = copy.RestoreStopped
	default:
		// Nothing is in the list that could be lost, so the page goes on by itself.
		vm.Empty = copy.RestoreLooking
		round := strconv.Itoa(ask.round + 1)
		vm.Looking = &LookingVM{ID: "restore-looking-" + round, URL: ask.address(url.Values{fieldWas: {ask.Collection}, fieldOf: {ask.listKey()}, fieldNext: {d.next}, fieldRound: {round}})}
	}
}

// address returns the page as it is, with more fields.
func (r request) address(more url.Values) string {
	address := routes.RestoreWith(r.RestoreView)
	sep := "&"
	if !strings.Contains(address, "?") {
		sep = "?"
	}
	return address + sep + more.Encode()
}

// newHit is a line of the list.
func newHit(one hit, d restoreData, names map[string]string, now time.Time) HitVM {
	var vm HitVM
	vm.Name, vm.Value = valueOf(one, d.ask.Collection, d.home())
	vm.Checked = vm.Value != "" && slices.Contains(d.ask.values(vm.Name), vm.Value)
	whole := d.searches // the path, and not only the name
	switch {
	case one.file != nil:
		f := *one.file
		vm.ID, vm.Picture = "file-"+number(f.ID), d.pictures.of(&f)
		vm.Path, vm.Size, vm.Collection = format.Path(f.Path), format.Bytes(f.Size), names[f.Collection]
		if !whole {
			vm.Path = baseName(f.Path)
		}
		version := f.Version.N
		if vm.Value != "" {
			if v := fileOf(vm.Value).Version; v != 0 {
				version = v
			}
		}
		vm.Note = fileNote(f, version, vm.Value != "", now)
		for _, v := range f.Versions {
			if v.N == version {
				vm.Size = format.Bytes(v.Size)
			}
		}
		if entry, ok := f.Select(version, d.home()); ok {
			vm.Tapes, vm.Volume = tapesOf(entry.Tapes)
			if entry.Rest.Files > 0 {
				vm.Note = format.Dots(vm.Note, onlyDamaged(entry.Rest))
				vm.Tapes, vm.Volume = tapesOf(entry.Rest.Tapes)
			}
		}
	case one.item != nil:
		i := *one.item
		entry := i.Select(d.home())
		vm.ID = "item-" + number(i.ID)
		vm.Path, vm.Size, vm.Collection = format.Path(i.Path)+"/", sizeOf(entry.Bytes, entry.About), names[i.Collection]
		vm.Note = copy.RestoreWholeItem(countFiles(entry.Files))
		if vm.Value == "" {
			vm.Size, vm.Note = format.Bytes(i.Bytes), cannot(i.Totals, i.Tapes)
		}
		vm.Tapes, vm.Volume = tapesOf(entry.Tapes)
		vm.ofRest(entry)
	case one.folder != nil:
		f := *one.folder
		entry := f.Select(d.ask.Collection, d.home())
		vm.ID, vm.Open = "folder-"+number(f.ID), FieldPath(f.Path)
		vm.Path, vm.Size, vm.Collection = format.Path(f.Name)+"/", sizeOf(entry.Bytes, entry.About), names[d.ask.Collection]
		vm.Note = countFiles(entry.Files)
		if f.WaitingFiles+f.LaterFiles > 0 {
			vm.Note = format.Dots(vm.Note, copy.FilesNew(format.Count(f.WaitingFiles+f.LaterFiles)))
		}
		if vm.Value == "" {
			vm.Size, vm.Note = format.Bytes(f.Bytes), cannot(f.Totals, f.Tapes)
		}
		vm.Tapes, vm.Volume = tapesOf(entry.Tapes)
		vm.ofRest(entry)
	}
	if above := d.above(one, vm.Name, vm.Value); above.value != "" {
		note := copy.FoundAbove
		if slices.Contains(d.ask.values(above.name), above.value) {
			note = copy.FoundAboveTicked
		}
		vm.Value, vm.Note = "", format.Dots(vm.Note, note)
	} else if above.around != "" && vm.Value != "" && !vm.Checked {
		vm.Value, vm.Note = "", format.Dots(vm.Note, copy.RestoreWithin(format.Path(above.around)+"/"))
	}
	return vm
}

// onlyDamaged says which tapes marked as damaged have what no other one has.
func onlyDamaged(r collection.Rest) string {
	tapes := r.Damaged()
	return copy.RestoreOnlyDamaged(copy.And(tapes...), len(tapes) == 1)
}

// ofRest makes the line about a folder or an item of which only damaged tapes have something.
func (vm *HitVM) ofRest(e collection.SelectedEntry) {
	if e.Rest.Files == 0 {
		return
	}
	vm.Size, vm.Note = sizeOf(e.Rest.Bytes, e.Rest.About), format.Dots(countFiles(e.Rest.Files), onlyDamaged(e.Rest))
	vm.Tapes, vm.Volume = tapesOf(e.Rest.Tapes)
}

func (r request) values(name string) []string {
	switch name {
	case "file":
		return r.Files
	case "item":
		return r.Items
	}
	return r.Folders
}

func sizeOf(bytes int64, about bool) string {
	if about {
		return copy.RestoreAbout(format.Bytes(bytes))
	}
	return format.Bytes(bytes)
}

// cannot says why nothing of a folder can be restored.
func cannot(t catalog.Totals, on []collection.OnTapes) string {
	switch {
	case t.WaitingFiles > 0:
		return copy.RestoreNotYet
	case t.LaterFiles > 0:
		return copy.RestoreKeptForLater
	case len(on) == 0:
		return copy.RestoreNothingHere // what was in it was moved before it was written, or it is all empty
	}
	return copy.RestoreLostTapes
}

// fileNote says what is special about a file, of which version is selected.
func fileNote(f collection.File, version int64, restorable bool, now time.Time) string {
	if !restorable && f.NeverHere {
		return copy.RestoreNeverHere(format.Path(f.MovedTo))
	}
	if !restorable {
		switch f.TapeStatus {
		case catalog.Waiting, catalog.Queued:
			return copy.RestoreNotYet
		case catalog.Later:
			return copy.RestoreKeptForLater
		}
		return copy.RestoreLostTapes
	}
	nas := copy.RestoreSame
	switch f.NAS {
	case catalog.Moved:
		nas = copy.RestoreMoved(format.Path(f.MovedTo))
	case catalog.Deleted:
		nas = copy.RestoreOnlyTape
	case catalog.Left:
		nas = copy.FilesLeft
	}
	for _, v := range f.Versions {
		if v.N != version {
			continue
		}
		if v.N != f.N {
			return format.Dots(nas, copy.RestoreEarlier(number(v.N), format.Date(v.ModTime, now)))
		}
		if slices.ContainsFunc(v.Locations, func(l collection.Location) bool { return l.Readable && l.Pack != 0 }) {
			return format.Dots(nas, copy.RestorePacked(format.Bytes(v.Size)))
		}
	}
	return nas
}

// tapesOf returns the numbers of tapes, and the volume if it is only one.
func tapesOf(all []collection.OnTapes) (tapes, volume string) {
	var numbers []string
	for _, on := range all {
		numbers = append(numbers, on.Tape.ID)
	}
	if len(all) == 1 {
		volume = copy.TapesVolume(all[0].Tape.Volumes())
	}
	return strings.Join(numbers, ", "), volume
}

// selection fills in what the list does not show, and the panel.
func selection(vm *RestoreVM, d restoreData, names map[string]string, now time.Time) {
	ask := d.ask
	vm.Heading, vm.Summary = copy.RestoreNone, copy.RestoreNone
	inList := func(name, value string) bool {
		return slices.ContainsFunc(d.strip.boxes, func(b box) bool { return b.name == name && b.value == value }) || slices.ContainsFunc(vm.Hits, func(h HitVM) bool { return h.Name == name && h.Value == value })
	}
	if d.tooMany {
		vm.TooMany = copy.RestoreTooMany(strconv.Itoa(routes.MaxSelected))
		vm.Heading = countEntries(ask.selected())
		vm.Summary = vm.Heading
	}
	if d.notAll {
		vm.TooMany = copy.RestoreNotAll(strconv.Itoa(routes.MaxSelected))
	}
	entries := map[string]collection.SelectedEntry{}
	for _, e := range d.selected.Entries {
		for _, value := range valuesOf(e) {
			entries[value] = e
		}
	}
	for _, list := range []struct {
		name   string
		values []string
	}{{"file", ask.Files}, {"item", ask.Items}, {"folder", ask.Folders}, {"photos", ask.Photos}} {
		for _, value := range list.values {
			e, known := entries[list.name+"="+value]
			if inList(list.name, value) || !known && !d.tooMany {
				continue
			}
			also := HitVM{ID: "also-" + list.name + "-" + hashOf(value), Name: list.name, Value: value, Checked: true, Path: value}
			if list.name == "photos" {
				also.Path = monthsOf(selectedPhotos(value), names)
			}
			if e.Photos != nil {
				also.Size, also.Note = format.Bytes(e.Bytes), countFiles(e.Files)
				if n := len(e.Photos.Except); n > 0 && e.Files > 0 {
					also.Note += ", " + copy.RestoreExcept(format.Count(n))
				} else if e.Files == 0 {
					also.Note = copy.RestoreLostTapes
				}
			} else if known {
				also.Path = format.Path(e.Path)
				if e.File == nil {
					also.Path += "/"
				}
				also.Size, also.Note = sizeOf(e.Bytes, e.About), ""
				if e.Files == 0 && e.Rest.Files > 0 {
					also.Size, also.Note = sizeOf(e.Rest.Bytes, e.Rest.About), onlyDamaged(e.Rest)
				} else if e.Files == 0 && d.past.is() {
					also.Note = copy.RestoreNotThen
				} else if e.Files == 0 {
					also.Note = copy.RestoreLostTapes
					if e.File != nil {
						also.Note = fileNote(*e.File, e.Version, false, now)
					}
				} else if e.File != nil && e.Version != e.File.N {
					also.Note = copy.RestoreVersion(number(e.Version))
				} else if e.Only != catalog.AllOfSnapshot {
					also.Note = copy.RestorePart(format.Count(e.Files), string(e.Only), e.Files == 1)
					also.Label = also.Note + " " + copy.RestoreIn(also.Path)
				}
				if e.File != nil {
					also.Picture = d.pictures.of(e.File)
				}
				if e.InPhotos {
					also.Note = copy.RestoreInPhotos
				}
				if e.Within != "" {
					also.Note = copy.RestoreWithin(format.Path(e.Within))
				}
			}
			vm.Also = append(vm.Also, also)
		}
	}
	if len(ask.picked) > 0 {
		vm.Also = append(vm.Also, pickedHit(ask, d.selected.Entries))
	}
	if d.tooMany {
		return
	}
	s := d.selected
	if s.Unknown > 0 {
		vm.Notes = append(vm.Notes, copy.RestoreUnknown(format.Count(s.Unknown), s.Unknown == 1))
	}
	if s.Files > 0 {
		files := countFiles(s.Files)
		vm.Heading, vm.Size = copy.RestoreWhat(files), sizeOf(s.Bytes, s.About)
		vm.Summary = copy.RestoreSelected(files, vm.Size)
		if s.About {
			vm.Notes = append(vm.Notes, copy.RestoreEstimate)
		}
	} else if s.Rest.Files > 0 {
		files := countFiles(s.Rest.Files)
		vm.Heading, vm.Size = copy.RestoreWhat(files), sizeOf(s.Rest.Bytes, s.Rest.About)
		vm.Summary = format.Dots(copy.RestoreSelected(files, vm.Size), onlyDamaged(s.Rest))
		s.Tapes = s.Rest.Tapes
	}
	if d.past.is() {
		vm.AsOf = copy.RestoreAsOf(d.past.name(d.past.at.ID, now))
	} else if at, err := time.Parse(time.RFC3339, ask.AsOf); err == nil {
		vm.AsOf = copy.RestoreAsOf(at.In(now.Location()).Format("Jan 2, 2006"))
		vm.Notes = append(vm.Notes, copy.RestoreAsOfNote)
	}
	vm.Tapes, vm.TapeTitle = needed(s.Tapes, nil, nil, d.places, d.trips)
	if d.past.is() {
		vm.Tapes = nil // only the plan knows all of them
	}
	vm.Ready = s.Files+s.Rest.Files > 0
	switch len(vm.Tapes) {
	case 0:
		vm.Bar = vm.AsOf // of a snapshot
	case 1:
		vm.Bar = format.Dots(vm.Tapes[0].Tape, vm.Tapes[0].Text)
	default:
		var numbers []string
		for _, t := range vm.Tapes {
			numbers = append(numbers, t.Tape)
		}
		vm.Bar = strings.Join(numbers, ", ")
	}
	newDestination(vm, d)
	if !vm.Ready {
		return
	}
	if s.Files > 0 { // otherwise the plan has the button, because it asks first
		vm.Queue = ui.Action{Label: copy.RestoreButton, URL: routes.QueueJob(), Target: "#" + restoreID, Kind: ui.BtnPrimary, Size: ui.Size44}
	}
	if s.Files > 0 && d.past.is() {
		vm.Queue.Label = copy.RestoreButtonAsOf(d.past.name(d.past.at.ID, now))
	}
	if !ask.noFolder() {
		vm.Plan, vm.PlanID = &ui.LazyProps{ID: ask.planID(), URL: ask.plan()}, ask.planID()+"-place"
	}
}

// searchKind makes Search the main button of the page until "Restore · add to queue" is there,
// which is the next thing to do then. Somebody who may not restore never gets that button.
func searchKind(ctx context.Context, vm RestoreVM) ui.BtnKind {
	if vm.Queue.URL != "" && ui.May(ctx, strings.ToUpper(cmp.Or(vm.Queue.Method, "POST")), vm.Queue.URL) {
		return ui.BtnOutline
	}
	return ui.BtnPrimary
}

// needed are the tapes of a restore, in the order in which it asks for them. inside are the
// numbers of those in a drive, and never of those that no drive here can read.
func needed(tapes []collection.OnTapes, inside, never []string, places []library.Place, trips []library.Trip) (all []NeededVM, title string) {
	for _, on := range tapes {
		at := Where(on.Tape, places, trips)
		if slices.Contains(inside, on.Tape.ID) {
			at = copy.RestoreInDrive
		}
		if slices.Contains(never, on.Tape.ID) {
			at = copy.RestoreCannotRead
		}
		if on.Tape.Condition == library.Damaged {
			at = format.Dots(at, copy.RestoreDamagedMark)
		}
		all = append(all, NeededVM{Tape: on.Tape.ID, Text: format.Dots(on.Tape.Name, at), Size: format.Bytes(on.Bytes)})
	}
	if len(all) > 1 {
		return all, copy.RestoreTapes
	}
	return all, copy.RestoreTape
}

func newDestination(vm *RestoreVM, d restoreData) {
	to, root, own := d.ask.To, d.folders.Original, d.folders.Own+"/"
	if d.ask.job().AsOf != nil {
		own = copy.RestoreOwnSnapshot(path.Dir(d.folders.Own) + "/") // the plan says which one
	}
	vm.Other, vm.OtherPath = d.ask.Other, copy.RestoreOtherPath(root)
	vm.To = []DestinationVM{
		{ChoiceProps: ui.ChoiceProps{Radio: true, Card: true, Name: "to", Value: "", Title: own, Note: copy.RestoreOwnNote, Checked: to == ""}},
		{ChoiceProps: ui.ChoiceProps{Radio: true, Card: true, Name: "to", Value: root, Title: copy.RestoreOriginal, Checked: to == root}, Conflict: true},
		{ChoiceProps: ui.ChoiceProps{Radio: true, Card: true, Name: "to", Value: otherFolder, Title: copy.RestoreOther(root), Checked: to == otherFolder}, Conflict: true},
	}
}

func newPlan(d planData, now time.Time) RestorePlanVM {
	vm := RestorePlanVM{ID: d.ask.planID(), Refused: d.refused}
	if d.plan == nil {
		vm.Tapes, vm.TapeTitle = needed(d.selected, nil, nil, d.places, d.trips)
		return vm
	}
	p := d.plan
	vm.Tapes, vm.TapeTitle = needed(p.Tapes, p.InDrive, p.CannotRead, d.places, d.trips)
	if p.AsOf != nil {
		vm.Exact = copy.RestoreExact(countFiles(p.Files), sizeOf(p.Bytes, p.About), format.DateTime(*p.AsOf, now))
		if p.LeftOut > 0 {
			vm.LeftOut = copy.RestoreLeftOut(format.Count(p.LeftOut), p.LeftOut == 1)
			for _, name := range p.LeftOutFiles {
				vm.LeftOutFiles = append(vm.LeftOutFiles, format.Path(name))
			}
			if n := len(p.LeftOutFiles); p.LeftOut > int64(n) {
				vm.LeftOutTitle = copy.RestoreLeftOutFirst(format.Count(n))
			}
		}
		n := p.OnNoTape
		if !d.damaged {
			n -= p.Rest.Files // the question is about these
		}
		if n > 0 {
			vm.Missing = copy.RestoreOnNoTape(format.Count(n), n == 1)
		}
	} else if n := p.Missing - p.MissingRest; n > 0 {
		vm.Missing = copy.RestoreMissing(format.Count(n), n == 1)
	}
	if p.Free != nil {
		vm.Free = copy.RestoreFree(format.Bytes(*p.Free), format.Path(p.To))
	}
	if p.Unreadable() {
		vm.Never = copy.RestoreNever(copy.And(p.CannotRead...), len(p.CannotRead) == 1)
		return vm
	}
	if p.Rest.Files > 0 {
		vm.Damaged = newDamaged(p, d.damaged)
	}
	if len(p.CannotRead) > 0 {
		vm.CannotRead = copy.RestoreOnlyThere(copy.And(p.CannotRead...), len(p.CannotRead) == 1)
	}
	if len(p.Tapes) > 0 {
		vm.When = copy.RestoreWhen(copy.And(bring(p)...), format.About(p.Takes))
	}
	return vm
}

// newDamaged asks about what only damaged tapes have. only means that nothing else is selected.
func newDamaged(p *restoring.Plan, only bool) *DamagedVM {
	files, tapes, one := countFiles(p.Rest.Files), copy.And(p.Rest.Damaged()...), len(p.Rest.Damaged()) == 1
	if p.Rest.About {
		files = copy.RestoreAbout(files)
	}
	vm := &DamagedVM{Title: copy.RestoreDamagedTitle(files, tapes, p.Rest.Files == 1, one), Means: copy.RestoreDamagedMeans, Queue: ui.Action{
		Label: copy.RestoreDamagedToo(tapes), URL: routes.QueueJob(), Name: fieldDamaged, Value: "true", Target: "#" + restoreID, Confirm: copy.RestoreDamagedAsk(tapes, one), Size: ui.Size44,
	}}
	var noEnd []string
	for _, on := range p.Rest.Tapes {
		if on.Tape.NoEndAt != nil && on.Tape.Condition == library.Damaged {
			noEnd = append(noEnd, on.Tape.ID)
		}
	}
	if len(noEnd) > 0 {
		vm.Means = copy.RestoreNoEnd(copy.And(noEnd...), len(noEnd) == 1) + " " + vm.Means
	}
	if only {
		vm.Queue.Label, vm.Queue.Kind = copy.RestoreDamagedOnly(tapes), ui.BtnPrimary
	}
	return vm
}

// bring returns the tapes that somebody has to insert, in the order of the job.
func bring(p *restoring.Plan) (tapes []string) {
	for _, on := range p.Tapes {
		if !slices.Contains(p.InDrive, on.Tape.ID) && !slices.Contains(p.CannotRead, on.Tape.ID) {
			tapes = append(tapes, on.Tape.ID)
		}
	}
	return tapes
}

// valuesOf are the fields that select an entry. The current version of a file has two.
func valuesOf(e collection.SelectedEntry) []string {
	switch {
	case e.File != nil:
		all := []string{"file=" + number(e.File.ID) + ":" + number(e.Version)}
		if e.Version == e.File.N {
			all = append(all, "file="+number(e.File.ID))
		}
		return all
	case e.Item != nil:
		return []string{"item=" + number(e.Item.ID)}
	case e.Photos != nil:
		return []string{"photos=" + photosField(*e.Photos)}
	}
	return []string{"folder=" + folderValue(collection.SelectedFolder{Collection: e.Collection, Path: e.Path, Only: e.Only})}
}

func countEntries(n int) string { return format.CountOf(n, "entry", "entries") }

func hashOf(value string) string {
	h := fnv.New64a()
	fmt.Fprint(h, value)
	return strconv.FormatUint(h.Sum64(), 36)
}

// brokenAtFolders is a path that is broken behind a folder where it is too long for one line, and
// inside of a name only if the name alone is too long. It is no template, because that would put
// spaces between the parts, and somebody who copies the path would have them too.
func brokenAtFolders(file string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		var all strings.Builder
		for i, part := range strings.SplitAfter(file, "/") {
			if i > 1 && part != "" { // never behind the first slash alone
				all.WriteString("<wbr>")
			}
			all.WriteString(templ.EscapeString(part))
		}
		_, err := io.WriteString(w, all.String())
		return err
	})
}
