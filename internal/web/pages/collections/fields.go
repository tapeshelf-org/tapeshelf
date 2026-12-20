package collections

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// The fields of a collection. The form for a new one has them, and its settings can have
// the same: valuesOf fills them in, newFields builds them from what is there or was
// typed, and changes reads them.

// The names of the fields are those that app gives them in its errors, so an error finds
// its field by itself. The folders are the exception; see problemOf.
const (
	fieldKind    = "kind"
	fieldName    = "name"
	fieldColour  = "color"
	fieldCopies  = "copies"
	fieldFolder  = "folder" // once for each
	fieldInclude = "include_subfolders"
	fieldDepth   = "archive.item_depth"
	fieldPack    = "archive.pack_below_bytes"
	fieldPackMax = "archive.pack_max_bytes"
	fieldStart   = "archive.start_volume_at_bytes"
	fieldOpen    = "archive.keep_open_above_bytes"
	fieldFill    = "archive.fill_gaps"
	fieldNew     = "archive.new_items"
	fieldEvery   = "snapshot.every_months"
	fieldMode    = "snapshot.mode"
	fieldCommand = "snapshot.pre_command"
	fieldPreview = "photos.preview_px"
	fieldKeep    = "photos.keep_local"
	fieldGPS     = "photos.save_gps"
)

// FieldsVM are the fields of all kinds. Which of them count depends on the kind, and
// app.css shows only those.
type FieldsVM struct {
	Name, Copies                   FieldVM
	Colours                        []ColourVM
	Depth, Pack, PackMax, Start    FieldVM // Archive and Photos
	KeepOpen, Fill                 FieldVM
	ChooseFirst                    FieldVM // the same; New items as a checkbox
	Every, Mode, Command           FieldVM // Snapshot
	PreviewSize, KeepPreviews, GPS FieldVM // Photos
	ColourName, ColourError        string
}

// FieldVM is one field: a list of options, a checkbox or a line of text.
type FieldVM struct {
	ID, Name, Label, Hint string
	Value                 string // of a text
	Checked               bool
	Options               []OptionVM
	Error                 string // empty for none
}

// ErrorID is the id of the error, or "" without one.
func (f FieldVM) ErrorID() string {
	if f.Error == "" {
		return ""
	}
	return f.ID + "-error"
}

// invalid are the attributes of a field with an error.
func invalid(f FieldVM) templ.Attributes {
	if f.Error == "" {
		return nil
	}
	return templ.Attributes{"aria-invalid": "true", "aria-describedby": f.ErrorID()}
}

type OptionVM struct {
	Value, Label string
	Selected     bool
}

// ColourVM is a colour of the palette, or the choice that tapeshelf takes one.
type ColourVM struct {
	Value, Label, Note string
	Hex                string // empty for no colour
	Checked            bool
}

// problem is an error that belongs to a field.
type problem struct{ field, message string }

// problemOf finds the field of an error. An error that names one of the chosen folders,
// such as that it belongs to another collection, is about them. It returns false if the
// error is about something else.
func problemOf(err error, folders []string) (problem, bool) {
	f := app.Explain(err)
	switch field, _ := f.Details["field"].(string); {
	case field == "path" || field == "folders":
		return problem{fieldFolder, strings.Replace(f.Message, field+" ", copy.CollectionNewFolderWord+" ", 1)}, true
	case slices.Contains([]string{
		fieldName, fieldColour, fieldCopies, fieldDepth, fieldPack, fieldPackMax, fieldStart, fieldOpen, fieldFill, fieldNew,
		fieldEvery, fieldMode, fieldCommand, fieldPreview, fieldKeep, fieldGPS, fieldLabelName, fieldCopyPlaces,
		fieldAddress, fieldMinutes,
	}, field):
		return problem{field, f.Message}, true
	case slices.ContainsFunc(folders, func(folder string) bool { return strings.Contains(f.Message, folder) }):
		return problem{fieldFolder, f.Message}, true
	}
	return problem{}, false
}

