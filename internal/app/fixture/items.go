package fixture

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	planning "github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
)

// This file has the items of the collections, for the page Choose items. Only the folder
// of the mockup and the folders with photos have items with facts of their own. The others
// are made up, so that they add up to what the household says about each collection.

// year is a folder of films of the family: its size in GB and its last change.
type year struct {
	name    string
	size    int64
	changed time.Time
}

// films is /storage/movies/family, the newest change first.
func films() []year {
	day := func(y int, m time.Month, d int) time.Time { return at(y, m, d, 18, 0) }
	years := []year{
		{"2026", 12, day(2026, time.December, 14)}, {"2025", 14, day(2026, time.January, 6)}, {"2024", 13, day(2025, time.January, 3)},
		{"2023", 13, day(2024, time.January, 2)}, {"2022", 12, day(2022, time.December, 30)}, {"2021", 12, day(2021, time.December, 29)},
		{"2020", 11, day(2021, time.January, 2)}, {"2019", 10, day(2019, time.December, 31)}, {"2018", 9, day(2018, time.December, 28)},
		{"2017", 8, day(2018, time.January, 4)},
	}
	for y := 2016; y >= 2008; y-- {
		size := int64(8)
		if y <= 2012 {
			size = 7
		}
		if y == 2008 {
			size = 6
		}
		years = append(years, year{strconv.Itoa(y), size, day(y+1, time.January, 5)})
	}
	return years
}

// entry is an item with what a job does with it.
type entry struct {
	catalog.Item // its path is absolute
	writer       *collection.Writer
}

// begun says whether a job writes the item now, so that no choice changes it.
func (e entry) begun() bool { return e.writer != nil && e.writer.Begun }

// shelf says where the made up items of a collection are and what they are called.
var shelf = map[string]struct {
	folders []string // below the folder of the collection
	name    func(n int) string
	single  bool
}{
	ps5: {name: func(n int) string { return fmt.Sprintf("PPSA%05d", 1320+7*n) }},
	ps4: {name: func(n int) string { return fmt.Sprintf("CUSA%05d.pkg", 2101+13*n) }, single: true},
	retro: {
		folders: []string{"SNES", "Mega Drive", "PlayStation", "Dreamcast", "Amiga", "Nintendo 64", "GameCube", "Saturn"},
		name:    func(n int) string { return fmt.Sprintf("disc-%04d", n+1) },
	},
}

// items returns everything in a collection that has a choice, the newest change first.
func (a *App) items(id string) []entry {
	h := a.home
	c := h.collection(id)
	var all []entry
	add := func(path string, single bool, bytes, files int64, changed time.Time) {
		all = append(all, entry{Item: catalog.Item{
			ID: int64(len(all)) + 1, Path: path, Single: single, ChangedAt: changed, Totals: catalog.Totals{Bytes: bytes, Files: files},
		}})
	}
	switch id {
	case photos:
		runs, _ := a.photoRuns(id) // what waits is first
		for _, r := range runs {
			for _, f := range r.folders {
				one := entry{Item: catalog.Item{ID: f.item, Path: f.path, ChangedAt: f.node.newest()}}
				one.Totals, _ = f.node.totals()
				all = append(all, one)
			}
		}
	case family:
		for _, y := range films() {
			add("/storage/movies/family/"+y.name, false, y.size*gb, 1, y.changed)
		}
		for i, size := range split(210*gb, 6460) {
			add(fmt.Sprintf("/storage/home/scans/scan-%04d.tif", i+1), true, size, 1, at(2026, time.December, 1, 12, 0).Add(-time.Duration(i)*9*time.Hour))
		}
		for i, size := range split(84*gb, 40) {
			add(fmt.Sprintf("/storage/projects/old-2015/project-%02d", i+1), false, size, 1, at(2015, time.December, 20, 12, 0).AddDate(0, 0, -8*i))
		}
	default:
		s := c.Statistics
		open := c.waiting.plus(c.later)
		made := shelf[id]
		root := c.Folders[0].Path
		place := func(n int) string {
			name := made.name(n)
			if len(made.folders) > 0 {
				name = path.Join(made.folders[n%len(made.folders)], name)
			}
			return path.Join(root, name)
		}
		sizes := append(split(open.bytes, open.items), split(s.Bytes-open.bytes, s.Items-open.items)...)
		// Each item has a file at least.
		files := append(split(open.files-open.items, open.items), split(s.Files-open.files-s.Items+open.items, s.Items-open.items)...)
		newest := on(19, 0)
		if c.laterSince != nil { // nothing is newer than what waits there for a decision
			newest = c.laterSince.Add(-7 * time.Hour)
		}
		for i, size := range sizes {
			add(place(i), made.single, size, files[i]+1, newest.AddDate(0, 0, -2*i))
		}
	}

	var writer *collection.Writer
	for _, j := range h.jobs {
		if j.Collection == id && j.Kind == collection.WriteJob && writer == nil {
			writer = &collection.Writer{Job: j.ID, Tape: j.Tapes[0], Begun: j.ItemsFixed}
		}
	}
	for i := range all {
		e := &all[i]
		switch n := int64(i); {
		case n < c.waiting.items:
			e.WaitingFiles, e.WaitingBytes, e.writer = e.Files, e.Bytes, writer
		case n < c.waiting.items+c.later.items:
			e.LaterFiles, e.LaterBytes, e.Later = e.Files, e.Bytes, true
		}
	}
	slices.SortStableFunc(all, func(a, b entry) int { return b.ChangedAt.Compare(a.ChangedAt) })
	return all
}

