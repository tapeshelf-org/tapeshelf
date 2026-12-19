package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file has the choice of what goes on tape. Items that are not kept for later wait for
// a tape as soon as they have something that no tape has. The column items.state is the
// definition of that, and everything that says what waits reads it or a total made from it.

// The values of items.state.
const (
	stateWaiting int64 = iota
	stateLater
	stateOnTape
	stateGone
)

// ItemAmount counts items and what no tape has of them.
type ItemAmount struct{ Items, Bytes int64 }

// Chosen says what becomes of everything in a collection that no tape has.
type Chosen struct {
	// Waiting goes on tape. Its bytes are Totals.WaitingBytes.
	Waiting, Later ItemAmount
}

// Choice changes what becomes of some items. One that is completely on tape is left alone,
// and so is one that a job is writing: that job has its list already.
type Choice struct {
	Later bool
	// Item is the one that it is for. With 0, it is for every item that is the Folder or
	// below it, where "" is the whole collection.
	Item   int64
	Folder string
	// Names leaves only the items of Folder whose own name contains it, whatever the case of
	// the letters is.
	Names string
}

// Covers says whether a choice is for an item, without the changes of any other one.
func (c Choice) Covers(item int64, path string) bool {
	if c.Item != 0 {
		return c.Item == item
	}
	_, name := split(path)
	return (c.Folder == "" || path == c.Folder || strings.HasPrefix(path, c.Folder+"/")) &&
		strings.Contains(strings.ToLower(name), strings.ToLower(c.Names))
}

// Outcome is what becomes of a collection with some choices.
type Outcome struct {
	Chosen
	Changed int64    // items that were later and go on tape, or the other way round
	Folders []Chosen // of the folders that somebody asked for, in their order
}

// resolved is a Choice with the numbers of what it is for: a directory, or some items.
type resolved struct {
	later bool
	dir   int64
	items []store.NamedItem
}

// resolve finds the items of choices. It does not depend on what else the choices change,
// because they never change a name. A folder without files in the catalog has no items.
func (t Tx) resolve(collection int64, choices []Choice) ([]resolved, error) {
	// What comes before a choice for everything does not matter.
	for i, c := range slices.Backward(choices) {
		if c.Item == 0 && c.Folder == "" && c.Names == "" {
			choices = choices[i:]
			break
		}
	}
	var all []resolved
	var gone []int64
	for _, c := range choices {
		one := resolved{later: c.Later}
		if c.Item != 0 {
			row, err := t.q.GetItem(t.ctx, c.Item)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err != nil || row.CollectionID != collection || row.State == stateGone {
				gone = append(gone, c.Item)
				continue
			}
			one.items = []store.NamedItem{{ID: row.ID, State: row.State, Dir: row.DirID, Bytes: row.UnsavedBytes}}
		} else {
			dir, err := findDir(t.ctx, t.q, collection, c.Folder)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if one.dir = dir.ID; c.Names != "" {
				one.dir = 0
				err = t.itemsNamed(dir.ID, c.Names, func(i store.NamedItem) { one.items = append(one.items, i) })
				if err != nil {
					return nil, err
				}
			}
		}
		// Many single items come one after the other, when somebody ticks them one by one.
		if last := len(all) - 1; last >= 0 && one.dir == 0 && all[last].dir == 0 && all[last].later == one.later {
			all[last].items = append(all[last].items, one.items...)
			continue
		}
		all = append(all, one)
	}
	if len(gone) > 0 {
		f := fault.New(fault.Conflict, "An item of this choice is not there any more, so nothing was changed. Load the list again.")
		f.Details = map[string]any{"items": distinct(gone)}
		return nil, f
	}
	return all, nil
}

// itemsNamed calls visit for the items below a directory whose own name contains a text.
func (t Tx) itemsNamed(dir int64, names string, visit func(store.NamedItem)) error {
	names = strings.ToLower(names)
	return store.ItemsBelow(t.ctx, t.q, dir, func(i store.NamedItem) {
		if strings.Contains(strings.ToLower(i.Name), names) {
			visit(i)
		}
	})
}

// Choose stores choices for items of a collection, one after the other, and returns whether
// anything has changed.
func (t Tx) Choose(collection int64, choices []Choice) (changed bool, err error) {
	all, err := t.resolve(collection, choices)
	if err != nil {
		return false, err
	}
	for _, c := range all {
		which := store.Items{Below: c.dir}
		for _, i := range c.items {
			which.IDs = append(which.IDs, i.ID)
		}
		n, err := store.Choose(t.ctx, t.q, c.later, which)
		if err != nil {
			return false, err
		}
		changed = changed || n > 0
	}
	return changed, nil
}

