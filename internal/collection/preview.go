package collection

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// PreviewRequest are settings that are not stored. A nil field is as the collection has
// it, or has its default without one.
type PreviewRequest struct {
	// Collection is the id of the collection that the settings are for, or "" for one
	// that does not exist. Then Kind and Folders are required.
	Collection string
	Kind       *Kind
	Folders    *[]NewFolder
	Archive    *ArchiveChanges
}

// Preview says what items and packs certain settings would make of the files on the NAS,
// those on tape included.
type Preview struct {
	Folders []PreviewFolder
	// The numbers are nil if they are not known for one of the folders.
	Files, Bytes *int64
	// Waiting are the bytes that no tape has yet.
	Waiting *int64
	Items   *int64
	// Marked are those of the items that a marker makes.
	Marked      *int64
	LargestItem *int64 // bytes
	// Packed are the files that go into packs, if everything was written with these
	// settings.
	Packed, Packs *int64
}

// PreviewFolder is what a Preview is based on.
type PreviewFolder struct {
	Path  string // absolute
	Known Known
	// ScannedAt is nil if Known is KnowsPart or KnowsNothing.
	ScannedAt *time.Time
}

// Known says what the catalog knows about a folder.
type Known string

const (
	// KnowsFiles means every file, as of the last complete scan.
	KnowsFiles Known = "files"
	// KnowsTotals means how many files a folder near the top has and how large they are,
	// because it is in no collection yet, or was not scanned as a part of it. So the
	// numbers are estimates: nobody knows about markers and names there.
	KnowsTotals Known = "totals"
	// KnowsPart means that no scan has gone through all of it. The numbers count what was
	// found.
	KnowsPart Known = "part"
	// KnowsNothing means that no scan has seen it.
	KnowsNothing Known = "nothing"
)

// Exact says whether the numbers are those that a scan has found, and not an estimate.
func (p Preview) Exact() bool {
	return !slices.ContainsFunc(p.Folders, func(f PreviewFolder) bool { return f.Known != KnowsFiles })
}

// unsaved is a collection that does not exist yet.
const unsaved = -1

// Preview computes from the catalog what other settings would do. It neither writes
// anything nor looks at the NAS, and takes about a second for half a million files.
func (c *Collections) Preview(ctx context.Context, request PreviewRequest) (*Preview, error) {
	row := catalog.Collection{ID: unsaved}
	if request.Collection == "" {
		switch {
		case request.Kind == nil:
			return nil, fault.Invalid("kind", "is required without a collection.")
		case request.Folders == nil:
			return nil, fault.Invalid("folders", "is required without a collection.")
		}
	}
	var now Layout
	var stats []catalog.FolderStats
	err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		s := &state{tx: catalog.In(ctx, q)}
		if request.Collection == "" {
			s.Layout, err = layoutIn(s.tx)
		} else {
			s, row, err = c.one(ctx, q, request.Collection)
		}
		if err != nil {
			return err
		}
		now = s.Layout
		stats, err = s.tx.FolderStats()
		return err
	})
	if err != nil {
		return nil, err
	}
	// The name is not a part of the request, and apply leaves it alone.
	if err := apply(&row, Changes{Kind: request.Kind, Archive: request.Archive}); err != nil {
		return nil, err
	}
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return nil, err
	}
	then := now
	if request.Folders != nil {
		if then, err = c.withFolders(now, row.ID, *request.Folders); err != nil {
			return nil, err
		}
	}

	p := previewer{Collections: c, now: now, then: then, mine: row.ID, tally: newTally(settings.Items()), stats: stats}
	for _, source := range then.sources {
		if source.Collection == row.ID {
			if err := p.folder(ctx, source); err != nil {
				return nil, err
			}
		}
	}
	return p.result(), nil
}

// withFolders returns the layout in which a collection has other folders. If one belongs
// to another collection now or is left out, storing it would be refused, and here the
// collection gets it.
func (c *Collections) withFolders(now Layout, collection int64, folders []NewFolder) (Layout, error) {
	var sources []catalog.Source
	for _, folder := range folders {
		path, err := c.folders.Relative(folder.Path)
		if err != nil {
			return Layout{}, err
		}
		if slices.ContainsFunc(sources, func(s catalog.Source) bool { return s.Path == path }) {
			return Layout{}, fault.Invalid("folders", "has "+folder.Path+" twice.")
		}
		sources = append(sources, catalog.Source{Collection: collection, Path: path, IncludeSubfolders: folder.IncludeSubfolders})
	}
	for _, s := range now.sources {
		if s.Collection != collection {
			sources = append(sources, s)
		}
	}
	return Layout{sources, now.excluded}, nil
}

