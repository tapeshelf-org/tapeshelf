package collection

import (
	"cmp"
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file collects what the package plan needs to know about a collection. The rules are
// there.

// Tapes says what can be written now. It follows from the drives.
type Tapes struct {
	// New is the generation of a new tape, or 0 if no drive writes one.
	New tape.Generation
	// Capacity is that of the volume on a new tape, if somebody has asked the tape. 0 means
	// that the generation has to do.
	Capacity int64
	// Append says whether something can be added to a volume on a tape of a generation. nil
	// means that nothing can.
	Append func(tape.Generation) bool
	// Usage is what the mounted volume says by itself, by its number. It takes the place of
	// what the registry has.
	Usage map[int]tape.Usage
	// Blank is how many blank tapes are in the drives.
	Blank int
	// Leave are items that cannot be written now, for example because they cannot be read.
	// The plan is made without them.
	Leave []int64
	// Snapshot is there if a job asks that takes a snapshot.
	Snapshot *SnapshotWork
}

// Planned is a collection with the plan for what waits of it.
type Planned struct {
	Collection Collection
	Plan       plan.Plan
	// Volumes are those of the collection, with those that are only planned.
	Volumes []PlannedVolume
	// TooLarge are the items of Plan.TooLarge with their paths, at most maxTooLarge.
	TooLarge []TooLargeItem
	// Snapshot is there if the plan is for one. Then the plan has one item, without a number,
	// for everything that has to be written.
	Snapshot *PlannedSnapshot
}

// PlannedVolume is a volume with what the plan adds to it.
type PlannedVolume struct {
	library.Volume
	Adds    int64 // bytes of content
	Missing int64 // how much more has to wait before that is written by itself, or 0
}

// TooLargeItem is an item that no tape has room for.
type TooLargeItem struct {
	Path string // absolute
	plan.TooLarge
}

const (
	maxTooLarge = 100
	// planAtOnce is how many items are read in one transaction. It takes about 30 ms.
	planAtOnce = 20_000
)

// Plan says on which volumes everything goes that waits of a collection. With force, a new
// volume begins however little waits: "Start now anyway".
//
// A stopped collection has nothing to plan, and neither has one for Later without force. One of
// snapshots has something only with Tapes.Snapshot, see planSnapshot. A job calls ArrangeFor
// first, then this, and takes the first volume that starts. Then it asks again for the next one.
//
// It reads a row for each item that waits, but no files.
func (c *Collections) Plan(ctx context.Context, id string, tapes Tapes, force bool) (*Planned, error) {
	result := &Planned{}
	var row catalog.Collection
	var rules ItemRules
	var in plan.Input
	var open map[int64]int
	var chain newestChain
	err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		var s *state
		if s, row, err = c.one(ctx, q, id); err != nil {
			return err
		}
		view, err := s.view(row)
		if err != nil {
			return err
		}
		result.Collection, rules = *view, view.Settings.Items()
		if in, open, err = s.planInput(row, tapes); err == nil && Kind(row.Kind) == Snapshot {
			var own []library.Tape
			if own, err = s.tapesOfCopy(row, tapes.Snapshot.copy()); err == nil {
				chain, err = s.newestChain(row, tapes, own)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	in.Force = in.Force || force
	state, kind := State(row.State), Kind(row.Kind)
	if kind == Snapshot && tapes.Snapshot != nil && state != Stopped {
		work := *tapes.Snapshot
		work.Full = work.Full || work.ID == 0 && result.Collection.Settings.Snapshot.Mode == SnapshotFull
		if result.Snapshot, result.Plan, err = c.planSnapshot(ctx, row.Statistics, rules, work, in, open, chain); err != nil {
			return nil, err
		}
		result.Volumes = withPlan(result.Collection, result.Plan)
		return result, c.withKinds(ctx, result.Collection.Folders)
	}
	if kind != Snapshot && (state == Active || state == Later && force) {
		if err := c.itemsToPlan(ctx, row.ID, rules, open, tapes.Leave, &in); err != nil {
			return nil, err
		}
	}
	result.Plan = plan.Make(in)
	result.Volumes = withPlan(result.Collection, result.Plan)
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		for _, t := range result.Plan.TooLarge[:min(len(result.Plan.TooLarge), maxTooLarge)] {
			path, err := catalog.In(ctx, q).ItemPath(t.Item)
			if err != nil {
				return err
			}
			result.TooLarge = append(result.TooLarge, TooLargeItem{join(c.folders.Root, path), t})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, c.withKinds(ctx, result.Collection.Folders)
}

// planInput returns everything for a plan except the items. open has the numbers of the
// volumes that can get something, by their tapes. For snapshots, it is about one chain; see
// chainInput.
func (s *state) planInput(row catalog.Collection, tapes Tapes) (in plan.Input, open map[int64]int, err error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return in, nil, err
	}
	rules := cmp.Or(settings.Archive, defaults(Archive).Archive)
	in = plan.Input{
		Rules: plan.Rules{StartAt: rules.StartVolumeAt, KeepOpenAbove: rules.KeepOpenAbove, FillGaps: rules.FillGaps},
	}
	if tapes.New != 0 {
		in.Capacity = cmp.Or(tapes.Capacity, plan.Capacity(tapes.New))
		in.Force = startsNow(row, tapes)
	}
	if settings.Photos != nil {
		in.PreviewBytes = previewBytes[settings.Photos.PreviewPx]
	}
	for _, other := range s.rows {
		in.CatalogFiles += other.Statistics.Files + other.Statistics.Gone
	}
	if in.SummaryBytes, err = s.tx.SummaryTexts(); err != nil {
		return in, nil, err
	}
	// The tape has the entries of its files, each once for programs and once for its page. How
	// many of them these are, nobody knows before the plan, so it is enough for all.
	if own, err := s.tx.Summary(row.ID); err != nil {
		return in, nil, err
	} else if own != nil && own.Entries+own.Kept > 0 {
		in.SummaryBytes += summaryPage + 2*own.TextBytes + summaryEntry*(own.Entries+own.Kept)
		in.SummaryPictures = summaryPicture * own.Pictures
	}
	files, err := s.tx.FilesOnTapes()
	if err != nil {
		return in, nil, err
	}
	open = map[int64]int{}
	if Kind(row.Kind) == Snapshot {
		return in, open, s.chainInput(row, tapes, files, &in, open)
	}
	for _, v := range s.volumes {
		if v.Collection != row.Slug || v.State == library.VolumePlanned {
			continue
		}
		in.Taken = append(in.Taken, v.Number)
		// Only the first copy gets files. The others are made from it when it is closed.
		if v.CanGetMore() && v.Copies[0].State == library.CopyWritten &&
			tapes.Append != nil && tapes.Append(v.Generation) {
			usage := v.Usage
			if mounted, ok := tapes.Usage[v.Number]; ok {
				usage = mounted
			}
			in.Open = append(in.Open, plan.Open{
				Number: v.Number, First: v.First, Capacity: usage.Capacity, Free: usage.Free, Files: files[v.Row],
				Empty: plan.Empty(usage.Capacity, usage.Free, files[v.Row]), Leaving: v.Leaving,
			})
			open[v.Row] = v.Number
		}
	}
	return in, open, nil
}

// startsNow says whether the next volume of a collection begins however little waits, because somebody
// has chosen that for the move to the tapes that are written now.
func startsNow(row catalog.Collection, tapes Tapes) bool {
	return row.StartOn != 0 && tape.Generation(row.StartOn) == tapes.New
}

// chainInput is the part of planInput about the volumes for one copy of the snapshots. Only its last
// volume is in open, and only if its chain goes on there. The others in in.Open are there so that
// they are closed. The copies count their volumes by themselves. But copy 2 and 3 never begin one
// before the last one of copy 1, so that both have the same number if they can.
func (s *state) chainInput(row catalog.Collection, tapes Tapes, files map[int64]int64, in *plan.Input, open map[int64]int) error {
	copy := tapes.Snapshot.copy()
	first, err := s.tapesOfCopy(row, 1)
	if err != nil {
		return err
	}
	own, err := s.tapesOfCopy(row, copy)
	if err != nil {
		return err
	}
	chain, err := s.newestChain(row, tapes, own)
	if err != nil {
		return err
	}
	next := lastVolume(own) + 1
	if copy > 1 {
		next = max(next, lastVolume(first))
	}
	for number := 1; number < next; number++ {
		in.Taken = append(in.Taken, number)
	}
	for _, t := range own {
		if !t.CanGetMore() || tapes.Append == nil || !tapes.Append(t.Generation) {
			continue
		}
		usage := t.Usage
		if mounted, ok := tapes.Usage[t.Volume]; ok {
			usage = mounted
		}
		in.Open = append(in.Open, plan.Open{
			Number: t.Volume, Capacity: usage.Capacity, Free: usage.Free, Files: files[t.Row], Empty: plan.Empty(usage.Capacity, usage.Free, files[t.Row]), Leaving: t.Leaving,
		})
		if chain.whole && t.Volume == lastVolume(own) {
			open[t.Row] = t.Volume
		}
	}
	return nil
}

// previewBytes is about how large a preview is, by its size in pixels. It is from "Photos
// and previews" in docs/product.md. Of 84 photos, the previews have a mean of 2, 4, 8 and
// 18 kB, and nine in ten are not larger than these numbers, so there is some room left.
var previewBytes = map[int]int64{96: 2_000, 160: 5_000, 256: 12_000, 400: 30_000}

// What the summary of a collection takes on its tapes besides the texts.
const (
	// summaryPage is for the page of tapeshelf, which is 60 kB. That of an exporter can have 20 MB,
	// and has room in the reserve at the end of a tape.
	summaryPage = 100_000
	// summaryEntry is for the keys around the texts, and for where the picture is.
	summaryEntry = 500
	// summaryPicture is for a JPEG of 400 pixels, as text in a script. The largest previews of
	// photos have the same size.
	summaryPicture = 30_000 * 4 / 3
)

// itemsToPlan adds the items that wait, except for those in leave.
func (c *Collections) itemsToPlan(ctx context.Context, collection int64, rules ItemRules, open map[int64]int, leave []int64, in *plan.Input) error {
	in.Begun = map[int64]plan.Begun{}
	// held is what a volume has of an item, written by a job and not read back yet.
	type held struct {
		volume int
		catalog.Amount
	}
	unverified := map[int64]held{}
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		for tape, volume := range open {
			items, err := catalog.In(ctx, q).Unverified(tape)
			if err != nil {
				return err
			}
			for item, amount := range items {
				if volume > unverified[item].volume {
					unverified[item] = held{volume, amount}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for after := int64(0); ; {
		var page []catalog.ItemToPlan
		err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
			tx := catalog.In(ctx, q)
			if page, err = tx.ItemsToPlan(collection, after, planAtOnce); err != nil {
				return err
			}
			begun := map[int64]int64{} // items that are folders, by their number as one
			var files []int64          // items that are files
			for _, i := range page {
				if slices.Contains(leave, i.ID) {
					continue
				}
				single := i.Single
				if single && in.Capacity > 0 && i.Bytes > in.Capacity/2 {
					// Only a file that is written under its own name can be split.
					path, err := tx.ItemPath(i.ID)
					if err != nil {
						return err
					}
					single = pack.Storable(path)
				}
				extra, entries := rules.onTape(i.Files, i.Bytes, i.Single)
				in.Items = append(in.Items, plan.Item{ID: i.ID, Bytes: i.Bytes, Extra: extra, Files: int32(i.Files), Entries: int32(entries), Single: single})
				switch {
				case i.OnTape && i.Single:
					files = append(files, i.ID)
				case i.OnTape && len(open) > 0:
					begun[i.Folder] = i.ID
				}
			}
			parts, err := tx.Begun(files, func(tape int64) bool { return open[tape] != 0 })
			if err != nil {
				return err
			}
			for item, part := range parts {
				in.Begun[item] = plan.Begun{Volume: open[part.Tape], From: part.Bytes, Unread: part.Unread}
			}
			folders := make([]int64, 0, len(begun))
			for folder := range begun {
				folders = append(folders, folder)
			}
			tapes, err := tx.TapesOfFolders(folders)
			for folder, list := range tapes {
				newest := 0
				for _, t := range list {
					newest = max(newest, open[t])
				}
				if newest > 0 {
					in.Begun[begun[folder]] = plan.Begun{Volume: newest}
				}
			}
			for _, i := range page {
				if b := in.Begun[i.ID]; b.Unread && b.From == i.Bytes {
					// The last part of a file that is larger than a tape only has to be read back.
					in.Begun[i.ID] = plan.Begun{Volume: b.Volume, Left: &plan.Item{ID: i.ID}}
				}
				if h := unverified[i.ID]; h.volume != 0 && in.Begun[i.ID].From == 0 {
					left := plan.Item{ID: i.ID}
					if files, bytes := i.Files-h.Files, max(i.Bytes-h.Bytes, 0); files > 0 {
						extra, entries := rules.onTape(files, bytes, i.Single)
						left = plan.Item{ID: i.ID, Bytes: bytes, Extra: extra, Files: int32(files), Entries: int32(entries)}
					}
					in.Begun[i.ID] = plan.Begun{Volume: h.volume, Left: &left}
				}
			}
			return err
		})
		if err != nil || len(page) < planAtOnce {
			return err
		}
		after = page[len(page)-1].ID
	}
}

// onTape estimates what files take on a tape besides their content, and how many files that
// makes there, without knowing them one by one. It is never less than what Split makes of
// them, except for files whose names a tape cannot hold, for very long paths, and for files
// with many extended attributes. single says that the item is one file.
func (r ItemRules) onTape(files, bytes int64, single bool) (extra, entries int64) {
	if single || r.PackBelow == 0 {
		return 0, files
	}
	// The path is not known here. Each one longer than 384 bytes takes 512 bytes more for
	// every 512, which the reserve at the end of a tape covers.
	headers := pack.EntrySize("", 0)
	extra = files * (headers + 512)
	// A pack is closed when the next file does not fit, so it can be a little smaller than
	// PackMax.
	packs := 1 + files/maxMembers + (bytes+extra)/(r.PackMax-r.PackBelow-headers-pack.EndSize)
	extra += packs * pack.EndSize
	return extra, min(files, bytes/r.PackBelow+packs)
}

// withPlan returns the volumes of a collection with what the plan adds, by number.
func withPlan(c Collection, p plan.Plan) []PlannedVolume {
	var all []PlannedVolume
	for _, v := range c.Volumes {
		all = append(all, PlannedVolume{Volume: v})
	}
	for _, v := range p.Volumes {
		at := slices.IndexFunc(all, func(one PlannedVolume) bool { return one.Number == v.Number })
		if at < 0 {
			at = len(all)
			planned := library.Volume{Collection: c.ID, Number: v.Number, State: library.VolumePlanned}
			for n := range c.Copies {
				planned.Copies = append(planned.Copies, library.Copy{Number: n + 1, State: library.CopyPlanned})
			}
			all = append(all, PlannedVolume{Volume: planned})
		}
		one := &all[at]
		if v.New {
			one.Usage = tape.Usage{Capacity: v.Capacity, Free: v.Capacity}
		}
		if v.Bytes > 0 || v.New {
			one.Adds, one.Missing = v.Bytes, v.Missing
		}
	}
	slices.SortFunc(all, func(a, b PlannedVolume) int { return a.Number - b.Number })
	return all
}
