package fixture

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// What the pages Collection settings and What changed need besides the facts of the
// household. The numbers are its own; only the names of files are made up here.

// previewSettings counts what settings make of a collection. The details are those of the
// mockup, so other settings change nothing.
func (a *App) previewSettings(id string) (*app.CollectionPreview, error) {
	i := slices.IndexFunc(a.home.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		return nil, noCollection(id)
	}
	c := a.home.collections[i]
	p := &app.CollectionPreview{Generation: 5}
	p.Files, p.Bytes, p.Waiting = &c.Statistics.Files, &c.Statistics.Bytes, &c.waiting.bytes
	p.TapesNeeded, p.TooLarge = new((c.waiting.bytes+lto5-1)/lto5), new(int64)
	if c.Kind != collection.Snapshot {
		p.Items = &c.Statistics.Items
	}
	if id == retro {
		p.LargestItem, p.Marked = new(42*gb/10), new(int64(3))
		p.Packed, p.Packs = new(int64(412_906)), new(int64(1961))
	}
	for _, f := range c.Folders {
		p.Folders = append(p.Folders, collection.PreviewFolder{Path: f.Path, Known: collection.KnowsFiles, ScannedAt: a.home.scan.StartedAt})
	}
	return p, nil
}

// since returns when a tape of a collection was written the last time.
func (h *household) since(id string) (at *time.Time) {
	for _, t := range h.tapes {
		if t.Collection == id && t.Copy == 1 && t.WrittenAt != nil && (at == nil || t.WrittenAt.After(*at)) {
			at = t.WrittenAt
		}
	}
	return at
}

// Changes returns what the NAS has and the tapes do not know yet.
func (a *App) Changes(context.Context) (*collection.NASChanges, error) {
	h := a.home
	all := &collection.NASChanges{ScannedAt: h.scan.StartedAt}
	for _, c := range h.collections {
		c.Volumes = h.volumes(c.ID)
		one := collection.CollectionChanges{Collection: &c.Collection, ScannedAt: h.scan.StartedAt, Since: h.since(c.ID)}
		one.NewOrChanged, one.Items = amount(c.waiting), c.waiting.items
		one.Moved, one.Deleted = amount(c.moved), amount(c.deleted)
		all.Collections = append(all.Collections, one)
		all.NewOrChanged.Add(one.NewOrChanged)
		all.Moved.Add(one.Moved)
		all.Deleted.Add(one.Deleted)
		all.Items += one.Items
	}
	for _, f := range h.undecided {
		one := catalog.Amount{Files: f.Totals.Files, Bytes: f.Totals.Bytes}
		all.NotInCollection.Add(one)
		all.NotInCollection.Folders = append(all.NotInCollection.Folders, collection.UnassignedFolder{
			Path: f.Path, Whole: true, Amount: &one, ScannedAt: h.scan.StartedAt,
		})
	}
	slices.SortStableFunc(all.NotInCollection.Folders, func(a, b collection.UnassignedFolder) int { return cmp.Compare(b.Amount.Bytes, a.Amount.Bytes) })
	return all, nil
}

func amount(c contents) catalog.Amount { return catalog.Amount{Files: c.files, Bytes: c.bytes} }

// changedRun are files of the same size in one folder, which differ in their number.
type changedRun struct {
	collection, folder string
	name               string // with a verb for the number, if there are several
	files, size        int64
	first              int64 // the number of the first file

	kind     catalog.ChangeKind
	version  int64  // 0 for 1
	movedTo  string // a folder
	tape     string // where it is, if it is on one
	versions []int64
}

