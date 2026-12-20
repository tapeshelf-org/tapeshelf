package files

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// This file has the hits in the summaries, which stand above the files. A tick there is the same
// as one in the list of files, with the same name and value, so nothing about a restore is
// different. No box is on the page twice: a file or an item that has one in the strip has a note
// in the list.

// strip is what a search finds in the summaries.
type strip struct {
	collection.SummaryThings
	boxes    []box // all that the strip shows
	versions []box // those of the versions that are open
}

// box is a checkbox of the strip, and what it is for.
type box struct {
	name, value string
	collection  string
	path        string // absolute, if it is a folder
}

func boxOf(e collection.SummaryEntry, home string) box {
	name, value := valueOf(hit{file: e.Of.File, folder: e.Of.Folder}, e.Collection, home)
	b := box{name: name, value: value, collection: e.Collection}
	if e.Of.Folder != nil {
		b.path = e.Of.Folder.Path
	}
	return b
}

func (h *RestoreHandler) strip(ctx context.Context, d restoreData) (s strip, err error) {
	ask := d.ask
	search := collection.Search{Text: ask.Text, Collection: ask.Collection, Gone: ask.Include == "", Folder: ask.Path, Tape: ask.Tape}
	if s.SummaryThings, err = h.app.SummaryThings(ctx, search, ask.Versions, thingsOfHits); err != nil {
		return s, err
	}
	for _, thing := range s.Things {
		open := len(thing.Versions) > 1 && thing.Key() == ask.Versions
		if len(thing.Versions) > 1 && !open {
			continue
		}
		for _, v := range thing.Versions {
			if b := boxOf(v, d.home()); b.value != "" {
				s.boxes = append(s.boxes, b)
				if open {
					s.versions = append(s.versions, b)
				}
			}
		}
	}
	return s, nil
}

// inStrip says what the strip has of a hit in the list.
type inStrip struct {
	// name and value are those of a box for the same.
	name, value string
	// around is the path of a folder with a ticked box that the hit is in.
	around string
}

// above looks for a hit in the strip. name and value are those of its own box.
func (d restoreData) above(one hit, name, value string) (found inStrip) {
	for _, b := range d.strip.boxes {
		switch {
		case b.name == name && b.value == value, one.item != nil && one.item.Collection == b.collection && one.item.Path == b.path:
			return inStrip{name: b.name, value: b.value}
		case one.file != nil && b.path != "" && one.file.Collection == b.collection && strings.HasPrefix(one.file.Path, b.path+"/") && slices.Contains(d.ask.values(b.name), b.value):
			found.around = b.path
		}
	}
	return found
}

// StripVM is the part of the page with the hits in the summaries.
type StripVM struct {
	Cards   []CardVM
	Pick    bool // some card has a box, so that the others leave the place free
	Picture bool // some card has a picture
	Open    *FoundVersionsVM
	Links   []ui.Link
	Partly  string
}

// CardVM is a thing with one version, or with several that a button opens.
type CardVM struct {
	ID          string
	Name, Value string // of the box; Value is "" without one
	Checked     bool
	Title, Sub  string
	Letter      string // in place of a picture
	Picture     string
	Tapes       []string
	Where       string
	Marks       []MarkVM
	Details     string // the address; "" for a thing with several versions
	Versions    string // how many there are
	Show        string // the value of the button that opens or closes them
	Opened      bool
}

// MarkVM is a state that is not the usual one.
type MarkVM struct {
	Text string
	Tone ui.Tone
}

// FoundVersionsVM are the versions of a thing below the cards.
type FoundVersionsVM struct {
	Title, Count string
	All          bool // some can be selected
	List         []FoundVersionVM
}

type FoundVersionVM struct {
	ID          string
	Name, Value string
	Checked     bool
	Title, File string
	Details     string
	Tapes       []string
	Where       string
	Marks       []MarkVM
}

func newStrip(d restoreData, names map[string]string) *StripVM {
	s := d.strip
	if len(s.Things) == 0 && !s.Partly {
		return nil
	}
	vm := &StripVM{}
	if s.Partly {
		vm.Partly = copy.FoundPartly
	}
	view := d.ask.RestoreView
	for _, thing := range s.Things {
		first := thing.Versions[0]
		card := CardVM{ID: "summary-" + hashOf(thing.Key()), Title: format.Path(first.Title), Letter: letterOf(first.Title)}
		sub := []string{format.Path(first.Subtitle)}
		if len(s.Collections) > 1 {
			sub = []string{names[first.Collection], sub[0]}
		}
		if first.Year != 0 {
			sub = append(sub, strconv.Itoa(first.Year))
		}
		card.Sub = join(sub...)
		if first.PictureTag != "" {
			card.Picture = routes.SummaryPicture(first.Collection, first.PictureHash.String(), first.PictureTag)
			vm.Picture = true
		}
		card.Tapes, card.Where = d.onTapes(thing.Versions)
		card.Marks = marksOf(thing.Versions)
		if len(thing.Versions) == 1 {
			b := boxOf(first, d.home())
			card.Name, card.Value, card.Checked = b.name, b.value, d.ticked(b)
			card.Details = routes.CollectionSummaryFound(first.Collection, first.SummaryEntry.Path, view)
			vm.Pick = vm.Pick || b.value != ""
		} else {
			card.Versions, card.Show, card.Opened = copy.FoundVersions(format.Count(len(thing.Versions))), thing.Key(), thing.Key() == d.ask.Versions
			if card.Opened {
				card.Show = ""
				vm.Open = d.newVersions(thing, card, view)
			}
		}
		vm.Cards = append(vm.Cards, card)
	}
	for i, c := range s.Collections {
		n := format.Count(c.Count)
		if s.Partly {
			n = ""
		}
		vm.Links = append(vm.Links, ui.Link{Label: copy.FoundAllIn(n, c.Name, c.Count == 1, c.More, i == 0), Href: routes.CollectionSummaryFound(c.Collection, "", view)})
	}
	return vm
}