// in returns the message for a field, which names the field as the page does.
func (p problem) in(field, label string) string {
	if p.field != field {
		return ""
	}
	if reason, ok := strings.CutPrefix(p.message, field+" "); ok {
		return copy.CollectionFieldError(label, reason)
	}
	return p.message
}

// NameErrorID is the id of the message about the name of a collection, or of a new one if id
// is "". It is for the forms of the setup; the others are rendered again with the message.
func NameErrorID(id string) string { return "collection-name-error-" + cmp.Or(id, "new") } // no collection has the id "new"

// failName answers a form of the setup whose name was refused. also is a sentence for the end.
func failName(rd render.Renderer, w http.ResponseWriter, r *http.Request, id string, err error, wrong problem, also string) {
	message := strings.TrimSpace(wrong.in(fieldName, copy.CollectionFieldName) + " " + also)
	rd.FailField(w, r, NameErrorID(id), err, nameError(id, message))
}

// valuesOf returns the fields for settings.
func valuesOf(s collection.Settings) url.Values {
	v := url.Values{}
	number := func(field string, n int64) { v.Set(field, strconv.FormatInt(n, 10)) }
	if a := s.Archive; a != nil {
		number(fieldDepth, int64(a.ItemDepth))
		number(fieldPack, a.PackBelow)
		number(fieldPackMax, a.PackMax)
		number(fieldStart, a.StartVolumeAt)
		number(fieldOpen, a.KeepOpenAbove)
		v.Set(fieldFill, strconv.FormatBool(a.FillGaps))
		v.Set(fieldNew, a.NewItems)
	}
	if n := s.Snapshot; n != nil {
		number(fieldEvery, int64(n.EveryMonths))
		v.Set(fieldMode, n.Mode)
		v.Set(fieldCommand, n.PreCommand)
	}
	if p := s.Photos; p != nil {
		number(fieldPreview, int64(p.PreviewPx))
		v.Set(fieldKeep, p.KeepLocal)
		v.Set(fieldGPS, strconv.FormatBool(p.SaveGPS))
	}
	return v
}

// defaults are the fields of a new collection, for all kinds.
func defaults() url.Values {
	v := valuesOf(app.DefaultSettings(collection.Photos))
	for field, value := range valuesOf(app.DefaultSettings(collection.Snapshot)) {
		v[field] = value
	}
	v.Set(fieldKind, string(collection.Archive))
	v.Set(fieldCopies, "1")
	return v
}

// last returns the last value of a field. A checkbox has a hidden field with "false"
// before it, because a browser sends nothing for one without a tick.
func last(v url.Values, field string) (string, bool) {
	all := v[field]
	if len(all) == 0 {
		return "", false
	}
	return all[len(all)-1], true
}

func text[T ~string](v url.Values, field string) *T {
	if value, ok := last(v, field); ok {
		return new(T(value))
	}
	return nil
}

// number returns -1 for what is not a number, so that app refuses it and names the field.
func number[N int | int64](v url.Values, field string) *N {
	value, ok := last(v, field)
	if !ok {
		return nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		n = -1
	}
	return new(N(n))
}

func truth(v url.Values, field string) *bool {
	if value, ok := last(v, field); ok {
		return new(value == "true")
	}
	return nil
}

// changes reads the fields that count for a kind. The others stay in the form, and app
// would refuse them. What the request does not have stays as it is.
func changes(v url.Values, kind collection.Kind) collection.Changes {
	set := collection.Changes{Name: text[string](v, fieldName), Copies: number[int](v, fieldCopies)}
	if set.Name != nil {
		*set.Name = strings.TrimSpace(*set.Name)
	}
	if name, ok := last(v, fieldColour); ok && name != "" {
		set.Colour = app.LabelColourNamed(name)
	}
	switch kind {
	case collection.Snapshot:
		set.Snapshot = &collection.SnapshotChanges{
			EveryMonths: number[int](v, fieldEvery), Mode: text[string](v, fieldMode), PreCommand: text[string](v, fieldCommand),
		}
	case collection.Photos:
		set.Photos = &collection.PhotoChanges{
			PreviewPx: number[int](v, fieldPreview), KeepLocal: text[string](v, fieldKeep), SaveGPS: truth(v, fieldGPS),
		}
		set.Archive = archiveChanges(v)
	default: // collection.Archive, or a kind that does not exist
		set.Archive = archiveChanges(v)
	}
	return set
}