// DropChoices lets everything in a collection wait, for a kind that has no choice.
func (t Tx) DropChoices(collection int64) error {
	root, err := t.q.GetRootDir(t.ctx, collection)
	if err != nil {
		return err
	}
	return store.DropChoices(t.ctx, t.q, collection, root.ID)
}

// InWriting returns how many of the waiting items of a collection a job is writing.
func (t Tx) InWriting(collection int64) (int64, error) {
	rows, err := t.q.ListItemsInWriting(t.ctx, collection)
	return int64(len(rows)), err
}

// Chosen returns what the choice of a collection is, with all changes of the transaction.
func (t Tx) Chosen(collection int64) (Chosen, error) {
	root, err := t.q.GetRootDir(t.ctx, collection)
	return chosenOf(root), err
}

func chosenOf(dir gen.Dir) Chosen {
	return Chosen{ItemAmount{dir.WaitingItems, dir.WaitingBytes}, ItemAmount{dir.LaterItems, dir.LaterBytes}}
}

// IfChosen returns what Chosen would be after Choose, and changes nothing. So it needs no
// write transaction, and nobody waits for it.
//
// A folder has its totals, so this reads a few rows for each choice, each folder and each
// item that a job is writing, not all items. The last choice for a folder or an item
// decides, and what lies in another folder of the choices counts there. Files that are in
// no item yet count with their folder. There are none, except in an old catalog before
// Arrange has gone through it.
//
// folders are those for which the result has the same. One that the catalog does not know
// has nothing.
func (t Tx) IfChosen(collection int64, choices []Choice, folders ...string) (Outcome, error) {
	result := Outcome{Folders: make([]Chosen, len(folders))}
	all, err := t.resolve(collection, choices)
	if err != nil {
		return Outcome{}, err
	}
	root, err := t.q.GetRootDir(t.ctx, collection)
	if err != nil {
		return Outcome{}, err
	}
	dirs, items := map[int64]int{root.ID: -1}, map[int64]int{} // the last choice for each, by its place in all
	named := map[int64]store.NamedItem{}
	start := []int64{root.ID}
	writing, err := t.q.ListItemsInWriting(t.ctx, collection)
	if err != nil {
		return Outcome{}, err
	}
	for _, i := range writing {
		// No choice counts for it.
		items[i.ID], named[i.ID] = -1, store.NamedItem{ID: i.ID, State: stateWaiting, Dir: i.DirID, Bytes: i.UnsavedBytes}
		start = append(start, i.DirID)
	}
	for at, c := range all {
		if c.dir != 0 {
			dirs[c.dir] = at
			start = append(start, c.dir)
		}
		for _, i := range c.items {
			if items[i.ID] < 0 {
				continue
			}
			items[i.ID], named[i.ID] = at, i
			start = append(start, i.Dir)
		}
	}
	asked := map[int64][]int{} // the places in folders
	for at, path := range folders {
		dir, err := findDir(t.ctx, t.q, collection, path)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return Outcome{}, err
		}
		if _, ok := dirs[dir.ID]; !ok {
			dirs[dir.ID] = -1
			start = append(start, dir.ID)
		}
		asked[dir.ID] = append(asked[dir.ID], at)
	}
	above := map[int64]int64{}
	for part := range slices.Chunk(distinct(start), atOnce) {
		rows, err := t.q.ListDirParents(t.ctx, part)
		if err != nil {
			return Outcome{}, err
		}
		for _, r := range rows {
			above[r.ID] = r.ParentID
		}
	}
	// region returns the nearest folder, of the choices or asked for, that contains a directory.
	region := func(dir int64) int64 {
		for dir != root.ID {
			if _, ok := dirs[dir]; ok {
				break
			}
			dir = above[dir]
		}
		return dir
	}
	// around calls visit for that folder and for those that contain it, up to the root.
	around := func(dir int64, visit func(int64)) {
		for dir = region(dir); ; dir = region(above[dir]) {
			if visit(dir); dir == root.ID {
				return
			}
		}
	}

	// count adds what is in a directory to the results.
	count := func(dir int64, amount Chosen) {
		result.Chosen.add(amount)
		around(dir, func(d int64) {
			for _, at := range asked[d] {
				result.Folders[at].add(amount)
			}
		})
	}
	// add counts what is in a directory, after the last choice for it.
	add := func(dir int64, at int, amount Chosen) {
		around(dir, func(d int64) { at = max(at, dirs[d]) })
		if at >= 0 {
			sum := ItemAmount{amount.Waiting.Items + amount.Later.Items, amount.Waiting.Bytes + amount.Later.Bytes}
			if all[at].later {
				result.Changed += amount.Waiting.Items
				amount = Chosen{Later: sum}
			} else {
				result.Changed += amount.Later.Items
				amount = Chosen{Waiting: sum}
			}
		}
		count(dir, amount)
	}
	rest := map[int64]Chosen{} // of each folder, without what is in another one or named
	take := func(dir int64, amount Chosen) {
		r := rest[dir]
		r.Waiting.add(amount.Waiting, -1)
		r.Later.add(amount.Later, -1)
		rest[dir] = r
	}
	for dir := range dirs {
		row, err := t.q.GetDir(t.ctx, dir)
		if err != nil {
			return Outcome{}, err
		}
		amount := chosenOf(row)
		if items, err := t.q.ListItemsAround(t.ctx, value(row.ParentID)); err != nil {
			return Outcome{}, err
		} else if len(items) > 0 {
			// Files of that item count with it, and not with a folder inside it.
			sum, err := t.q.SumItemsBelow(t.ctx, dir)
			if err != nil {
				return Outcome{}, err
			}
			amount.Waiting.Bytes, amount.Later.Bytes = sum.WaitingBytes, sum.LaterBytes
		}
		r := rest[dir]
		r.add(amount)
		rest[dir] = r
		if dir != root.ID {
			take(region(above[dir]), amount)
		}
	}
	for id, at := range items {
		i, amount := named[id], Chosen{}
		switch one := (ItemAmount{1, i.Bytes}); i.State {
		case stateWaiting:
			amount.Waiting = one
		case stateLater:
			amount.Later = one
		}
		take(region(i.Dir), amount)
		if at < 0 {
			count(i.Dir, amount) // as it is
		} else {
			add(i.Dir, at, amount)
		}
	}
	for dir, amount := range rest {
		add(dir, -1, amount)
	}
	return result, nil
}

