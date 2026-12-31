package photos

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// data is what the page is made from.
type data struct {
	collection *collection.Collection
	months     []app.PhotoMonth // the newest first
	tapes      []library.Tape
	places     []library.Place
	previews   app.PreviewsStatus
	waits      string // when the photos that no tape has go on one; only for Page
}

// PageVM is the frame around the grid.
type PageVM struct {
	Shell             layout.ShellVM
	Changed, Progress templ.Component
	// Head and PreviewsBox are Head and Previews of the same view model.
	Head, PreviewsBox templ.Component

	HeadID, PreviewsID string
	Name, Intro        string
	SettingsURL        string
	Empty              bool // there is no photo, so there is no grid either
	Filter             FilterVM
	Grid               GridVM
	Collection         string // for the form that restores
	Previews           PreviewsVM
	Dialog             *DeleteVM // nil unless the address is that of the dialog
}

// FilterVM is the form above the grid.
type FilterVM struct {
	URL         string // of the page
	Text        string
	Tapes, Size []OptionVM
}

type OptionVM struct {
	Value, Label string
	Selected     bool
}

// GridVM is what photogrid.js gets.
type GridVM struct {
	MonthsURL, PhotosURL string
	Data                 GridData
}

// GridData is in the page as JSON. The head of photogrid.js says what it means.
type GridData struct {
	Tapes []GridTape `json:"tapes"`
	Texts GridTexts  `json:"texts"`
	Root  string     `json:"root"`
}

type GridTape struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Place string `json:"place"`
}

type GridTexts struct {
	OnTape string `json:"on_tape"`
	Maybe  string `json:"maybe_on_tape"`
	Waits  string `json:"waits"`
}

// LoadVM is the button that reads the previews of a tape. The one in the grid presses it.
type LoadVM struct {
	Tape   string
	Action ui.Action
	// Maybe means that nobody knows whether the tape has previews. Then the button is seen here
	// too, because most months in the grid have nothing that would lead there.
	Maybe bool
}

// PreviewsVM is what is kept of the pictures. It is changed on the page with the settings.
type PreviewsVM struct {
	Size, Keep, GPS string
	Here            string
	OnTape          string            // the tapes, or ""
	Delete          ui.DialogBtnProps // without a URL if there are none
	Load            []LoadVM
	Coming          bool // some of this collection are still to be made
}

func newPage(d data, q url.Values, now time.Time) PageVM {
	c := d.collection
	vm := PageVM{
		HeadID: sse.ID(headID, c.ID), PreviewsID: sse.ID(previewsID, c.ID),
		Name: c.Name, SettingsURL: routes.CollectionSettings(c.ID), Collection: c.ID, Empty: len(d.months) == 0,
		Grid:     GridVM{MonthsURL: routes.PhotosMonths(c.ID), PhotosURL: routes.PhotosFiles(c.ID)},
		Previews: newPreviews(d),
	}
	vm.Grid.Data.Tapes = []GridTape{}
	vm.Grid.Data.Texts = GridTexts{OnTape: copy.PhotosOnTape, Maybe: copy.PhotosMaybeOnTape, Waits: d.waits}
	if len(c.Folders) == 1 {
		vm.Grid.Data.Root = strings.TrimSuffix(c.Folders[0].Path, "/") + "/"
	}
	vm.Filter = FilterVM{URL: routes.Photos(c.ID), Text: strings.TrimSpace(q.Get(fieldText)), Tapes: []OptionVM{{Label: copy.PhotosTapeAll}}}

	places := map[string]string{}
	for _, p := range d.places {
		places[p.ID] = p.Name
	}
	files, bytes, gone, waiting := int64(0), int64(0), int64(0), false
	var tapes []string
	for _, m := range d.months {
		files, bytes, gone = files+m.Files, bytes+m.Bytes, gone+m.Gone
		if m.Tape == "" {
			waiting = true
		} else if !slices.Contains(tapes, m.Tape) {
			tapes = append(tapes, m.Tape)
		}
	}
	slices.Sort(tapes)
	for _, id := range tapes {
		one := GridTape{ID: id}
		if i := slices.IndexFunc(d.tapes, func(t library.Tape) bool { return t.ID == id }); i >= 0 {
			one.Name, one.Place = d.tapes[i].Name, places[d.tapes[i].Place]
		}
		vm.Grid.Data.Tapes = append(vm.Grid.Data.Tapes, one)
		vm.Filter.Tapes = append(vm.Filter.Tapes, OptionVM{Value: id, Label: copy.PhotosTapeName(id, cmp.Or(one.Name, c.Name))})
	}
	if waiting && len(tapes) > 0 {
		vm.Filter.Tapes = append(vm.Filter.Tapes, OptionVM{Value: app.NoTape, Label: copy.PhotosTapeNone})
	}
	vm.Filter.Size = []OptionVM{
		{Value: "small", Label: copy.PhotosGridSmall}, {Value: "medium", Label: copy.PhotosGridMid}, {Value: "large", Label: copy.PhotosGridLarge},
	}
	choose(vm.Filter.Tapes, q.Get(fieldTape), "")
	choose(vm.Filter.Size, q.Get(fieldSize), "medium")

	if !vm.Empty {
		// The collection can have other files, too, which are not counted here.
		vm.Intro = copy.PhotosIntro(format.Bytes(bytes), format.CountOf(files-gone, copy.PhotosOne, copy.PhotosMany), years(d.months))
		if gone > 0 {
			vm.Intro += copy.PhotosGone(format.Count(gone))
		}
		if len(tapes) == 0 {
			vm.Intro += copy.PhotosLook
		} else {
			vm.Intro += copy.PhotosSearch
		}
	}
	return vm
}