// newFolders are where the new files of each collection are. Their names are made up.
var newFolders = map[string]struct {
	folders []string
	name    string
	samples []changedRun
}{
	ps5: {folders: []string{"/storage/games/ps5"}, name: "Title %03d.pkg", samples: []changedRun{
		{folder: "/storage/games/ps5", name: "Astro Bot.pkg", files: 1, size: 61 * gb},
	}},
	ps4: {folders: []string{"/storage/games/ps4"}, name: "Title %03d.pkg"},
	retro: {folders: []string{
		"/storage/games/retro/dreamcast/homebrew", "/storage/games/retro/psx/translations", "/storage/games/retro/saturn/demos", "/storage/games/retro/snes/romhacks",
	}, name: "file-%06d.bin"},
	photos: {folders: []string{"/storage/photos/2026/09", "/storage/photos/2026/10", "/storage/photos/2026/11"}, name: "DSC_%05d.NEF", samples: []changedRun{
		{folder: "/storage/photos/2026/11", name: "DSC_4021.NEF", files: 1, size: 48e6},
	}},
	family: {folders: []string{"/storage/home/scans", "/storage/movies/family", "/storage/projects/old-2015"}, name: "family-%05d.tif"},
	docs: {folders: []string{"/storage/docs/2026", "/storage/projects/mesa-ps4", "/storage/projects/tapeshelf"}, name: "draft-%04d.odt", samples: []changedRun{
		{folder: "/storage/docs/2026", name: "umowa-najmu.pdf", files: 1, size: 21e5},
		{folder: "/storage/projects/mesa-ps4/build", name: "radv.tar", files: 1, size: 12e8, version: 3, tape: "T009", versions: []int64{1, 2}},
	}},
}

// changed returns all changes in the order of the list.
func (h *household) changed() []changedRun {
	var all, moved, deleted []changedRun
	for _, c := range h.collections {
		names := newFolders[c.ID]
		left := c.waiting
		for _, s := range names.samples {
			if left.files > s.files && left.bytes > s.size && (s.tape == "" || h.since(c.ID) != nil) {
				s.collection, s.kind = c.ID, catalog.NewOrChanged
				all = append(all, s)
				left.files, left.bytes = left.files-s.files, left.bytes-s.size
			}
		}
		if left.files > 0 {
			size := left.bytes / left.files
			for i, folder := range names.folders {
				first, end := left.files*int64(i)/int64(len(names.folders)), left.files*int64(i+1)/int64(len(names.folders))
				if end > first {
					all = append(all, changedRun{collection: c.ID, folder: folder, name: names.name, files: end - first, size: size, first: first + 1, kind: catalog.NewOrChanged})
				}
			}
		}
		if n := c.moved.files; n > 0 {
			moved = append(moved, changedRun{
				collection: c.ID, folder: "/storage/photos/2019/08", movedTo: "/storage/photos/2019/08-trip", name: "MOV_%04d.MP4",
				files: n, size: c.moved.bytes / n, first: 2101, kind: catalog.MovedAway, tape: "T003", versions: []int64{1},
			})
		}
		if n := c.deleted.files; n > 0 {
			one := changedRun{collection: c.ID, kind: catalog.Gone, tape: "T009", versions: []int64{1}, files: 1}
			iso, rest := one, one
			iso.folder, iso.name, iso.size = "/storage/projects/old", "demo-2019.iso", 7e8
			rest.folder, rest.name, rest.files, rest.first = "/storage/projects/old/drafts", "draft-%02d.odt", n-1, 1
			rest.size = (c.deleted.bytes - iso.size) / rest.files
			deleted = append(deleted, iso, rest)
		}
	}
	return slices.Concat(all, moved, deleted)
}

func within(folder, filter string) bool {
	filter = strings.TrimSuffix(filter, "/")
	return filter == "" || folder == filter || strings.HasPrefix(folder, filter+"/")
}

// afterChange is the number of an entry in the whole list.
type afterChange struct {
	N int64 `json:"n"`
}

// ChangedFiles returns a page of the files behind Changes.
func (a *App) ChangedFiles(_ context.Context, filter collection.ChangeFilter, page paging.Request) (paging.Page[collection.ChangedFile], error) {
	after := afterChange{}
	if err := page.After(&after); err != nil {
		return paging.Page[collection.ChangedFile]{}, err
	}
	var files []collection.ChangedFile
	n := int64(0) // how many files came before a run
	for _, run := range a.home.changed() {
		if filter.Kind != "" && run.kind != filter.Kind || filter.Collection != "" && run.collection != filter.Collection || !within(run.folder, filter.Folder) {
			continue
		}
		for i := max(after.N-n, 0); i < run.files && len(files) <= page.Limit; i++ {
			f := a.home.changedFile(run, i)
			f.ID = n + i + 1
			files = append(files, f)
		}
		n += run.files
	}
	return paging.Cut(files, page.Limit, func(f collection.ChangedFile) any { return afterChange{f.ID} }), nil
}