func (d restoreData) newVersions(thing collection.SummaryThing, card CardVM, view routes.RestoreView) *FoundVersionsVM {
	vm := &FoundVersionsVM{Title: card.Title, Count: card.Versions}
	for _, e := range thing.Versions {
		b := boxOf(e, d.home())
		v := FoundVersionVM{
			ID: "summary-version-" + hashOf(e.Collection+":"+e.SummaryEntry.Path), Name: b.name, Value: b.value, Checked: d.ticked(b), Title: format.Path(e.Edition), File: baseName(e.Path),
			Details: routes.CollectionSummaryFound(e.Collection, e.SummaryEntry.Path, view), Marks: marksOf([]collection.SummaryEntry{e}),
		}
		if v.Title == "" {
			v.Title = format.Path(e.Title)
		}
		v.Tapes, v.Where = d.onTapes([]collection.SummaryEntry{e})
		var of collection.SelectedEntry
		switch {
		case e.Of.File != nil && b.value != "":
			version := fileOf(b.value).Version
			of, _ = e.Of.File.Select(version, d.home())
		case e.Of.Folder != nil:
			of = e.Of.Folder.Select(e.Collection, d.home())
		}
		if of.Files > 0 {
			v.Where = join(v.Where, sizeOf(of.Bytes, of.About))
		}
		vm.All = vm.All || b.value != ""
		vm.List = append(vm.List, v)
	}
	return vm
}

func (d restoreData) ticked(b box) bool {
	return b.value != "" && slices.Contains(d.ask.values(b.name), b.value)
}

// letterOf is in the place of a picture.
func letterOf(title string) string {
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	return ""
}

// onTapes returns the tapes that somebody needs for some entries. at is the place, if it is the
// same for all.
func (d restoreData) onTapes(entries []collection.SummaryEntry) (tapes []string, at string) {
	needed := map[string]library.Tape{}
	for _, e := range entries {
		for _, t := range e.Needs(d.home()) {
			needed[t.ID] = t
		}
	}
	for _, id := range slices.Sorted(maps.Keys(needed)) {
		place := where(needed[id], d.places, d.trips)
		if len(tapes) == 0 {
			at = place
		} else if place != at {
			at = ""
		}
		tapes = append(tapes, id)
	}
	return tapes, at
}

// marksOf says what is not as usual with some entries: without a copy, or gone from the NAS.
func marksOf(entries []collection.SummaryEntry) (marks []MarkVM) {
	states := []MarkVM{{copy.FoundNotOnTape, ui.Warn}, {copy.FoundForLater, ui.Muted}, {copy.FoundNoCopy, ui.Bad}, {copy.FoundElsewhere, ui.Muted}, {copy.FoundGone, ui.Bad}}
	counts := make([]int, len(states))
	for _, e := range entries {
		readable := slices.ContainsFunc(e.Tapes, func(t library.Tape) bool { return t.Condition == library.OK })
		switch {
		case !readable && len(e.Tapes) > 0:
			counts[2]++
		case !readable && later(e.Of):
			counts[1]++
		case !readable:
			counts[0]++
		case e.Of.Folder != nil && len(e.Of.Folder.Tapes) == 0:
			counts[3]++
		}
		if !e.OnNAS {
			counts[4]++
		}
	}
	for i, n := range counts {
		if n == 0 {
			continue
		}
		mark := states[i]
		if len(entries) > 1 {
			mark.Text = copy.FoundSome(format.Count(n), mark.Text)
		}
		marks = append(marks, mark)
	}
	return marks
}

// later says whether nothing of an entry goes on tape, because somebody wants it so.
func later(e collection.Entry) bool {
	switch {
	case e.File != nil:
		return e.File.TapeStatus == catalog.Later
	case e.Folder != nil:
		return e.Folder.WaitingFiles == 0 && e.Folder.LaterFiles > 0
	}
	return false
}