// choose selects the option with a value, or the usual one if there is none.
func choose(options []OptionVM, value, usual string) {
	for _, v := range []string{value, usual} {
		if i := slices.IndexFunc(options, func(o OptionVM) bool { return o.Value == v }); i >= 0 {
			options[i].Selected = true
			return
		}
	}
}

// years says from when photos are: "2010–2026". Some may have no date.
func years(months []app.PhotoMonth) string {
	first, last := "", ""
	for _, m := range months {
		if year, _, dated := strings.Cut(m.Month, "-"); dated {
			first = year
			last = cmp.Or(last, year)
		}
	}
	if first == last {
		return last
	}
	return first + "–" + last
}

// ProgressVM says how far the previews are. Without a text there is nothing to say.
type ProgressVM struct {
	Text, After string
	Job         ui.Link // between them, if one holds the work up
	Percent     int     // -1 without a bar
}

func newProgress(s *preview.Status) ProgressVM {
	if s == nil || s.Done >= s.Files {
		return ProgressVM{Percent: -1}
	}
	missing := format.Count(s.Files - s.Done)
	switch {
	case s.WaitsForJob != 0:
		id := strconv.FormatInt(s.WaitsForJob, 10)
		return ProgressVM{missing + copy.PhotosProgressWaits, copy.PhotosProgressAfter, ui.Link{Label: copy.PhotosProgressJob(id), Href: routes.Job(s.WaitsForJob)}, -1}
	case s.State == preview.Making:
		return ProgressVM{Text: copy.PhotosProgressMaking(format.Count(s.Done), format.Count(s.Files)), Percent: format.Percent(s.Done, s.Files)}
	}
	if little := s.NoRoom; little != nil {
		return ProgressVM{Text: missing + copy.PhotosProgressNoRoom(format.Bytes(max(little.Free, 0)), format.Bytes(little.Floor)), Percent: -1}
	}
	return ProgressVM{Text: missing + copy.PhotosProgressRetry, Percent: -1}
}

func newPreviews(d data) PreviewsVM {
	vm := PreviewsVM{GPS: copy.PhotosPreviewsGPSOff, Here: copy.PhotosPreviewsNone}
	if set := d.collection.Settings.Photos; set != nil {
		vm.Size, vm.Keep = copy.PhotosPixels(format.Count(set.PreviewPx)), copy.CollectionKeep(set.KeepLocal)
		if set.SaveGPS {
			vm.GPS = copy.PhotosPreviewsGPSOn
		}
	}
	if s := d.previews.Progress; s != nil && s.State == preview.Making {
		one := s.Of(d.collection.ID)
		vm.Coming = one.Done < one.Files
	}
	for _, p := range d.previews.Usage {
		if p.Collection == d.collection.ID && p.Bytes > 0 {
			here := slices.DeleteFunc(slices.Clone(d.months), func(m app.PhotoMonth) bool { return m.Previews != app.PreviewLocal })
			vm.Here = copy.PhotosPreviewsUse(format.Bytes(p.Bytes), years(here))
			vm.Delete = ui.DialogBtnProps{Label: copy.PhotosPreviewsDelete, URL: routes.CollectionPreviewsDelete(d.collection.ID), Place: DeletePlaceID}
		}
	}
	var tapes []string
	for _, m := range d.months {
		if m.Tape != "" && !slices.Contains(tapes, m.Tape) {
			tapes = append(tapes, m.Tape)
		}
		from, maybe := m.PreviewsTape, m.Previews != app.PreviewOnTape
		if from == "" {
			continue
		}
		if i := slices.IndexFunc(vm.Load, func(l LoadVM) bool { return l.Tape == from }); i >= 0 {
			vm.Load[i].Maybe = vm.Load[i].Maybe || maybe
			continue
		}
		vm.Load = append(vm.Load, LoadVM{Tape: from, Maybe: maybe, Action: ui.Action{
			Label: copy.PhotosLoad(from), URL: routes.CollectionPreviewsLoad(d.collection.ID), Name: "tape", Value: from, Target: "#" + changedID,
		}})
	}
	slices.Sort(tapes)
	vm.OnTape = strings.Join(tapes, ", ")
	return vm
}
