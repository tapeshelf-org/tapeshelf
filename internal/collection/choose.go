package collection

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file has the choice of the items that go on tape. docs/product.md, "Choosing what
// goes on tape", has the rules. The catalog keeps the choice of each item.

// WriteJob is the kind of the jobs that write what waits of a collection.
const WriteJob = "write"

// maxChoices limits the entries of one request. A folder or a whole collection is one entry.
const maxChoices = 1000

// ItemChoice is an entry of a choice. It has exactly one of Item, Path and All.
type ItemChoice struct {
	Item *int64
	Path *string // everything in a folder, absolute
	All  bool    // everything in the collection
	// Names leaves only the items of Path or All whose own name contains it.
	Names string
	To    string // ItemsNow or ItemsLater
}

// Choice is the result of a choice that is stored, or that could be.
type Choice struct {
	Version int64 // of the collection
	// Now is what waits, and Later what does not, of everything that no tape has.
	Now, Later catalog.ItemAmount
	WasNow     int64 // bytes of Now before
	// TapesNeeded is how many new tapes one copy of Now takes by its size, besides the open
	// volumes. It does not matter whether enough waits to begin a volume. It is nil if no
	// drive writes a new tape.
	TapesNeeded *int64
	// Jobs are those in the queue that follow the choice, and RemovedJobs those that have
	// nothing left to write.
	Jobs, RemovedJobs []int64
}

// Choose keeps items of a collection for later, or lets them go on tape, in the order of
// choices. version is the one of the collection that the user has seen, and every choice
// that changes something raises it. So two open pages do not overwrite each other. A scan
// does not raise it: a new item is no conflict, and a choice for a folder is also for those
// that are there since the page was loaded.
//
// With dryRun, nothing is stored, and the result is the same except for the version. Nobody
// who writes waits for that.
func (c *Collections) Choose(ctx context.Context, id string, version int64, choices []ItemChoice, tapes Tapes, dryRun bool) (*Choice, error) {
	wanted, err := c.toCatalog(choices)
	if err != nil {
		return nil, err
	}
	var result Choice
	changed := false
	choose := func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		if Kind(row.Kind) == Snapshot {
			return fault.New(fault.BadRequest, "%s is a collection of snapshots. A snapshot has everything, so there is nothing to choose.", row.Name)
		}
		if err := fault.CheckVersion(row.Version, version); err != nil {
			return err
		}
		for i, choice := range wanted {
			if choice.Item == 0 && choice.Folder != "" && !s.hasFolder(row.ID, choice.Folder) {
				return fault.Invalid(fmt.Sprintf("changes[%d].path", i), "is no folder of "+row.Name+".")
			}
		}
		before, err := s.tx.Chosen(row.ID)
		if err != nil {
			return err
		}
		after := catalog.Chosen{}
		if dryRun {
			after, err = s.tx.IfChosen(row.ID, wanted)
		} else if changed, err = s.tx.Choose(row.ID, wanted); err == nil {
			after, err = s.tx.Chosen(row.ID)
		}
		if err != nil {
			return err
		}
		if changed {
			row.Version++
			if err := s.tx.Set(row); err != nil {
				return err
			}
		}
		result = Choice{Version: row.Version, Now: after.Waiting, Later: after.Later, WasNow: before.Waiting.Bytes}
		in, _, err := s.planInput(row, tapes)
		if err != nil {
			return err
		}
		if in.Capacity > 0 {
			for _, v := range in.Open {
				after.Waiting.Bytes -= v.Free
			}
			result.TapesNeeded = new(in.TapesFor(max(after.Waiting.Bytes, 0)))
		}
		jobs, err := job.OfCollection(ctx, q, row.Slug)
		result.Jobs, result.RemovedJobs = followChoice(jobs, result.Now.Items)
		return err
	}
	if dryRun {
		err = c.store.ReadTx(ctx, choose)
	} else {
		err = c.store.WriteTx(ctx, choose)
	}
	if err != nil {
		return nil, err
	}
	if changed {
		c.publish(id)
	}
	return &result, nil
}

// followChoice says what a choice does to the unfinished jobs of a collection. One that
// writes what waits and has not begun follows it, because it makes the list of its items
// when it begins. If nothing is left for it, it has to leave the queue. One that has begun
// keeps its list, and the other kinds write nothing that waits.
//
// left is how many items wait that no job has in its list.
func followChoice(jobs []job.Unfinished, left int64) (follow, remove []int64) {
	for _, j := range jobs {
		switch {
		case j.Kind != WriteJob || j.Started:
		case left == 0:
			remove = append(remove, j.ID)
		default:
			follow = append(follow, j.ID)
		}
	}
	return follow, remove
}

