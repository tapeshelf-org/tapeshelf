package files

import (
	"net/url"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// oneByOne is how many files are in the address one by one. More than that go into one field,
// which Find and restore shows as one line. photogrid.js has the same number.
const oneByOne = 40

// Picks is a selection for Find and restore that another page collects. It is in the address of
// that page, in the fields and with the limits of Find and restore, so the way there only takes
// them along. One entry of it is written as its field, such as "file=88213:2" or
// "folder=retro-games:/storage/games/retro/psx".
type Picks struct {
	ask request
	// Full means that the last call of Add has added nothing, because it would have been too much.
	Full bool
}

// ReadPicks returns what an address has selected. It ignores all other fields.
func ReadPicks(q url.Values) Picks {
	p := Picks{ask: readRequest(url.Values{"file": q["file"], "item": q["item"], "folder": q["folder"], "photos": q["photos"], "picked": q["picked"]})}
	p.shorten()
	return p
}

// PickOf returns the entry as a part of a selection, or "" if nothing of it can be restored.
func PickOf(e collection.SelectedEntry) string {
	switch {
	case e.Files == 0:
		return ""
	case e.File != nil:
		return "file=" + selectFile(*e.File, e.Version)
	case e.Folder != nil:
		return "folder=" + selectFolder(e.Collection, e.Path)
	}
	return ""
}

// Add adds all of them, or none if that is more than Find and restore takes.
func (p *Picks) Add(all ...string) {
	before := *p
	before.Full = false
	p.ask.Files, p.ask.Items, p.ask.Folders = slices.Clone(p.ask.Files), slices.Clone(p.ask.Items), slices.Clone(p.ask.Folders)
	for _, one := range all {
		name, value, _ := strings.Cut(one, "=")
		p.ask.add(name, value)
	}
	p.ask.unique()
	p.shorten()
	p.Full = false
	if p.ask.tooMany() && !before.ask.tooMany() {
		*p = before
		p.Full = true
	}
}

// Drop takes one out again.
func (p *Picks) Drop(one string) {
	name, value, _ := strings.Cut(one, "=")
	for of, list := range map[string]*[]string{"file": &p.ask.Files, "item": &p.ask.Items, "folder": &p.ask.Folders} {
		if of == name {
			*list = slices.DeleteFunc(slices.Clone(*list), func(other string) bool { return other == value })
		}
	}
	if f := fileOf(value); name == "file" && f.Version == 0 {
		p.ask.pick(slices.DeleteFunc(slices.Clone(p.ask.picked), func(id int64) bool { return id == f.ID }))
	}
	p.shorten()
}

// Has says whether one is selected by itself, and not only as a part of a folder.
func (p Picks) Has(one string) bool {
	name, value, _ := strings.Cut(one, "=")
	if f := fileOf(value); name == "file" && f.Version == 0 && slices.Contains(p.ask.picked, f.ID) {
		return true
	}
	return slices.Contains(p.ask.values(name), value)
}

// Count is how many there are.
func (p Picks) Count() int {
	return len(p.ask.Files) + len(p.ask.Items) + len(p.ask.Folders) + len(p.ask.Photos) + len(p.ask.picked)
}

// TooMany says that the address had more than Find and restore takes. Then nobody looks them up.
func (p Picks) TooMany() bool { return p.ask.tooMany() }

// Selection is what the catalog can look up.
func (p Picks) Selection() collection.Selection { return p.ask.selection() }

// Keep drops what the catalog does not have any more. known is what it has.
func (p *Picks) Keep(known []collection.SelectedEntry) { p.ask.keep(known) }

// Fields are the names and the values of the fields.
func (p Picks) Fields() (all [][2]string) {
	for _, list := range []struct {
		name   string
		values []string
	}{{"file", p.ask.Files}, {"item", p.ask.Items}, {"folder", p.ask.Folders}, {"photos", p.ask.Photos}} {
		for _, value := range list.values {
			all = append(all, [2]string{list.name, value})
		}
	}
	if p.ask.Picked != "" {
		all = append(all, [2]string{"picked", p.ask.Picked})
	}
	return all
}

// shorten puts the current versions of many files into one field, and those of a few into one
// for each, so the address is the same in whatever order somebody has selected them.
func (p *Picks) shorten() {
	some, ids := []string{}, slices.Clone(p.ask.picked)
	for _, value := range p.ask.Files {
		if f := fileOf(value); f.Version == 0 {
			ids = append(ids, f.ID)
		} else {
			some = append(some, value)
		}
	}
	slices.Sort(ids)
	ids = slices.DeleteFunc(slices.Compact(ids), func(id int64) bool { return id <= 0 }) // no file has them
	if len(ids) <= oneByOne {
		for _, id := range ids {
			some = append(some, number(id))
		}
		ids = nil
	}
	p.ask.Files = some
	p.ask.pick(ids)
}

// Needed are the tapes of a restore as a page shows them, in the order in which it asks for them.
// inside and never are as in restoring.Plan.
func Needed(tapes []collection.OnTapes, inside, never []string, places []library.Place, trips []library.Trip) []NeededVM {
	all, _ := needed(tapes, inside, never, places, trips)
	return all
}
