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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file has the choice of the items that go on tape. docs/product.md, "Choosing what
// goes on tape", has the rules. The catalog keeps the choice of each item.

// WriteJob is the kind of the jobs that write what waits of a collection.
const WriteJob = "write"

// MoveJob is the kind of the jobs that bring a collection to tapes of a newer generation.
const MoveJob = "migrate"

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

// ChoiceRequest is what somebody chooses, based on a version of the collection.
type ChoiceRequest struct {
	Version int64
	Changes []ItemChoice // one after the other
	// NewItems is the new ArchiveSettings.NewItems, or "" if it stays.
	NewItems string
}

// Choice is the result of a choice that is stored, or that could be.
type Choice struct {
	Version int64 // of the collection
	// Now is what waits, and Later what does not, of everything that no tape has.
	Now, Later catalog.ItemAmount
	WasNow     int64 // bytes of Now before
	// Changed is how many items were later and go on tape now, or the other way round.
	Changed int64
	// TapesNeeded is how many new tapes one copy of Now takes by its size, besides the open
	// volumes. It does not matter whether enough waits to begin a volume. It is nil if no
	// drive writes a new tape. TapesWere is the same before.
	TapesNeeded, TapesWere *int64
	// Shares is where Now goes by its size: what fits on the open volumes, then new ones.
	// There are at most maxShares.
	Shares []Share
	// Jobs are those that follow the choice, because they have not begun to write, and
	// RemovedJobs those that have nothing left to write.
	Jobs, RemovedJobs []int64
	// Freed are the numbers of new tapes that RemovedJobs have reserved.
	Freed []string
}

// Share is the part of a choice that goes on one volume.
type Share struct {
	Volume int    // its number
	First  int    // that of library.Volume
	Tape   string // "" for a new one
	// Capacity is that of the tape. Used is what the volume has already, and Added what the
	// choice adds.
	Capacity, Used, Added int64
}

// Volumes is library.Volume.Numbers.
func (s Share) Volumes() string {
	return library.Tape{FirstVolume: s.First, Volume: s.Volume}.Volumes()
}

// maxShares is more than somebody reads, and less than a mistake with the sizes gives.
const maxShares = 100