func archiveChanges(v url.Values) *collection.ArchiveChanges {
	return &collection.ArchiveChanges{
		ItemDepth: number[int](v, fieldDepth), PackBelow: number[int64](v, fieldPack), PackMax: number[int64](v, fieldPackMax),
		StartVolumeAt: number[int64](v, fieldStart), KeepOpenAbove: number[int64](v, fieldOpen), FillGaps: truth(v, fieldFill),
		NewItems: text[string](v, fieldNew),
	}
}

const (
	kib = 1 << 10
	mib = 1 << 20
	gib = 1 << 30
	gb  = 1_000_000_000
)

// newFields builds the fields from their values. used says which collections have a
// colour, by its name. idPrefix begins the ids.
func newFields(idPrefix string, v url.Values, used map[string][]string, wrong problem) FieldsVM {
	field := func(name, label, hint string) FieldVM {
		value, _ := last(v, name)
		return FieldVM{
			ID: idPrefix + "-" + strings.ReplaceAll(name, ".", "-"), Name: name, Label: label, Hint: hint,
			Value: value, Checked: value == "true", Error: wrong.in(name, label),
		}
	}
	// A value that is not on the list came from the API. It stays until somebody chooses
	// another one.
	choice := func(name, label, hint string, text func(n int64) string, values ...int64) FieldVM {
		f := field(name, label, hint)
		if n, err := strconv.ParseInt(f.Value, 10, 64); err == nil && n >= 0 && !slices.Contains(values, n) {
			values = append(slices.Clone(values), n)
			slices.Sort(values)
		}
		for _, n := range values {
			value := strconv.FormatInt(n, 10)
			f.Options = append(f.Options, OptionVM{value, text(n), value == f.Value})
		}
		return f
	}
	words := func(name, label string, text func(value string) string, values ...string) FieldVM {
		f := field(name, label, "")
		for _, value := range values {
			f.Options = append(f.Options, OptionVM{value, text(value), value == f.Value})
		}
		return f
	}

	vm := FieldsVM{
		Name: field(fieldName, copy.CollectionFieldName, ""),
		Copies: choice(fieldCopies, copy.CollectionFieldCopies, copy.CollectionFieldCopiesHint, func(n int64) string {
			return copy.CollectionCopies(format.Count(n), n == 1)
		}, 1, 2), // a third one only if the API has set it; see docs/product.md

		Depth: choice(fieldDepth, copy.CollectionFieldDepth, copy.CollectionFieldDepthHint, func(n int64) string {
			return copy.CollectionLevels(format.Count(n), n == 1)
		}, 1, 2, 3),
		Pack: choice(fieldPack, copy.CollectionFieldPack, copy.CollectionFieldPackHint, func(n int64) string {
			if n == 0 {
				return copy.CollectionFieldPackOff
			}
			return format.BinaryBytes(n)
		}, 0, 64*kib, mib, 16*mib),
		PackMax: choice(fieldPackMax, copy.CollectionFieldPackMax, "", format.BinaryBytes, 256*mib, gib, 4*gib),
		Start: choice(fieldStart, copy.CollectionFieldStart, "", func(n int64) string {
			if n == 0 {
				return copy.CollectionFieldStartAny
			}
			return format.Bytes(n)
		}, 0, 10*gb, 50*gb, 200*gb, 500*gb),
		KeepOpen: choice(fieldOpen, copy.CollectionFieldKeepOpen, "", format.Bytes, 10*gb, 50*gb, 100*gb),
		Fill:     field(fieldFill, copy.CollectionFieldFill, copy.CollectionFieldFillNote),

		Every: choice(fieldEvery, copy.CollectionFieldEvery, "", func(n int64) string {
			return copy.CollectionFieldSnapshots(format.Count(n), n == 1)
		}, 1, 3, 6),
		Mode: words(fieldMode, copy.CollectionFieldMode, func(value string) string {
			if value == "full" {
				return copy.CollectionFieldWhole
			}
			return copy.CollectionFieldIncremental
		}, "incremental", "full"),
		Command: field(fieldCommand, copy.CollectionFieldCommand, copy.CollectionFieldCommandHint),

		PreviewSize: choice(fieldPreview, copy.CollectionFieldPreview, "", func(n int64) string {
			return copy.CollectionFieldPixels(format.Count(n), format.Bytes(previewBytes[n]))
		}, 96, 160, 256, 400),
		KeepPreviews: words(fieldKeep, copy.CollectionFieldKeep, copy.CollectionKeep, "all", "10y", "5y", "1y", "none"),
		GPS:          field(fieldGPS, copy.CollectionFieldGPS, copy.CollectionFieldGPSNote),

		ColourName: fieldColour, ColourError: wrong.in(fieldColour, copy.CollectionFieldColour),
	}
	vm.ChooseFirst = field(fieldNew, copy.CollectionNewChoose, copy.CollectionNewChooseNote)
	vm.ChooseFirst.Checked = vm.ChooseFirst.Value == collection.ItemsLater
	chosen, _ := last(v, fieldColour)
	vm.Colours = []ColourVM{{Label: copy.CollectionFieldColourAuto, Note: copy.CollectionFieldColourNote, Checked: chosen == ""}}
	for _, c := range app.LabelColours() {
		name := string(c.Name)
		vm.Colours = append(vm.Colours, ColourVM{
			Value: name, Label: copy.CollectionColour(name), Note: strings.Join(used[name], ", "), Hex: c.Hex, Checked: name == chosen,
		})
	}
	return vm
}