func (c *Chosen) add(other Chosen) {
	c.Waiting.add(other.Waiting, 1)
	c.Later.add(other.Later, 1)
}

func (a *ItemAmount) add(b ItemAmount, sign int64) {
	a.Items += sign * b.Items
	a.Bytes += sign * b.Bytes
}

// FolderAt returns a folder of a collection with its totals. They are 0 if the collection
// never had a file there.
func (t Tx) FolderAt(collection int64, path string) (Folder, error) {
	dir, err := findDir(t.ctx, t.q, collection, path)
	return toFolder(dir, path), ignoreMissing(err)
}

// newItems makes items that are new, and gives each the choice that its files had.
type newItems struct {
	later bool // what an item is whose files were in none
	// madeBy is the scan that makes the items, or 0. Files can be moved into them until it
	// ends.
	madeBy int64
	// from has the choice of the items from which an item got files: true if one of them is
	// kept for later.
	from map[int64]bool

	plain *bool          // nothing in the collection is kept for later, so nobody has to look
	was   map[int64]bool // for replaces: whether an item is kept for later
}

// itemIn returns the item that is a directory, or with a name a file in it, and creates
// it if it is new.
func (n *newItems) itemIn(ctx context.Context, q *gen.Queries, collection, dir int64, name string) (int64, error) {
	found, err := q.FindItem(ctx, gen.FindItemParams{DirID: dir, Name: name})
	if !errors.Is(err, sql.ErrNoRows) {
		return found.ID, err
	}
	later, err := n.choice(ctx, q, collection, dir, name)
	if err != nil {
		return 0, err
	}
	return q.AddItem(ctx, gen.AddItemParams{Dir: dir, Name: name, Later: number(later), MadeBy: pointer(n.madeBy)})
}

// rebuilt is itemIn for an item that gets files which were in others. If it has none now, it
// is as good as new, whatever it was long ago.
func (n *newItems) rebuilt(ctx context.Context, q *gen.Queries, collection int64, at ItemPlace) (int64, error) {
	found, err := q.FindItem(ctx, gen.FindItemParams{DirID: at.Folder, Name: at.Name})
	if errors.Is(err, sql.ErrNoRows) {
		return n.itemIn(ctx, q, collection, at.Folder, at.Name)
	}
	if err == nil && found.State == stateGone {
		n.from[found.ID], err = n.choice(ctx, q, collection, at.Folder, at.Name)
	}
	return found.ID, err
}