// Choose keeps items of a collection for later, or lets them go on tape, in the order of
// the changes. The version is the one that the user has seen, and every choice that changes
// something raises it. So two open pages do not overwrite each other. A scan does not raise
// it: a new item is no conflict, and a choice for a folder is also for those that are there
// since the page was loaded.
//
// With dryRun, nothing is stored, and the result is the same except for the version. Nobody
// who writes waits for that. Without changes it says how it is.
func (c *Collections) Choose(ctx context.Context, id string, request ChoiceRequest, tapes Tapes, dryRun bool) (*Choice, error) {
	if len(request.Changes) == 0 && request.NewItems == "" && !dryRun {
		return nil, fault.Invalid("changes", "must have an entry.")
	}
	wanted, err := c.toCatalog(request.Changes)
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
		if err := fault.CheckVersion(row.Version, request.Version); err != nil {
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
		after, err := s.tx.IfChosen(row.ID, wanted)
		if err != nil {
			return err
		}
		settings, err := withNewItems(row, request.NewItems)
		if err != nil {
			return err
		}
		if !dryRun {
			if changed, err = s.tx.Choose(row.ID, wanted); err != nil {
				return err
			}
			changed = changed || row.Settings != settings
			if after.Chosen, err = s.tx.Chosen(row.ID); err != nil {
				return err
			}
		}
		if changed {
			row.Version++
			row.Settings = settings
			if err := s.tx.Set(row); err != nil {
				return err
			}
			// Somebody has looked at what goes on tape, so it can start by itself again.
			if err := s.tx.DropHold(row.ID); err != nil {
				return err
			}
		}
		result = Choice{
			Version: row.Version, Now: after.Waiting, Later: after.Later,
			WasNow: before.Waiting.Bytes, Changed: after.Changed,
		}
		in, _, err := s.planInput(row, tapes)
		if err != nil {
			return err
		}
		result.Shares, result.TapesNeeded = ShareOut(in, after.Waiting.Bytes)
		_, result.TapesWere = ShareOut(in, before.Waiting.Bytes)
		for i, share := range result.Shares {
			result.Shares[i].Tape = s.tapeOf(row, share.Volume)
		}
		jobs, err := job.OfCollection(ctx, q, row.Slug)
		if err != nil {
			return err
		}
		writing, err := s.tx.InWriting(row.ID)
		if err != nil {
			return err
		}
		result.Jobs, result.RemovedJobs = followChoice(jobs, result.Now.Items-writing)
		for _, j := range jobs {
			if slices.Contains(result.RemovedJobs, j.ID) {
				result.Freed = append(result.Freed, slices.DeleteFunc(slices.Clone(j.Tapes), s.isWritten)...)
			}
		}
		return nil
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

// withNewItems returns the settings of a collection with another choice for new items, or as
// they are if that is "".
func withNewItems(row catalog.Collection, newItems string) (string, error) {
	if newItems == "" {
		return row.Settings, nil
	}
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return "", err
	}
	err = settings.apply(Kind(row.Kind), Changes{Archive: &ArchiveChanges{NewItems: &newItems}})
	return settings.encode(), err
}

// ShareOut says by the size alone on which volumes a content goes, and how many new tapes it
// takes. That is nil if no drive writes a new tape. It does not know the tapes.
func ShareOut(in plan.Input, bytes int64) (shares []Share, tapes *int64) {
	add := func(s Share, room int64) {
		s.Added = min(bytes, room)
		bytes -= s.Added
		shares = append(shares, s)
	}
	for _, v := range in.Open {
		if bytes > 0 && v.Free > 0 {
			add(Share{Volume: v.Number, First: v.First, Capacity: v.Capacity, Used: v.Capacity - v.Free}, v.Free)
		}
	}
	if in.Capacity == 0 {
		return shares, nil
	}
	tapes = new(in.TapesFor(bytes))
	for number := 1; bytes > 0 && in.Room() > 0 && len(shares) < maxShares; number++ {
		if !slices.Contains(in.Taken, number) {
			add(Share{Volume: number, Capacity: in.Capacity}, in.Room())
		}
	}
	return shares, tapes
}

// tapeOf returns the tape of a volume that is open, or "".
func (s *state) tapeOf(row catalog.Collection, number int) string {
	for _, v := range s.volumes {
		if v.Collection == row.Slug && v.Number == number && v.State == library.VolumeOpen {
			return v.Copies[0].Tape
		}
	}
	return ""
}

// isWritten says whether the number of a tape belongs to one that a volume has.
func (s *state) isWritten(tape string) bool {
	return slices.ContainsFunc(s.volumes, func(v library.Volume) bool {
		return v.State != library.VolumePlanned && slices.ContainsFunc(v.Copies, func(c library.Copy) bool { return c.Tape == tape })
	})
}

// followChoice says what a choice does to the unfinished jobs of a collection. One that
// writes what waits and has not made its list yet follows it, also if it waits for its tape
// already. If nothing is left for it, it has to leave the queue. One with a list keeps that,
// and the other kinds write nothing that waits.
//
// left is how many items wait that no job is writing.
func followChoice(jobs []job.Unfinished, left int64) (follow, remove []int64) {
	for _, j := range jobs {
		switch {
		case j.Kind != WriteJob || j.ItemsFixed:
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
	if len(choices) > maxChoices {
		return nil, fault.Invalid("changes", fmt.Sprintf("must have at most %d entries.", maxChoices))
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
	// If has changes that nobody has saved yet. Every entry is as it would be with them, but
	// the list has the same ones, so nothing goes out of sight while somebody chooses.
	If []ItemChoice
}

// ItemEntry is a folder that has items inside, or an item. One of them is nil.
type ItemEntry struct {
	Path   string // absolute
	Folder *catalog.Folder
	Item   *Item
	// Changed says about an item that ItemFilter.If changes it.
	Changed bool
	// Tape is the one on which a job writes the item just now, or "". That job has made its
	// list, so no choice changes it.
	Tape string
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
	changes, err := c.toCatalog(filter.If)
	if err != nil {
		return result, err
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
			if result, err = v.topFolders(row.ID, page); err != nil {
				return err
			}
			return v.ifChosen(row.ID, changes, result.Items)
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
			if item := result.Items[i].Item; item.Open() && item.Writer != nil && item.Writer.Begun {
				result.Items[i].Tape = item.Writer.Tape
			}
		}
		return v.ifChosen(row.ID, changes, result.Items)
	})
	return result, err
}

// ifChosen shows entries as they would be with some choices.
func (s *state) ifChosen(collection int64, choices []catalog.Choice, entries []ItemEntry) error {
	if len(choices) == 0 {
		return nil
	}
	var folders []string
	for i, e := range entries {
		if e.Folder != nil {
			folders = append(folders, e.Folder.Path)
			continue
		}
		if e.Tape != "" {
			continue
		}
		later := e.Item.Later
		for _, c := range choices {
			if c.Covers(e.Item.ID, e.Item.Item.Path) { // as the catalog has it
				later = c.Later
			}
		}
		if item := *e.Item; item.Open() && item.Later != later {
			item.Later, item.Writer = later, nil // whatever that job takes then
			item.WaitingFiles, item.LaterFiles = item.LaterFiles, item.WaitingFiles
			item.WaitingBytes, item.LaterBytes = item.LaterBytes, item.WaitingBytes
			entries[i].Item, entries[i].Changed = &item, true
		}
	}
	after, err := s.tx.IfChosen(collection, choices, folders...)
	if err != nil {
		return err
	}
	for i, e := range entries {
		if e.Folder == nil {
			continue
		}
		folder, chosen := *e.Folder, after.Folders[0]
		after.Folders = after.Folders[1:]
		folder.WaitingItems, folder.WaitingBytes = chosen.Waiting.Items, chosen.Waiting.Bytes
		folder.LaterItems, folder.LaterBytes = chosen.Later.Items, chosen.Later.Bytes
		entries[i].Folder = &folder
	}
	return nil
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