// toCatalog checks the entries of a choice.
func (c *Collections) toCatalog(choices []ItemChoice) ([]catalog.Choice, error) {
	if len(choices) == 0 || len(choices) > maxChoices {
		return nil, fault.Invalid("changes", fmt.Sprintf("must have 1 to %d entries.", maxChoices))
	}
	wanted := make([]catalog.Choice, len(choices))
	for i, choice := range choices {
		invalid := func(field, reason string) error {
			return fault.Invalid(fmt.Sprintf("changes[%d]%s", i, field), reason)
		}
		to := &wanted[i]
		targets := 0
		if choice.All {
			targets++
		}
		if choice.Item != nil {
			targets++
			to.Item = *choice.Item
		}
		if choice.Path != nil {
			targets++
			folder, err := c.folders.Relative(*choice.Path)
			if err != nil || *choice.Path == "" {
				return nil, invalid(".path", "must be a folder in "+c.folders.Root+".")
			}
			to.Folder = folder
		}
		switch {
		case targets != 1:
			return nil, invalid("", "must have exactly one of item, path and all.")
		case choice.Item != nil && *choice.Item <= 0:
			return nil, invalid(".item", "must be the id of an item.")
		case choice.Item != nil && choice.Names != "":
			return nil, invalid(".q", "is only for path and all.")
		case !utf8.ValidString(choice.Names):
			return nil, invalid(".q", "must be text.")
		case choice.To != ItemsNow && choice.To != ItemsLater:
			return nil, invalid(".choice", "must be now or later.")
		}
		to.Names, to.Later = choice.Names, choice.To == ItemsLater
	}
	return wanted, nil
}

// hasFolder says whether a folder is one of a collection, or lies in one or above one.
func (s *state) hasFolder(collection int64, folder string) bool {
	return slices.ContainsFunc(s.sources, func(f catalog.Source) bool {
		return f.Collection == collection && (f.Path == folder || below(f.Path, folder) || below(folder, f.Path))
	})
}

// ItemFilter selects items of a collection.
type ItemFilter struct {
	// Folder is the one whose content is shown, absolute. With "" the list has the folders
	// of the collection.
	Folder string
	Show   catalog.Show // "" for catalog.ShowOpen
	// Names shows only items, also those further down, whose own name contains it.
	Names string
}

// ItemEntry is a folder that has items inside, or an item. One of them is nil.
type ItemEntry struct {
	Path   string // absolute
	Folder *catalog.Folder
	Item   *Item
}

// Items lists the items of a collection in one folder: first the folders that have items
// inside, then the items, the newest change first.
func (c *Collections) Items(ctx context.Context, id string, filter ItemFilter, page paging.Request) (result paging.Page[ItemEntry], err error) {
	if filter.Show == "" {
		filter.Show = catalog.ShowOpen
	}
	if !slices.Contains(catalog.Shows, filter.Show) {
		return result, fault.Invalid("show", "must be "+oneOf(catalog.Shows)+".")
	}
	var folder string
	if filter.Folder != "" {
		if folder, err = c.folders.Relative(filter.Folder); err != nil {
			return result, err
		}
	}
	err = c.viewFiles(ctx, func(v files) error {
		row, err := v.collection(id)
		if err != nil {
			return err
		}
		if folder != "" && !v.hasFolder(row.ID, folder) {
			return fault.New(fault.NotFound, "%s is no folder of %s.", filter.Folder, row.Name)
		}
		if folder == "" && filter.Names == "" {
			result, err = v.topFolders(row.ID, page)
			return err
		}
		found, err := v.tx.ItemsIn(row.ID, folder, filter.Show, filter.Names, page)
		if err != nil {
			return err
		}
		var list []catalog.Item
		for _, e := range found.Items {
			if e.Item != nil {
				list = append(list, *e.Item)
			}
		}
		items, err := v.items(list)
		if err != nil {
			return err
		}
		result = paging.Page[ItemEntry]{Items: make([]ItemEntry, len(found.Items)), Next: found.Next}
		for i, e := range found.Items {
			if e.Folder != nil {
				result.Items[i] = ItemEntry{Path: v.absolute(e.Folder.Path), Folder: e.Folder}
				continue
			}
			result.Items[i], items = ItemEntry{Path: items[0].Path, Item: &items[0]}, items[1:]
		}
		return nil
	})
	return result, err
}

// topFolders lists the folders of a collection, all of them whatever they have.
func (s *state) topFolders(collection int64, page paging.Request) (paging.Page[ItemEntry], error) {
	type afterSource struct {
		Source int64 `json:"source"`
	}
	var after afterSource
	if err := page.After(&after); err != nil {
		return paging.Page[ItemEntry]{}, err
	}
	var entries []ItemEntry
	ids := map[string]int64{}
	for _, source := range s.sources {
		if source.Collection != collection || source.ID <= after.Source {
			continue
		}
		folder, err := s.tx.FolderAt(collection, source.Path)
		if err != nil {
			return paging.Page[ItemEntry]{}, err
		}
		ids[source.Path] = source.ID
		entries = append(entries, ItemEntry{Path: s.absolute(folder.Path), Folder: &folder})
	}
	return paging.Cut(entries, page.Limit, func(e ItemEntry) any { return afterSource{ids[e.Folder.Path]} }), nil
}

// oneOf lists values for a message: "a, b or c".
func oneOf[T ~string](values []T) string {
	names := make([]string, len(values))
	for i, v := range values {
		names[i] = string(v)
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}
