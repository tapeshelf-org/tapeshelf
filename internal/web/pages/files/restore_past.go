package files

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
)

// This file is the page Find and restore for a collection of snapshots, when it shows how the
// folders were. Everything that somebody selects there comes back from that snapshot. So there is
// only one time for the list, the selection and the restore: the one in request.AsOf.

// flatAtOnce is how many files of a part of a snapshot the page shows at once, with those of all
// folders together, so that nobody has to look for them.
const flatAtOnce = 200

// pastData is the snapshot that the page shows.
type pastData struct {
	all    []catalog.Snapshot // of the collection, the newest first
	at     *catalog.Snapshot  // nil for now
	before *catalog.Snapshot
	next   *catalog.Snapshot
	ask    request
	page   collection.PastPage // of the list
}

func (p pastData) is() bool { return p.at != nil }

func (p pastData) only() catalog.Only { return catalog.Only(p.ask.Only) }

// name is the day of a snapshot, and the time if there are others of the same day.
func (p pastData) name(id int64, now time.Time) string {
	times := map[int64]time.Time{}
	for _, s := range p.all {
		times[s.ID] = s.TakenAt
	}
	return format.Moments(times, now)[id]
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// findSnapshot looks up the snapshots of the collection, and which of them the request is about.
func (h *RestoreHandler) findSnapshot(ctx context.Context, d *restoreData) (err error) {
	ask := &d.ask
	if ask.AsOf != "" && ask.Collection == "" && len(ask.Folders) > 0 {
		ask.Collection = selectedFolder(ask.Folders[0]).Collection
	}
	if c, ok := find(d.collections, ask.Collection); !ok || c.Kind != collection.Snapshot {
		return nil
	}
	if d.past.all, err = h.app.SnapshotList(ctx, ask.Collection); err != nil || ask.AsOf == "" {
		return err
	}
	at, err := time.Parse(time.RFC3339, ask.AsOf)
	if err != nil {
		d.note = copy.RestoreNoDate(format.Path(ask.AsOf))
		ask.AsOf, ask.Only = "", ""
		return nil
	}
	i := app.SnapshotFor(d.past.all, at)
	if i < 0 {
		return nil // the plan says why nothing can come back
	}
	d.past.at = &d.past.all[i]
	if i > 0 {
		d.past.next = &d.past.all[i-1]
	}
	if i+1 < len(d.past.all) {
		d.past.before = &d.past.all[i+1]
	}
	if !d.past.at.TakenAt.Equal(at) {
		d.note = copy.RestoreNearest(format.DateTime(at, h.now()))
	}
	// From here on it is exactly this one, also if another one is taken while the page is open.
	ask.AsOf = stamp(d.past.at.TakenAt)
	ask.Tape = ""
	if ask.turns && ask.onlyThere(d.past) {
		ask.Only = ""
	}
	for i, value := range ask.Files {
		ask.Files[i], _, _ = strings.Cut(value, ":") // there is only the version of then
	}
	ask.unique()
	d.past.ask = *ask
	return nil
}

// onlyThere says whether the part of the list is one that this snapshot cannot have.
func (r request) onlyThere(p pastData) bool {
	only := catalog.Only(r.Only)
	return only.ByNext() && p.next == nil || p.before == nil && (only == catalog.OnlyNew || only == catalog.OnlyChanged)
}

// findPast fills in the list as it was.
func (h *RestoreHandler) findPast(ctx context.Context, d *restoreData) error {
	ask := &d.ask
	d.searches, d.browses = ask.Text != "", ask.Text == ""
	if d.past.only().ByNext() && d.past.next == nil {
		return fault.New(fault.BadRequest, copy.RestoreNoNext)
	}
	for {
		filter := collection.PastFilter{AsOf: d.past.at.TakenAt, Only: d.past.only(), Folder: ask.Path, Text: ask.Text, AtOnce: flatAtOnce}
		found, err := fromCursor(ask, func(page paging.Request) (paging.Page[collection.PastEntry], error) {
			var err error
			d.past.page, err = h.app.PastFiles(ctx, ask.Collection, filter, page)
			return d.past.page.Page, err
		}, func() bool { return false })
		if err != nil {
			return err
		}
		// A link begins where there is something to choose from.
		if ask.opens && ask.Path == "" && d.browses && found.Next == "" && len(found.Items) == 1 && found.Items[0].Folder != nil {
			ask.Path = found.Items[0].Folder.Path
			continue
		}
		d.next = found.Next
		for i := range found.Items {
			d.hits = append(d.hits, hit{past: &found.Items[i]})
		}
		d.past.ask = *ask
		return nil
	}
}

// valueOf is the value that selects what the list shows of a folder.
func (p pastData) valueOf(folder string) string {
	return folderValue(collection.SelectedFolder{Collection: p.ask.Collection, Path: cleaned(asked(folder)), Only: p.only()})
}

// checkbox returns the name and the value for an entry. The value is empty if it cannot come back.
func (p pastData) checkbox(e collection.PastEntry) (name, value string) {
	switch {
	case e.Folder != nil && e.Folder.Files > 0 && p.only() != catalog.OnlyLeftOut:
		return "folder", p.valueOf(e.Folder.Path)
	case e.File != nil && !e.File.LeftOut && onSomeTape(e.File.File):
		return "file", number(e.File.ID)
	}
	return "", ""
}

// onSomeTape says whether the plan would find a tape for a file of a snapshot.
func onSomeTape(f collection.File) bool {
	return slices.ContainsFunc(f.Versions, func(v collection.FileVersion) bool {
		return v.Restorable() || v.InRest() || slices.ContainsFunc(v.Locations, func(l collection.Location) bool { return l.Tape.Condition == library.OK && l.Size >= v.Size })
	})
}

// covers returns the folder that is selected and has a path in it, or "".
func (p pastData) covers(at string, self string, all []string) string {
	for _, value := range all {
		one := selectedFolder(value)
		if value != self && one.Collection == p.ask.Collection && (one.Only == p.only() || one.Only == catalog.AllOfSnapshot) && (at == one.Path || below(at, one.Path)) {
			return one.Path
		}
	}
	return ""
}

// PastVM says of which time the list is.
type PastVM struct {
	Title, Text string
}

// snapshotFields fills in the choice of a snapshot and of a part of it.
func snapshotFields(vm *RestoreVM, d restoreData, now time.Time) {
	ask, p := d.ask, d.past
	hide := func(name, value string) {
		if value != "" {
			vm.Hidden = append(vm.Hidden, OptionVM{Value: name, Label: value})
		}
	}
	if ask.drops {
		vm.Note = strings.TrimSpace(vm.Note + " " + copy.RestoreDropped)
	}
	if !p.is() {
		hide("as_of", ask.AsOf)
		if len(p.all) == 0 || ask.AsOf != "" {
			return
		}
	}
	if p.is() {
		hide("include", ask.Include) // for later
	}
	vm.AsOfs = []OptionVM{{"", copy.RestoreLastVersions, !p.is()}}
	for _, s := range p.all {
		vm.AsOfs = append(vm.AsOfs, OptionVM{stamp(s.TakenAt), p.name(s.ID, now), p.is() && s.ID == p.at.ID})
	}
	if !p.is() {
		return
	}
	here := p.name(p.at.ID, now)
	vm.Past = &PastVM{Title: copy.RestorePast(p.page.Snapshot.Name, here), Text: copy.RestorePastText}
	if c, ok := find(d.collections, ask.Collection); ok {
		vm.Past.Title = copy.RestorePast(c.Name, here)
	}
	part := func(only catalog.Only, text string, count int64) {
		if chosen := p.only() == only; chosen || count > 0 {
			vm.Only = append(vm.Only, OptionVM{string(only), text + " · " + format.Count(count), chosen})
		}
	}
	part(catalog.AllOfSnapshot, copy.RestoreOnlyAll, p.at.Files)
	if p.before != nil {
		since := p.name(p.before.ID, now)
		part(catalog.OnlyNew, copy.RestoreOnlyNew(since), p.at.New)
		part(catalog.OnlyChanged, copy.RestoreOnlyChanged(since), p.at.Changed)
	}
	if p.next != nil {
		by := p.name(p.next.ID, now)
		part(catalog.OnlyDeleted, copy.RestoreOnlyDeleted(by), p.next.Deleted)
		part(catalog.OnlyReplaced, copy.RestoreOnlyReplaced(by), p.next.Changed)
	}
	part(catalog.OnlyLeftOut, copy.RestoreOnlyLeftOut, p.at.LeftOut)
}

// pastHits fills in the list of a snapshot.
func pastHits(vm *RestoreVM, d restoreData, now time.Time) {
	p, page := d.past, d.past.page
	day := func(s *catalog.Snapshot) string {
		if s == nil {
			return ""
		}
		return p.name(s.ID, now)
	}
	if d.browses {
		vm.Title, vm.Sub = copy.RestoreTitleOf(string(p.only()), format.Count(page.Here.Files), page.Here.Files == 1, day(p.before), day(p.at), day(p.next))
	}
	folder := ""
	for _, one := range d.hits {
		e := *one.past
		if e.File != nil && page.Flat && !d.searches {
			if in := path.Dir(e.File.Path); in != folder {
				folder = in
				vm.Hits = append(vm.Hits, d.headOf(in, page.Here.Path))
			}
		}
		hit := d.pastHit(e, folder != "", now)
		vm.Hits = append(vm.Hits, hit)
		if d.searches && hit.Value != "" && !hit.Covered {
			vm.SelectAll = copy.RestoreSelectShown
		}
	}
	if d.browses {
		// All of the folder is one entry, however many files that is.
		value := p.valueOf(page.Here.Path)
		if page.Here.Files > 0 && p.only() != catalog.OnlyLeftOut && !slices.Contains(d.ask.Folders, value) && p.covers(page.Here.Path, value, d.ask.Folders) == "" {
			vm.SelectAll = copy.RestoreSelectAll(format.Count(page.Here.Files), page.Here.Files == 1)
		}
	}
}

// headOf is the line of a folder above its files. It is about everything in it, as the checkbox of
// a folder always is, so also about the files of a folder in it that has a line of its own.
func (d restoreData) headOf(folder, here string) HitVM {
	var sum collection.PastFolder
	sum.Path = folder
	for _, one := range d.hits {
		if f := one.past.File; f != nil && below(f.Path, folder) {
			sum.Files++
			sum.Bytes += f.Size
		}
	}
	if d.past.only() == catalog.OnlyLeftOut {
		sum.Bytes = 0
	}
	vm := d.pastHit(collection.PastEntry{Folder: &sum}, false, time.Time{})
	vm.Line = "restore-head"
	if folder == here {
		vm.Open = ""
	}
	vm.Path = format.Path(strings.TrimPrefix(strings.TrimPrefix(folder, strings.TrimSuffix(here, "/")), "/")) + "/"
	if folder == here {
		vm.Path = baseName(folder) + "/"
	}
	return vm
}

func (d restoreData) pastHit(e collection.PastEntry, inside bool, now time.Time) HitVM {
	p := d.past
	var vm HitVM
	vm.Name, vm.Value = p.checkbox(e)
	vm.Checked = vm.Value != "" && slices.Contains(d.ask.values(vm.Name), vm.Value)
	if e.Folder != nil {
		f := *e.Folder
		vm.ID, vm.Open = "folder-"+hashOf(f.Path), FieldPath(f.Path)
		vm.Path, vm.Note = baseName(f.Path)+"/", copy.RestorePart(format.Count(f.Files), string(p.only()), f.Files == 1)
		if p.only() != catalog.OnlyLeftOut {
			vm.Size = format.Bytes(f.Bytes)
			vm.Label = vm.Note + " " + copy.RestoreIn(format.Path(f.Path)+"/")
		}
		if f.LeftOut > 0 && p.only() == catalog.AllOfSnapshot {
			vm.Note += copy.SnapshotsLeftOut(format.Count(f.LeftOut))
		}
	} else {
		f := *e.File
		vm.ID = "file-" + number(f.ID)
		if inside {
			vm.Line = "restore-inside"
		}
		vm.Path = baseName(f.Path)
		if d.searches {
			vm.Path = format.Path(f.Path)
		}
		vm.Note = pastNote(f, p.only(), vm.Value != "")
		if !f.LeftOut {
			vm.Size = format.Bytes(f.Size)
			if entry, ok := f.Select(0, d.home()); ok {
				vm.Tapes, vm.Volume = tapesOf(entry.Tapes)
				if entry.Rest.Files > 0 {
					vm.Tapes, vm.Volume = tapesOf(entry.Rest.Tapes)
					vm.Note = format.Dots(vm.Note, onlyDamaged(entry.Rest))
				}
			}
		}
		e.Folder = &collection.PastFolder{Path: f.Path}
	}
	if within := p.covers(e.Folder.Path, vm.Value, d.ask.Folders); within != "" && vm.Value != "" {
		vm.Checked, vm.Covered = true, true
		vm.Note = format.Dots(vm.Note, copy.RestoreWithin(format.Path(within)))
	}
	return vm
}

// pastNote says why a file cannot come back, or how it is now if the list does not say so.
func pastNote(f collection.PastFile, only catalog.Only, restorable bool) string {
	switch {
	case f.LeftOut:
		return copy.RestoreWasLeftOut
	case !restorable:
		return copy.RestoreLostTapes
	case f.Now.NAS == catalog.Moved:
		return copy.RestoreMoved(format.Path(f.Now.MovedTo))
	case f.Now.NAS == catalog.Left:
		return copy.FilesLeft
	case f.Now.NAS == catalog.Deleted && only == catalog.OnlyDeleted:
		return ""
	case f.Now.NAS == catalog.Deleted:
		return copy.RestoreOnlyTape
	case f.Same() && (only == catalog.OnlyDeleted || only == catalog.OnlyReplaced):
		return copy.RestoreSameAgain
	case f.Same():
		return ""
	case only == catalog.OnlyDeleted:
		return copy.RestoreOtherNow
	case only == catalog.OnlyReplaced:
		return ""
	}
	return copy.RestoreChangedSince
}