func (h *household) changedFile(run changedRun, i int64) collection.ChangedFile {
	name := run.name
	if strings.Contains(name, "%") {
		name = fmt.Sprintf(name, run.first+i)
	}
	f := collection.ChangedFile{Path: path.Join(run.folder, name), Collection: run.collection, TapeState: collection.Never, Changed: run.version > 1}
	f.ChangedFile = catalog.ChangedFile{Kind: run.kind, FoundAt: *h.scan.StartedAt}
	f.Version = catalog.Version{N: max(run.version, 1), Size: run.size}
	if run.movedTo != "" {
		f.MovedTo = path.Join(run.movedTo, name)
	}
	if run.tape != "" {
		f.TapeState = collection.Saved
		if run.version > 1 {
			f.TapeState = collection.OlderVersion
		}
		t := *h.tape(run.tape)
		for _, v := range run.versions {
			f.OnTapes = append(f.OnTapes, collection.OnTape{Version: v, Tape: t, WrittenAt: t.FormattedAt.AddDate(0, 3*int(v-1), 0), Verified: true})
		}
	}
	return f
}

// ChangedFolders says where the new and changed files are.
func (a *App) ChangedFolders(_ context.Context, filter collection.ChangeFilter) (result collection.ChangedFolders, _ error) {
	for _, run := range a.home.changed() {
		if run.kind != catalog.NewOrChanged || filter.Collection != "" && run.collection != filter.Collection {
			continue
		}
		folder := ""
		if filter.Folder == "" {
			for _, f := range a.home.collection(run.collection).Folders {
				if within(run.folder, f.Path) {
					folder = f.Path
				}
			}
		} else if rest, ok := strings.CutPrefix(run.folder, strings.TrimSuffix(filter.Folder, "/")+"/"); ok {
			name, _, _ := strings.Cut(rest, "/")
			folder = path.Join(filter.Folder, name)
		}
		if folder == "" {
			continue
		}
		i := slices.IndexFunc(result.Folders, func(f collection.ChangedFolder) bool { return f.Path == folder && f.Collection == run.collection })
		if i < 0 {
			i = len(result.Folders)
			result.Folders = append(result.Folders, collection.ChangedFolder{Path: folder, Collection: run.collection})
		}
		result.Folders[i].Add(catalog.Amount{Files: run.files, Bytes: run.files * run.size})
	}
	slices.SortStableFunc(result.Folders, func(a, b collection.ChangedFolder) int { return cmp.Compare(b.Bytes, a.Bytes) })
	return result, nil
}

// ItemChoices is the sample of the mockups, until the collections themselves know which
// items are kept for later: PS4 has one, and its new items wait until somebody ticks them.
func (a *App) ItemChoices(context.Context) (map[string]app.ItemChoice, error) {
	all := map[string]app.ItemChoice{}
	for _, c := range a.home.collections {
		if c.Kind == collection.Snapshot {
			continue
		}
		choice := app.ItemChoice{Waiting: c.waiting.items}
		if c.ID == ps4 && a.home.since(ps4) != nil {
			choice.NewLater, choice.Later, choice.LaterBytes = true, 1, 38*gb
		}
		all[c.ID] = choice
	}
	return all, nil
}

// The actions.

func (a *App) UpdateCollection(context.Context, string, int64, collection.Changes) (*collection.Collection, error) {
	return nil, Refused()
}
func (a *App) StopCollection(context.Context, string) error      { return Refused() }
func (a *App) DeleteCollection(context.Context, string) error    { return Refused() }
func (a *App) RemoveFolder(context.Context, string, int64) error { return Refused() }
