package collections

import (
	"cmp"
	"maps"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// The fields that only the settings of a collection have.
const (
	fieldLabelName  = "label_name"
	fieldCopyPlaces = "copy_places" // once for copy 2, and once for copy 3

	fieldCollection = "collection" // in the address of Preview, for one that exists
	fieldVersion    = "version"
	fieldState      = "state"
	// wasPrefix begins the name of a hidden field with the value that another one had when
	// the page was loaded. So Save can tell what the user has changed from what somebody
	// else has changed in the meantime.
	wasPrefix = "was."
)

// SettingsPageVM is the page. Its fragments load themselves.
type SettingsPageVM struct {
	Shell                     layout.ShellVM
	Head, Folders, Form, Side templ.Component
}

// HeadVM is the top of the page. Save belongs to the form below it.
type HeadVM struct {
	ID, Name, FormID, SaveURL, CancelURL string
}

func newHead(c collection.Collection) HeadVM {
	return HeadVM{
		ID: sse.ID(headID, c.ID), Name: c.Name, FormID: sse.ID(settingsID, c.ID),
		SaveURL: routes.Collection(c.ID), CancelURL: routes.Collections(),
	}
}

// FolderListVM has the folders of the collection, and those that could be added.
type FolderListVM struct {
	ID, URL string
	Folders []OwnFolderVM
	Others  []ui.Action
	// OtherID is another one for each number of folders, so that the field is empty again
	// after its folder was added.
	OtherID string
	Add     ui.Action
}

type OwnFolderVM struct {
	ID, Path, Note string
	Remove         ui.Action
}

// shownOthers is how many folders without a collection the page suggests.
const shownOthers = 8

func newFolderList(c collection.Collection, unassigned []collection.UnassignedFolder) FolderListVM {
	vm := FolderListVM{ID: sse.ID(foldersID, c.ID), URL: routes.CollectionFolders(c.ID)}
	target := "#" + vm.ID
	vm.OtherID = vm.ID + "-other-" + strconv.Itoa(len(c.Folders))
	vm.Add = ui.Action{Label: copy.CollectionNewOtherAdd, URL: vm.URL, Target: target}
	vm.Folders = ownFolders(c, vm.ID, target)
	for _, f := range unassigned {
		if len(vm.Others) == shownOthers {
			break
		}
		vm.Others = append(vm.Others, ui.Action{
			Label: copy.CollectionFoldersAdd(f.Path), URL: vm.URL, Name: fieldFolder, Value: f.Path, Target: target, Kind: ui.BtnDashed, Size: ui.Size32,
		})
	}
	return vm
}

// ownFolders are the folders that a collection has. idPrefix begins the ids, and target is
// the fragment that changes when one is removed.
func ownFolders(c collection.Collection, idPrefix, target string) []OwnFolderVM {
	var all []OwnFolderVM
	for _, f := range c.Folders {
		row := OwnFolderVM{
			ID: idPrefix + "-" + strconv.FormatInt(f.ID, 10), Path: format.Path(f.Path), Note: copy.CollectionNewUnscanned,
			Remove: ui.Action{
				Label: copy.CollectionFoldersRemove, Of: format.Path(f.Path), Glyph: "×", Kind: ui.BtnBare, Method: "DELETE",
				URL: routes.CollectionFolder(c.ID, f.ID), Target: target, Confirm: copy.CollectionFoldersRemoveAsk(format.Path(f.Path), c.Name),
			},
		}
		if f.Size != nil {
			row.Note = format.Bytes(*f.Size)
		}
		if !f.IncludeSubfolders {
			row.Note += " · " + copy.CollectionFoldersOnlyTop
		}
		all = append(all, row)
	}
	return all
}

// SettingsVM is the form.
type SettingsVM struct {
	ID, SaveURL, Version string
	Was                  []ValueVM // see wasPrefix
	Saved, Clash         string
	Wrong                *ui.Link // to the field with the error

	Fields    FieldsVM
	LabelName FieldVM
	Kinds     []KindVM // to choose from, or none
	Kind      ValueVM  // the one that cannot change; Label is its name
	KindTone  ui.Tone
	KindNote  string
	// Archive, Snapshot and Photos say which fields there are. While the kind can change,
	// all are, and app.css shows those of the chosen one.
	Archive, Snapshot, Photos bool

	Counts    ui.LazyProps
	Waiting   string
	NewItems  *FieldVM // nil for a collection of snapshots
	ItemsNote string
	ChooseURL string

	CopiesAt string // where the tapes are
	CopyWork string // what the second copy means for volumes that are full
	// SuggestTwo is above the notes, and only for the kinds that get it. CopyFewer is the note for
	// more than one copy. Between them is how a copy is made, which depends on the kind that is
	// chosen.
	SuggestTwo *SuggestVM
	CopyFewer  string
	Places     []FieldVM

	Exporter            ExporterVM // not for a collection of snapshots
	NextLabel, NextTape string
}

// ValueVM is a hidden field, or a fact with a name.
type ValueVM struct{ Name, Value, Label string }

// valuesOfCollection returns all fields of the form as they are stored.
func valuesOfCollection(k known) url.Values {
	c := k.collection
	v := valuesOf(c.Settings)
	if !c.HasTape() {
		for field, value := range defaults() {
			if !v.Has(field) {
				v[field] = value
			}
		}
	}
	v.Set(fieldKind, string(c.Kind))
	v.Set(fieldName, c.Name)
	v.Set(fieldLabelName, c.LabelName)
	v.Set(fieldColour, string(c.Colour))
	v.Set(fieldCopies, strconv.Itoa(c.Copies))
	v[fieldCopyPlaces] = c.CopyPlaces
	exporterValues(v, c)
	if k.choice == nil {
		v.Del(fieldNew) // a default, which the page does not show
	}
	return v
}

// valueOf returns a field as one text that can be compared.
func valueOf(v url.Values, field string) string {
	if field == fieldCopyPlaces {
		return strings.TrimRight(strings.Join(v[field], ","), ",")
	}
	value, _ := last(v, field)
	return value
}

// settingFields are the fields that Save stores, with their labels, in their order.
func settingFields() []ui.Link {
	return []ui.Link{
		{Href: fieldName, Label: copy.CollectionFieldName},
		{Href: fieldKind, Label: copy.CollectionFieldKind},
		{Href: fieldDepth, Label: copy.CollectionSettingsItems},
		{Href: fieldPack, Label: copy.CollectionFieldPack},
		{Href: fieldPackMax, Label: copy.CollectionFieldPackMax},
		{Href: fieldNew, Label: copy.CollectionSettingsNewItems},
		{Href: fieldStart, Label: copy.CollectionFieldStart},
		{Href: fieldOpen, Label: copy.CollectionFieldKeepOpen},
		{Href: fieldFill, Label: copy.CollectionFieldFill},
		{Href: fieldEvery, Label: copy.CollectionFieldEvery},
		{Href: fieldMode, Label: copy.CollectionFieldMode},
		{Href: fieldCommand, Label: copy.CollectionFieldCommand},
		{Href: fieldCopies, Label: copy.CollectionFieldCopies},
		{Href: fieldCopyPlaces, Label: copy.CollectionSettingsPlaces},
		{Href: fieldPreview, Label: copy.CollectionFieldPreview},
		{Href: fieldKeep, Label: copy.CollectionFieldKeep},
		{Href: fieldGPS, Label: copy.CollectionFieldGPS},
		{Href: fieldAddress, Label: copy.Exporter},
		{Href: fieldMinutes, Label: copy.ExporterWait},
		{Href: fieldLabelName, Label: copy.CollectionSettingsLabelName},
		{Href: fieldColour, Label: copy.CollectionFieldColour},
	}
}

// changedSince returns the labels of the fields that somebody else has changed since the
// form was loaded. What the form does not say counts as changed.
func changedSince(typed url.Values, k known) []string {
	now := valuesOfCollection(k)
	var changed []string
	for _, f := range settingFields() {
		if !typed.Has(f.Href) || !now.Has(f.Href) {
			continue
		}
		if !typed.Has(wasPrefix+f.Href) || typed.Get(wasPrefix+f.Href) != valueOf(now, f.Href) {
			changed = append(changed, f.Label)
		}
	}
	return changed
}

// merge returns what is stored now with everything that the user has changed in the form.
func merge(typed url.Values, k known) url.Values {
	v := valuesOfCollection(k)
	for _, f := range settingFields() {
		if typed.Has(f.Href) && valueOf(typed, f.Href) != typed.Get(wasPrefix+f.Href) {
			v[f.Href] = typed[f.Href]
		}
	}
	return v
}

// changedByBoth returns the labels of the fields that the user and somebody else have
// changed, each to another value. Another kind has other settings, so it is among them even
// if the user has changed only one of those.
func changedByBoth(typed url.Values, k known) []string {
	now := valuesOfCollection(k)
	var both []string
	if was := typed.Get(wasPrefix + fieldKind); was != "" && was != now.Get(fieldKind) && typed.Get(fieldKind) == was {
		both = append(both, copy.CollectionFieldKind)
	}
	for _, f := range settingFields() {
		was, mine, theirs := typed.Get(wasPrefix+f.Href), valueOf(typed, f.Href), valueOf(now, f.Href)
		if typed.Has(f.Href) && typed.Has(wasPrefix+f.Href) && now.Has(f.Href) && mine != was && theirs != was && mine != theirs {
			both = append(both, f.Label)
		}
	}
	return both
}

// lostName returns the name that the user has typed if somebody else has changed it too, or
// "". It is the only field of such a form that takes some work to fill in again.
func lostName(typed url.Values, k known) string {
	if slices.Contains(changedByBoth(typed, k), copy.CollectionFieldName) {
		return typed.Get(fieldName)
	}
	return ""
}

// onlySent leaves out the fields that the form does not have.
func onlySent(v, typed url.Values) url.Values {
	maps.DeleteFunc(v, func(field string, _ []string) bool { return !typed.Has(field) })
	return v
}

// settingsChanges reads the form.
func settingsChanges(v url.Values) collection.Changes {
	kind := kindOf(v)
	set := changes(v, kind)
	set.LabelName = text[string](v, fieldLabelName)
	if kind != "" {
		set.Kind = &kind
	}
	if places, ok := v[fieldCopyPlaces]; ok {
		set.CopyPlaces = &places
	}
	if kind != collection.Snapshot {
		set.Exporter = exporterChanges(v)
	}
	return set
}

// newSettings builds the form from what is stored and from what somebody has typed, which
// is nil if nothing was.
func newSettings(k known, typed url.Values, wrong problem) SettingsVM {
	c := k.collection
	stored := valuesOfCollection(k)
	v := merge(typed, k)
	id := sse.ID(settingsID, c.ID)
	used := map[string][]string{}
	for _, other := range k.all {
		if other.ID != c.ID {
			used[string(other.Colour)] = append(used[string(other.Colour)], other.Name)
		}
	}
	vm := SettingsVM{
		ID: id, SaveURL: routes.Collection(c.ID), Version: strconv.FormatInt(c.Version, 10),
		Fields: newFields(id, v, used, wrong), ChooseURL: routes.CollectionItems(c.ID),
		Counts:  ui.LazyProps{ID: sse.ID(countsID, c.ID), URL: routes.Fragment(sse.ID(countsID, c.ID))},
		Waiting: copy.CollectionSettingsWaiting(format.Bytes(c.Statistics.WaitingBytes)),
	}
	for _, f := range settingFields() {
		if stored.Has(f.Href) {
			vm.Was = append(vm.Was, ValueVM{Name: wasPrefix + f.Href, Value: valueOf(stored, f.Href)})
		}
	}
	vm.Fields.Colours = vm.Fields.Colours[1:] // it has a colour, so there is none to choose for it
	vm.Fields.inSentences(c, wrong)
	vm.LabelName = FieldVM{
		ID: id + "-label", Name: fieldLabelName, Label: copy.CollectionSettingsLabelName,
		Value: valueOf(v, fieldLabelName), Error: wrong.in(fieldLabelName, copy.CollectionSettingsLabelName),
	}
	vm.kind(c, kindOf(v))
	vm.choice(k, v, wrong)
	vm.copies(k, v, wrong)
	vm.next(c)
	vm.Exporter = newExporter(id, v, k.summary, wrong, k.now)
	if wrong.field != "" {
		vm.Wrong = vm.linkTo(wrong)
	}
	return vm
}

// inSentences gives the fields the labels that this page has around them.
func (f *FieldsVM) inSentences(c collection.Collection, wrong problem) {
	f.Depth.Label, f.Depth.Hint, f.Depth.Error = copy.CollectionSettingsItems, "", wrong.in(fieldDepth, copy.CollectionSettingsItems)
	base := "…"
	switch {
	case len(c.Folders) > 1:
		base = copy.CollectionSettingsEach
	case len(c.Folders) == 1:
		base = path.Base(c.Folders[0].Path)
	}
	for i, o := range f.Depth.Options {
		levels, _ := strconv.Atoi(o.Value)
		example := base + strings.Repeat("/"+copy.CollectionSettingsFolder, max(levels-1, 0)) + "/" + copy.CollectionSettingsItem
		f.Depth.Options[i].Label = copy.CollectionSettingsLevels(o.Label, example)
	}
	f.Pack.Label, f.Pack.Hint = copy.CollectionSettingsPack, ""
	f.PackMax.Label = copy.CollectionSettingsPackMax
	f.Start.Label = copy.CollectionSettingsStart
	f.KeepOpen.Label = copy.CollectionSettingsKeepOpen
	f.Fill.Label, f.Fill.Hint = copy.CollectionSettingsGaps, ""
	f.Copies.Hint = ""
}

func (vm *SettingsVM) kind(c collection.Collection, chosen collection.Kind) {
	if !c.HasTape() {
		vm.Kinds, vm.KindNote = newKinds(chosen), copy.CollectionSettingsKindOpen
		vm.Archive, vm.Snapshot, vm.Photos = true, true, true
		return
	}
	name := string(c.Kind)
	vm.Kind, vm.KindTone = ValueVM{fieldKind, name, copy.CollectionKind(name)}, kindTone(c.Kind)
	vm.KindNote = copy.CollectionSettingsFor(name)
	vm.Archive, vm.Snapshot, vm.Photos = c.Kind != collection.Snapshot, c.Kind == collection.Snapshot, c.Kind == collection.Photos
}

// choice fills in what the page says about items that are kept for later.
func (vm *SettingsVM) choice(k known, v url.Values, wrong problem) {
	if k.choice == nil {
		return
	}
	f := FieldVM{ID: vm.ID + "-new-items", Name: fieldNew, Label: copy.CollectionSettingsNewItems, Value: valueOf(v, fieldNew), Error: wrong.in(fieldNew, copy.CollectionSettingsNewItems)}
	for _, o := range []OptionVM{{Value: collection.ItemsNow, Label: copy.CollectionSettingsNewNow}, {Value: collection.ItemsLater, Label: copy.CollectionSettingsNewLater}} {
		o.Selected = o.Value == f.Value
		f.Options = append(f.Options, o)
	}
	vm.NewItems = &f
	waiting := format.Count(k.choice.Waiting)
	switch {
	case k.choice.Later > 0:
		if k.choice.Waiting == 0 {
			waiting = ""
		}
		vm.ItemsNote = copy.CollectionSettingsLater(waiting, format.Count(k.choice.Later), format.Bytes(k.choice.LaterBytes))
	case k.choice.Waiting > 0:
		vm.ItemsNote = copy.CollectionSettingsTicked(waiting, k.choice.Waiting == 1)
	default:
		vm.ItemsNote = copy.CollectionSettingsNoneWaits()
	}
}

// shownVolumeNames is how many volumes a sentence names.
const shownVolumeNames = 4

// copies says where the tapes are, where another copy belongs, and what work a second one
// makes.
func (vm *SettingsVM) copies(k known, v url.Values, wrong problem) {
	c := k.collection
	var at, missing []string
	var bytes int64
	for _, volume := range c.Volumes {
		written := volume.OlderSets
		for _, one := range volume.Older {
			if name := placeName(k.places, one.Place); !slices.Contains(at, name) {
				at = append(at, name)
			}
		}
		for _, one := range volume.Copies {
			if one.State != library.CopyWritten {
				continue
			}
			written++
			if name := placeName(k.places, one.Place); !slices.Contains(at, name) {
				at = append(at, name)
			}
		}
		queued := slices.ContainsFunc(volume.Copies, func(one library.Copy) bool { return one.State == library.CopyQueued })
		if volume.State == library.VolumeClosed && written == 1 && !queued {
			missing = append(missing, copy.CollectionVolumeName(volume.Numbers()))
			bytes += volume.Usage.Used()
		}
	}
	switch len(at) {
	case 0:
	case 1:
		vm.CopiesAt = copy.CollectionSettingsOnlyAt(at[0])
	default:
		vm.CopiesAt = copy.CollectionSettingsAt(strings.Join(at, ", "))
	}
	if n := len(missing); n > 0 && c.Kind != collection.Snapshot {
		names := strings.Join(missing, ", ")
		if n > shownVolumeNames {
			names = copy.CollectionSettingsVolumes(format.Count(n))
		}
		vm.CopyWork = copy.CollectionSettingsCopyMissing(names, n == 1, format.Bytes(bytes))
		if c.Copies == 1 {
			vm.CopyWork = copy.CollectionSettingsCopyWork(names, n == 1, format.Bytes(bytes))
		}
	}
	kind := c.Kind
	if !c.HasTape() {
		// The kind can still change on the page, which hides the suggestion for snapshots.
		kind = collection.Archive
	}
	vm.SuggestTwo = newSuggestTwo(kind, c.Copies)
	if c.Copies > 1 {
		vm.CopyFewer = copy.CollectionSettingsCopiesFewer
	}

	chosen := v[fieldCopyPlaces]
	for number := 2; number <= max(len(vm.Fields.Copies.Options), len(chosen)+1); number++ {
		f := FieldVM{ID: vm.ID + "-place-" + strconv.Itoa(number), Name: fieldCopyPlaces, Label: copy.CollectionSettingsPlace(strconv.Itoa(number))}
		if number-2 < len(chosen) {
			f.Value = chosen[number-2]
		}
		f.Error = wrong.in(fieldCopyPlaces, f.Label)
		f.Options = []OptionVM{{Label: copy.CollectionSettingsPlaceOpen, Selected: f.Value == ""}}
		for _, p := range k.places {
			f.Options = append(f.Options, OptionVM{p.ID, p.Name, p.ID == f.Value})
		}
		vm.Places = append(vm.Places, f)
	}
}

func placeName(places []library.Place, id string) string {
	if i := slices.IndexFunc(places, func(p library.Place) bool { return p.ID == id }); i >= 0 {
		return places[i].Name
	}
	return id
}

// next finds the label of the next tape.
func (vm *SettingsVM) next(c collection.Collection) {
	number := 1
	for _, v := range c.Volumes {
		if v.State == library.VolumePlanned {
			number = v.Number
			if len(v.Copies) > 0 {
				vm.NextTape = v.Copies[0].Tape
			}
			break
		}
		number = v.Number + 1
	}
	vm.NextLabel = c.LabelName + " " + copy.CollectionVolumeName(strconv.Itoa(number))
}

// linkTo leads from the top of the form to the field with an error, which can be far down.
func (vm *SettingsVM) linkTo(wrong problem) *ui.Link {
	link := ui.Link{Label: wrong.message, Href: "#" + vm.ID}
	f := &vm.Fields
	if vm.NewItems != nil && wrong.field == fieldNew {
		return &ui.Link{Label: vm.NewItems.Error, Href: "#" + vm.NewItems.ID}
	}
	for _, field := range append([]FieldVM{
		f.Name, f.Copies, f.Depth, f.Pack, f.PackMax, f.Start, f.KeepOpen, f.Fill, f.Every, f.Mode, f.Command, f.PreviewSize, f.KeepPreviews, f.GPS,
		vm.LabelName, vm.Exporter.Address, vm.Exporter.Minutes,
	}, vm.Places...) {
		if field.Name == wrong.field {
			return &ui.Link{Label: field.Error, Href: "#" + field.ID}
		}
	}
	return &link
}

func clashOf(fields []string) string {
	return copy.CollectionSettingsClash(strings.Join(fields, ", "))
}

func savedAt(now time.Time) string {
	_, clock, _ := strings.Cut(format.DateTime(now, now), ", ")
	return copy.CollectionSettingsSaved(clock)
}

// CountsVM is what settings make of the files.
type CountsVM struct {
	ID                          string
	Items, Marked, Packs, Tapes string
	TooLarge                    string
	Unknown, Unsaved            bool
	Refresh                     ui.Action
}

func newCounts(id string, p *app.CollectionPreview, unsaved bool) CountsVM {
	vm := CountsVM{ID: sse.ID(countsID, id), Unsaved: unsaved}
	vm.Refresh = ui.Action{
		Label: copy.CollectionCountsRefresh, Icon: ui.IconRefresh, Size: ui.Size32,
		URL: routes.CollectionPreviewOf(id), Target: "#" + vm.ID,
	}
	if p.Items == nil {
		vm.Unknown = true
		return vm
	}
	vm.Items = format.CountOf(*p.Items, copy.CollectionItem, copy.CollectionItems)
	if p.LargestItem != nil {
		vm.Items = copy.CollectionCountsItems(vm.Items, format.Bytes(*p.LargestItem))
	}
	if p.Marked != nil && *p.Marked > 0 {
		vm.Marked = format.Count(*p.Marked)
	}
	if p.Packed != nil && p.Packs != nil && *p.Packs > 0 {
		packs := format.CountOf(*p.Packs, copy.CollectionPreviewPack, copy.CollectionPreviewPackN)
		vm.Packs = copy.CollectionCountsPacks(format.CountOf(*p.Packed, copy.CollectionSmallFile, copy.CollectionSmallFiles), packs)
	}
	if p.Waiting != nil && *p.Waiting > 0 && p.TapesNeeded != nil && p.Generation > 0 {
		tapes := format.CountOf(*p.TapesNeeded, copy.CollectionPreviewTape, copy.CollectionPreviewTapeN)
		vm.Tapes = copy.CollectionCountsTapes(format.Bytes(*p.Waiting), copy.CollectionPreviewNeeds(tapes, format.Generation(p.Generation)))
	}
	if p.TooLarge != nil && *p.TooLarge > 0 {
		vm.TooLarge = copy.CollectionCountsTooBig(format.CountOf(*p.TooLarge, copy.CollectionItem, copy.CollectionItems), *p.TooLarge == 1)
	}
	return vm
}

// SideVM has the tapes and the ways to end a collection.
type SideVM struct {
	ID, Version string
	Older       string
	Tapes       []TapeVM
	TapesURL    string
	Jobs        string // those that go on when the archiving stops
	JobsURL     string
	Stopped     bool
	Active      ui.Action  // archives again
	Stop        ui.Action  // without a URL if it is stopped
	Now         *ui.Action // for one that waits for the others
	Delete      *ui.Action // nil if it cannot be deleted
}

// TapeVM is a volume: its first tape, and how it is.
type TapeVM struct{ Volume, Text, Tape string }

func newSide(c collection.Collection, jobs []job.Job) SideVM {
	vm := SideVM{
		ID: sse.ID(sideID, c.ID), Version: strconv.FormatInt(c.Version, 10), JobsURL: routes.Jobs(),
		TapesURL: routes.TapesWith(routes.TapesView{Collection: c.ID}), Stopped: c.State == collection.Stopped,
	}
	target := "#" + vm.ID
	volumes := c.Volumes
	if n := len(volumes) - shownVolumes; n > 0 {
		vm.Older, volumes = copy.CollectionSideMore(format.Count(n), n == 1), volumes[n:]
	}
	for _, v := range volumes {
		vm.Tapes = append(vm.Tapes, newTape(c, v))
	}
	var numbers []string
	for _, j := range jobs {
		if j.Collection == c.ID {
			numbers = append(numbers, "#"+strconv.FormatInt(j.ID, 10))
		}
	}
	if len(numbers) > 0 {
		vm.Jobs = copy.CollectionSideJobs(strings.Join(numbers, ", "), len(numbers) == 1)
	}
	activate := ui.Action{URL: routes.Collection(c.ID), Method: "PATCH", Name: fieldState, Value: string(collection.Active), Target: target}
	if vm.Stopped {
		vm.Active = activate
		vm.Active.Label = copy.CollectionSideGoOn
	} else {
		vm.Stop = ui.Action{
			Label: copy.CollectionSideStopLabel(c.Name), URL: routes.CollectionStop(c.ID), Target: target, Confirm: copy.CollectionSideStopAsk(c.Name),
		}
	}
	if c.State == collection.Later {
		activate.Label = copy.CollectionSideNow
		vm.Now = &activate
	}
	vm.Delete = deleteAction(c, target)
	return vm
}

// deleteAction returns nil for a collection that has a tape.
func deleteAction(c collection.Collection, target string) *ui.Action {
	if c.HasTape() {
		return nil
	}
	return &ui.Action{
		Label: copy.CollectionSideDeleteLabel(c.Name), URL: routes.Collection(c.ID), Method: "DELETE", Target: target, Confirm: copy.CollectionSideDeleteAsk(c.Name),
	}
}

func newTape(c collection.Collection, v library.Volume) TapeVM {
	vm := TapeVM{Volume: copy.CollectionVolumeName(v.Numbers())}
	if len(v.Copies) > 0 {
		vm.Tape = v.Copies[0].Tape
	}
	if v.OnlyOlder {
		vm.Tape = v.Older[0].Tape
	}
	if v.State == library.VolumePlanned {
		vm.Text = copy.CollectionSideQueued
		return vm
	}
	state := map[library.VolumeState]string{
		library.VolumeOpen: copy.CollectionVolumeOpen, library.VolumeReplaced: copy.CollectionVolumeReplaced,
	}[v.State]
	if v.OnlyOlder {
		state = copy.CollectionVolumeLeft
	}
	parts := []string{format.Bytes(v.Usage.Used()), cmp.Or(state, copy.CollectionSideFull)}
	if badge, _ := copiesBadge(c, v, nil); badge != "" {
		parts = append(parts, badge)
	}
	vm.Text = strings.Join(parts, " · ")
	return vm
}