// split shares an amount among n things, so that they differ and add up to it.
func split(sum, n int64) []int64 {
	parts := make([]int64, n)
	weight := func(i int64) int64 { return 60 + i*37%83 }
	var weights, given int64
	for i := range n {
		weights += weight(i)
	}
	for i := range n {
		parts[i] = int64(float64(sum) * float64(weight(i)) / float64(weights))
		given += parts[i]
	}
	if n > 0 {
		parts[0] += sum - given
	}
	return parts
}

// choose returns the items as they would be with some changes, and whether each one is
// another one then.
func choose(all []entry, changes []collection.ItemChoice) (chosen []entry, changed []bool, err error) {
	chosen, changed = slices.Clone(all), make([]bool, len(all))
	for _, c := range changes {
		if c.Item != nil && !slices.ContainsFunc(all, func(e entry) bool { return e.ID == *c.Item }) {
			gone := fault.New(fault.Conflict, "An item of this choice is not there any more.")
			gone.Details = map[string]any{"items": []int64{*c.Item}}
			return nil, nil, gone
		}
		one := catalog.Choice{Later: c.To == collection.ItemsLater, Names: c.Names}
		if c.Item != nil {
			one.Item = *c.Item
		}
		if c.Path != nil {
			one.Folder = *c.Path
		}
		for i := range chosen {
			if e := &chosen[i]; e.Open() && !e.begun() && one.Covers(e.ID, e.Path) {
				e.Later = one.Later
			}
		}
	}
	for i := range chosen {
		if e := &chosen[i]; e.Later != all[i].Later {
			changed[i], e.writer = true, nil
			e.WaitingFiles, e.LaterFiles = e.LaterFiles, e.WaitingFiles
			e.WaitingBytes, e.LaterBytes = e.LaterBytes, e.WaitingBytes
		}
	}
	return chosen, changed, nil
}

// withChoice returns a collection that has a choice of items.
func (a *App) withChoice(id string) (*collected, error) {
	i := slices.IndexFunc(a.home.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		return nil, noCollection(id)
	}
	c := &a.home.collections[i]
	if c.Kind == collection.Snapshot {
		return nil, fault.New(fault.BadRequest, "%s is a collection of snapshots. A snapshot has everything, so there is nothing to choose.", c.Name)
	}
	return c, nil
}