// previewer adds up the folders of a collection.
type previewer struct {
	*Collections
	now, then Layout // before and with the folders of the request
	mine      int64
	tally     *tally
	stats     []catalog.FolderStats
	folders   []PreviewFolder
	nothing   bool // is known about a folder
}

func (p *previewer) folder(ctx context.Context, source catalog.Source) error {
	view := PreviewFolder{Path: p.Collections.folders.Root + "/" + source.Path, Known: KnowsNothing}
	// The files can also be in the tree of another collection, to which they belong now.
	owner := p.now.nearest(source.Path)
	if owner != nil && owner.Path == source.Path && !owner.IncludeSubfolders && source.IncludeSubfolders {
		owner = nil // it has only a part of them
	}
	if owner != nil && owner.ScannedAt != nil {
		view.Known, view.ScannedAt = KnowsFiles, owner.ScannedAt
	} else if at := p.tally.addTotals(source, p.then, p.stats); at != nil {
		view.Known, view.ScannedAt = KnowsTotals, at
	}
	if owner != nil && (view.Known == KnowsFiles || view.Known == KnowsNothing) {
		found, err := p.files(ctx, owner.Collection, source)
		if err != nil {
			return err
		}
		if found && view.Known == KnowsNothing {
			view.Known = KnowsPart
		}
	}
	p.nothing = p.nothing || view.Known == KnowsNothing
	p.folders = append(p.folders, view)
	return nil
}

// files adds the files that the catalog has in a folder, and says whether there are any.
func (p *previewer) files(ctx context.Context, tree int64, source catalog.Source) (found bool, err error) {
	w := walk{layout: &p.then, items: p.tally.rules.Depth, mine: p.mine}
	err = p.store.ReadTx(ctx, func(q *gen.Queries) error {
		top, err := catalog.In(ctx, q).ItemFolderAt(tree, source.Path)
		w.stack = []walkedFolder{{path: source.Path, id: top.ID, marked: top.Marked}}
		return err
	})
	if err != nil {
		return false, err
	}
	after := ""
	return found, w.run(ctx, p.store, func(tx catalog.Tx, f walkedFolder) (bool, error) {
		if f.source.Path != source.Path {
			return true, nil // it is another folder of the collection, and comes on its own
		}
		files, err := tx.PreviewFiles(f.id, after, pageSize)
		if err != nil {
			return false, err
		}
		if len(files) > 0 {
			found = true
			if after == "" && f.marked {
				p.tally.marked++
			}
			var item int64
			if f.level.item != nil {
				item = *f.level.item
			}
			storable := tape.ValidatePath(f.path) == nil
			for _, file := range files {
				if tree != p.mine {
					file.Waiting, file.Keeps = true, nil // the tapes are those of the other collection
				}
				p.tally.add(item, storable, file)
			}
		}
		if len(files) < pageSize {
			after = ""
			return true, nil
		}
		after = files[len(files)-1].Name
		return false, nil
	}, func() error { return nil })
}

func (p *previewer) result() *Preview {
	t := p.tally
	result := &Preview{Folders: p.folders}
	if p.nothing {
		return result
	}
	result.Files, result.Bytes, result.Waiting = &t.files, &t.bytes, &t.waiting
	if !t.noItems {
		result.Items, result.LargestItem = &t.items, &t.largest
		if !t.noPacks {
			result.Packed, result.Packs = &t.packed, &t.packs
		}
	}
	if !slices.ContainsFunc(p.folders, func(f PreviewFolder) bool { return f.Known == KnowsTotals }) {
		result.Marked = &t.marked
	}
	return result
}

// tally counts items and packs. It keeps about 100 bytes for each item that is a folder,
// and nothing for a file.
type tally struct {
	rules                  ItemRules
	files, bytes, waiting  int64
	items, marked, largest int64
	packed, packs          int64
	folders                map[int64]*itemTally // by number of the folder

	// noItems and noPacks say that the totals of a folder do not tell them.
	noItems, noPacks bool
}