// choice returns the choice for an item that is new at a place. An item that is cut out of a
// larger one or made of smaller ones is later if one of them was, because nothing that the
// user holds back may go on tape by itself.
func (n *newItems) choice(ctx context.Context, q *gen.Queries, collection, dir int64, name string) (bool, error) {
	if n.plain == nil {
		root, err := q.GetRootDir(ctx, collection)
		if err != nil {
			return false, err
		}
		n.plain = new(!n.later && root.LaterItems == 0)
	}
	if *n.plain {
		return false, nil
	}
	around, err := q.ListItemsAround(ctx, dir)
	if err != nil {
		return false, err
	}
	if len(around) > 0 {
		nearest := slices.MinFunc(around, func(a, b gen.ListItemsAroundRow) int { return cmp.Compare(a.Depth, b.Depth) })
		if nearest.Written == 0 {
			return nearest.Later != 0, nil
		}
	}
	if name != "" {
		return n.later, nil
	}
	inside, err := q.FindItemInside(ctx, dir)
	if err != nil || inside < 0 {
		return n.later, err
	}
	return inside != 0, nil
}

// comesFrom notes that a scan found a file in an item that was in another one before. The
// choice goes with it if the scan has made the item. Otherwise the file belongs to the item
// of its new place, which keeps its own.
func (n *newItems) comesFrom(ctx context.Context, q *gen.Queries, item, before int64) error {
	if n.from[item] || item == before || item == 0 {
		return nil
	}
	rows, err := q.ListItemsByID(ctx, []int64{item, before})
	if err != nil || len(rows) < 2 {
		return err
	}
	if rows[0].ID != item {
		rows[0], rows[1] = rows[1], rows[0]
	}
	if made := n.madeBy != 0 && value(rows[0].MadeBy) == n.madeBy; made && rows[0].Later+rows[1].Later > 0 {
		n.from[item] = rows[1].Later != 0
	}
	return nil
}

// replaces notes that an item gets files that were in another one, and stay there if a tape
// has something of that.
func (n *newItems) replaces(ctx context.Context, q *gen.Queries, item, before int64) error {
	later, known := n.was[before]
	if !known {
		row, err := q.GetItem(ctx, before)
		if err = ignoreMissing(err); err != nil {
			return err
		}
		if n.was == nil {
			n.was = map[int64]bool{}
		}
		later = row.Later != 0 && row.Written == 0
		n.was[before] = later
	}
	if later {
		n.from[item] = true
	}
	return nil
}

// inherit stores the choices that new items take over.
func (n *newItems) inherit(ctx context.Context, q *gen.Queries) error {
	for _, later := range []bool{true, false} {
		which := store.Items{Idle: true}
		for item, so := range n.from {
			if so == later {
				which.IDs = append(which.IDs, item)
			}
		}
		if len(which.IDs) == 0 {
			continue
		}
		if _, err := store.Choose(ctx, q, later, which); err != nil {
			return err
		}
		// One that takes over "later" keeps it. Otherwise the scan can still find a file of
		// an item that is.
		made := n.madeBy
		if later {
			made = 0
		}
		for _, item := range which.IDs {
			if err := q.SetItemMadeBy(ctx, gen.SetItemMadeByParams{MadeBy: pointer(made), ID: item}); err != nil {
				return err
			}
		}
	}
	return nil
}

// Show selects items of a list.
type Show string

const (
	// ShowOpen are the items with something that no tape has, whatever their choice is.
	ShowOpen    Show = "not_on_tape"
	ShowWaiting Show = "waiting"
	ShowLater   Show = "later"
	ShowOnTape  Show = "on_tape"
	ShowAll     Show = "all"
)

// shows has the values of items.state that each one has.
var shows = map[Show][4]bool{
	ShowOpen:    {stateWaiting: true, stateLater: true},
	ShowWaiting: {stateWaiting: true},
	ShowLater:   {stateLater: true},
	ShowOnTape:  {stateOnTape: true},
	ShowAll:     {stateWaiting: true, stateLater: true, stateOnTape: true},
}

// Shows has all values of Show, the default first.
var Shows = []Show{ShowOpen, ShowWaiting, ShowLater, ShowOnTape, ShowAll}

// ItemEntry is an entry of the list of items: a folder that has items inside, or an item.
type ItemEntry struct {
	Folder *Folder
	Item   *Item
}

// afterEntry is a position in the list of items: after a folder, or after an item.
type afterEntry struct {
	// List has the folder and the filters. A cursor means nothing in a list with others.
	List    string `json:"list"`
	Folder  []byte `json:"above,omitempty"`
	Changed int64  `json:"changed,omitempty"`
	ID      int64  `json:"id,omitempty"`
}