// CollectionItems lists a folder as app.App does.
func (a *App) CollectionItems(_ context.Context, id string, filter collection.ItemFilter, page paging.Request) (paging.Page[collection.ItemEntry], error) {
	none := paging.Page[collection.ItemEntry]{}
	c, err := a.withChoice(id)
	if err != nil {
		return none, err
	}
	saved := a.items(id)
	all, changed, err := choose(saved, filter.If)
	if err != nil {
		return none, err
	}
	shown := func(i catalog.Item) bool {
		switch filter.Show {
		case catalog.ShowWaiting:
			return i.Open() && !i.Later
		case catalog.ShowLater:
			return i.Open() && i.Later
		case catalog.ShowOnTape:
			return !i.Open()
		case catalog.ShowAll:
			return true
		}
		return i.Open()
	}
	within := func(p string) bool { return filter.Folder == "" || strings.HasPrefix(p, filter.Folder+"/") }
	folders, items := map[string]*catalog.Folder{}, []collection.ItemEntry{}
	for _, f := range c.Folders {
		if filter.Folder == "" {
			folders[f.Path] = &catalog.Folder{Path: f.Path}
		}
	}
	inside := false
	for i, e := range all {
		if !within(e.Path) {
			continue
		}
		inside = true
		rest := strings.TrimPrefix(e.Path, filter.Folder+"/")
		name, _, further := strings.Cut(rest, "/")
		if filter.Names != "" {
			if !strings.Contains(strings.ToLower(path.Base(e.Path)), strings.ToLower(filter.Names)) {
				continue
			}
			further = false
		}
		if !further {
			if shown(saved[i].Item) {
				one := collection.ItemEntry{Path: e.Path, Item: &collection.Item{Item: e.Item, Path: e.Path, Collection: id, Writer: e.writer}, Changed: changed[i]}
				if e.begun() {
					one.Tape = e.writer.Tape
				}
				items = append(items, one)
			}
			continue
		}
		at := filter.Folder + "/" + name
		if filter.Folder == "" {
			at = c.Folders[slices.IndexFunc(c.Folders, func(f collection.Folder) bool { return strings.HasPrefix(e.Path, f.Path+"/") })].Path
		} else if !shown(saved[i].Item) && folders[at] == nil {
			continue
		}
		if folders[at] == nil {
			folders[at] = &catalog.Folder{Path: at}
		}
	}
	for _, e := range all {
		for at, f := range folders {
			if strings.HasPrefix(e.Path, at+"/") {
				count(f, e.Item)
			}
		}
	}
	if !inside && !slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Path == filter.Folder }) {
		return none, fault.New(fault.NotFound, "%s is no folder of %s.", filter.Folder, c.Name)
	}
	var entries []collection.ItemEntry
	if filter.Names == "" {
		for at, f := range folders {
			entries = append(entries, collection.ItemEntry{Path: at, Folder: f})
		}
		slices.SortFunc(entries, func(a, b collection.ItemEntry) int { return cmp.Compare(a.Path, b.Path) })
	}
	entries = append(entries, items...)

	// Nothing changes here, so the place in the list is as good as any other.
	type after struct{ N int }
	var from after
	if err := page.After(&from); err != nil {
		return none, err
	}
	from.N = min(from.N, len(entries))
	return paging.Cut(entries[from.N:], page.Limit, func(collection.ItemEntry) any { return after{from.N + page.Limit} }), nil
}

// count adds an item to the sums of a folder.
func count(f *catalog.Folder, i catalog.Item) {
	f.Items++
	f.Files += i.Files
	f.Bytes += i.Bytes
	f.WaitingBytes += i.WaitingBytes
	f.LaterBytes += i.LaterBytes
	if i.WaitingFiles > 0 {
		f.WaitingItems++
	}
	if i.LaterFiles > 0 {
		f.LaterItems++
	}
}

// PlanChoice says what a choice would give.
func (a *App) PlanChoice(_ context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error) {
	c, err := a.withChoice(id)
	if err != nil {
		return nil, err
	}
	if err := fault.CheckVersion(c.Version, request.Version); err != nil {
		return nil, err
	}
	all, changed, err := choose(a.items(id), request.Changes)
	if err != nil {
		return nil, err
	}
	choice := &collection.Choice{Version: c.Version, WasNow: c.waiting.bytes}
	for i, e := range all {
		if changed[i] {
			choice.Changed++
		}
		switch {
		case !e.Open():
		case e.Later:
			choice.Later.Items++
			choice.Later.Bytes += e.LaterBytes
		default:
			choice.Now.Items++
			choice.Now.Bytes += e.WaitingBytes
		}
	}
	in, tapes := planning.Input{Capacity: lto5}, map[int]string{}
	for _, v := range a.home.volumes(id) {
		if v.State == library.VolumePlanned {
			continue
		}
		in.Taken = append(in.Taken, v.Number)
		if v.State == library.VolumeOpen {
			tapes[v.Number] = v.Copies[0].Tape
			in.Open = append(in.Open, planning.Open{Number: v.Number, Capacity: v.Usage.Capacity, Free: v.Usage.Free})
		}
	}
	choice.Shares, choice.TapesNeeded = collection.ShareOut(in, choice.Now.Bytes)
	_, choice.TapesWere = collection.ShareOut(in, choice.WasNow)
	for i, s := range choice.Shares {
		choice.Shares[i].Tape = tapes[s.Volume]
	}
	for _, j := range a.home.jobs {
		switch {
		case j.Collection != id || j.Kind != collection.WriteJob || j.State != job.Queued:
		case choice.Now.Items == 0:
			choice.RemovedJobs = append(choice.RemovedJobs, j.ID)
			choice.Freed = append(choice.Freed, j.Tapes...)
		default:
			choice.Jobs = append(choice.Jobs, j.ID)
		}
	}
	return choice, nil
}

func (a *App) ChooseItems(context.Context, string, collection.ChoiceRequest) (*collection.Choice, error) {
	return nil, Refused()
}