type itemTally struct {
	bytes int64
	packs packer
}

func newTally(rules ItemRules) *tally { return &tally{rules: rules, folders: map[int64]*itemTally{}} }

// add counts a file. item is the folder to whose item the file belongs if no tape has its
// item, or 0 if it is one of its own. The files must come in the order of folders.
// storable says whether the path of its folder can be on a volume.
func (t *tally) add(item int64, storable bool, f catalog.PreviewFile) {
	if f.Keeps != nil {
		if item = f.Keeps.Folder; f.Keeps.Name != "" {
			item = 0
		}
	}
	t.files++
	t.bytes += f.Size
	if f.Waiting {
		t.waiting += f.Size
	}
	pack := t.rules.packs(item == 0, storable && tape.ValidatePath(f.Name) == nil, f.Size)
	if pack {
		t.packed++
	}
	if item == 0 {
		t.items++
		t.largest = max(t.largest, f.Size)
		if pack {
			t.packs++
		}
		return
	}
	in := t.folders[item]
	if in == nil {
		in = &itemTally{packs: packer{max: t.rules.PackMax}}
		t.folders[item] = in
		t.items++
	}
	in.bytes += f.Size
	t.largest = max(t.largest, in.bytes)
	if pack && in.packs.add(f.Size) {
		t.packs++
	}
}

// addTotals counts a folder of which only the totals are known, and returns when it was
// scanned, or nil if not even they are known.
func (t *tally) addTotals(source catalog.Source, then Layout, stats []catalog.FolderStats) (at *time.Time) {
	// The files directly in each folder are what those inside it do not have. A folder at
	// the last level has everything below it too.
	direct := map[string]catalog.FolderStats{}
	for _, s := range stats {
		if s.Path == source.Path {
			at = &s.ScannedAt
		}
		if s.Path != source.Path && !below(s.Path, source.Path) {
			continue
		}
		direct[s.Path] = s
		if above, ok := direct[parent(s.Path)]; ok && s.Path != source.Path {
			above.Files -= s.Files
			above.Bytes -= s.Bytes
			for i, a := range s.Sizes {
				above.Sizes[i].Files -= a.Files
				above.Sizes[i].Bytes -= a.Bytes
			}
			direct[parent(s.Path)] = above
		}
	}
	if at == nil {
		return nil
	}
	if t.rules.PackBelow > 0 && !slices.Contains(catalog.SizeLimits[:], t.rules.PackBelow) {
		t.noPacks = true
	}
	type sums struct{ all, small catalog.Amount }
	folders := map[string]sums{} // the items that are folders
	for path, s := range direct {
		if owner := then.nearest(path); owner == nil || owner.Path != source.Path || s.Files <= 0 {
			continue
		}
		t.files += s.Files
		t.bytes += s.Bytes
		t.waiting += s.Bytes
		depth := levels(path) - levels(source.Path)
		if depth < t.rules.Depth {
			if levels(path) == catalog.StatsDepth {
				t.noItems = true // some of the files are further down, in items that nobody knows
			}
			t.items += s.Files
			for _, a := range s.Sizes {
				t.largest = max(t.largest, a.Bytes/max(a.Files, 1)) // at least the average
			}
			continue
		}
		item := path
		for range depth - t.rules.Depth {
			item = parent(item)
		}
		sum := folders[item]
		sum.all.Add(s.Amount)
		for i, limit := range catalog.SizeLimits {
			if limit <= t.rules.PackBelow {
				sum.small.Add(s.Sizes[i])
			}
		}
		folders[item] = sum
	}
	for _, sum := range folders {
		t.items++
		t.largest = max(t.largest, sum.all.Bytes)
		t.packed += sum.small.Files
		if sum.small.Files > 0 {
			size := sum.small.Bytes + sum.small.Files*(tarHeaders+tarBlock/2)
			t.packs += max((size+t.rules.PackMax-1)/t.rules.PackMax, (sum.small.Files+maxMembers-1)/maxMembers)
		}
	}
	return at
}

// levels returns how far down a folder is: 1 for one directly in the storage folder.
func levels(path string) int {
	if path == "" {
		return 0
	}
	return strings.Count(path, "/") + 1
}

func parent(path string) string { return path[:max(strings.LastIndexByte(path, '/'), 0)] }