// previewBytes is about how large a preview is, by its longer side in pixels.
var previewBytes = map[int64]int64{96: 2000, 160: 5000, 256: 12_000, 400: 30_000}

// KindVM is one of the kinds to choose from.
type KindVM struct {
	Value, Label, For, Text, When string
	Tone                          ui.Tone
	Checked                       bool
}

// kindOf returns the kind that is chosen. A kind that does not exist stays as it is, so
// that app refuses it.
func kindOf(v url.Values) collection.Kind {
	kind, _ := last(v, fieldKind)
	return collection.Kind(kind)
}

func newKinds(chosen collection.Kind) []KindVM {
	var all []KindVM
	for _, kind := range []collection.Kind{collection.Archive, collection.Snapshot, collection.Photos} {
		name := string(kind)
		all = append(all, KindVM{
			Value: name, Label: copy.CollectionKind(name), For: copy.CollectionKindFor(name), Text: copy.CollectionKindText(name),
			When: copy.CollectionKindWhen(name), Tone: kindTone(kind), Checked: kind == chosen,
		})
	}
	return all
}

func kindTone(kind collection.Kind) ui.Tone {
	switch kind {
	case collection.Snapshot:
		return ui.Warn
	case collection.Photos:
		return ui.Violet
	}
	return ui.Ok
}

// foldersOf returns the folders that are chosen, each once.
func foldersOf(v url.Values) []string {
	var all []string
	for _, folder := range v[fieldFolder] {
		folder = strings.TrimSpace(folder)
		if folder != "/" {
			folder = strings.TrimRight(folder, "/")
		}
		if folder != "" && !slices.Contains(all, folder) {
			all = append(all, folder)
		}
	}
	return all
}

func newFolders(paths []string) []collection.NewFolder {
	all := make([]collection.NewFolder, len(paths))
	for i, path := range paths {
		all[i] = collection.NewFolder{Path: path, IncludeSubfolders: true}
	}
	return all
}

// newFolderOf reads the folder that a button adds.
func newFolderOf(r *http.Request) collection.NewFolder {
	path := r.FormValue(fieldFolder)
	return collection.NewFolder{Path: path, IncludeSubfolders: withSubfolders(r.Form)}
}

// withSubfolders is true unless a form has the question and the answer is no.
func withSubfolders(v url.Values) bool {
	include := truth(v, fieldInclude)
	return include == nil || *include
}