// ItemsIn lists what a folder of a collection has: first the folders that have items inside,
// by name, then the items, the newest change first. A folder that is an item and has others
// inside comes as both. With names, the list has only items, but also those further down,
// whose own name contains it. These are the items of a Choice with the same Folder and Names.
func (t Tx) ItemsIn(collection int64, folder string, show Show, names string, page paging.Request) (paging.Page[ItemEntry], error) {
	none := paging.Page[ItemEntry]{}
	after := afterEntry{Changed: math.MaxInt64, ID: math.MaxInt64}
	if err := page.After(&after); err != nil {
		return none, err
	}
	list := fmt.Sprintf("%s %q %q", show, folder, names) // %q, because JSON replaces bytes that are not UTF-8
	if page.Cursor != "" && after.List != list {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if err != nil {
		return none, ignoreMissing(err)
	}
	shown, count := shows[show], page.Limit+1
	var entries []ItemEntry
	if names == "" && (page.Cursor == "" || after.Folder != nil) {
		rows, err := t.q.ListDirsAboveItems(t.ctx, gen.ListDirsAboveItemsParams{
			Parent: &dir.ID, After: string(after.Folder), Count: int64(count),
			Waiting: number(shown[stateWaiting]), Later: number(shown[stateLater]), OnTape: number(shown[stateOnTape]),
		})
		if err != nil {
			return none, err
		}
		for _, r := range rows {
			entries = append(entries, ItemEntry{Folder: new(toFolder(r, join(folder, r.Name)))})
		}
		after.Changed, after.ID = math.MaxInt64, math.MaxInt64
	}
	var rows []gen.Item
	if names != "" {
		rows, err = t.newestNamed(dir.ID, shown, names, after, count)
	} else if len(entries) < count {
		rows, err = t.newestIn(dir, shown, after, count-len(entries))
	}
	if err != nil {
		return none, err
	}
	items, err := toItems(t.ctx, t.q, rows)
	if err != nil {
		return none, err
	}
	changed := make(map[int64]int64, len(rows))
	for i, r := range rows {
		entries = append(entries, ItemEntry{Item: &items[i]})
		changed[r.ID] = r.Changed
	}
	return paging.Cut(entries, page.Limit, func(e ItemEntry) any {
		if e.Folder != nil {
			return afterEntry{List: list, Folder: []byte(e.Folder.Name)}
		}
		return afterEntry{List: list, Changed: changed[e.Item.ID], ID: e.Item.ID}
	}), nil
}

// newestIn returns the items directly in a folder.
func (t Tx) newestIn(dir gen.Dir, shown [4]bool, after afterEntry, count int) ([]gen.Item, error) {
	// The index does not know the states, so this would read all items of a large folder to
	// find that there is none.
	if !(shown[stateWaiting] && dir.WaitingItems > 0 || shown[stateLater] && dir.LaterItems > 0 ||
		shown[stateOnTape] && dir.Items > dir.WaitingItems+dir.LaterItems) {
		return nil, nil
	}
	return t.q.ListItemsInFolder(t.ctx, gen.ListItemsInFolderParams{
		Folder: dir.ID, Changed: after.Changed, ID: after.ID, Count: int64(count),
		Waiting: number(shown[stateWaiting]), Later: number(shown[stateLater]), OnTape: number(shown[stateOnTape]),
	})
}

// newestNamed goes through all items below a folder, which takes about a second for a
// million, and keeps those of one page.
func (t Tx) newestNamed(dir int64, shown [4]bool, names string, after afterEntry, count int) ([]gen.Item, error) {
	var found []store.NamedItem
	newest := func() {
		slices.SortFunc(found, func(a, b store.NamedItem) int {
			return cmp.Or(cmp.Compare(b.Changed, a.Changed), cmp.Compare(b.ID, a.ID))
		})
		found = found[:min(count, len(found))]
	}
	err := t.itemsNamed(dir, names, func(i store.NamedItem) {
		if !shown[i.State] || cmp.Or(cmp.Compare(i.Changed, after.Changed), cmp.Compare(i.ID, after.ID)) >= 0 {
			return
		}
		if found = append(found, i); len(found) >= 4*count {
			newest()
		}
	})
	if newest(); err != nil || len(found) == 0 {
		return nil, err
	}
	place := make(map[int64]int, len(found))
	ids := make([]int64, len(found))
	for at, i := range found {
		place[i.ID], ids[at] = at, i.ID
	}
	rows, err := t.q.ListItemsByID(t.ctx, ids)
	slices.SortFunc(rows, func(a, b gen.Item) int { return place[a.ID] - place[b.ID] })
	return rows, err
}
