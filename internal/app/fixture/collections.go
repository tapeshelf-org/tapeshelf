package fixture

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

const storageDir = "/storage"

// scans is the folder that the mockup of New collection begins with. It is a part of
// an undecided one.
var scans = storage.Node{
	Name: "scans-1990s", Path: "/storage/home/shared/scans-1990s",
	Facts: storage.Facts{Totals: &storage.Totals{Bytes: 48 * gb, Files: 2_140}},
}

// unassigned returns the undecided folders, the largest first, as the last scan has seen
// them.
func (h *household) unassigned() []storage.Node {
	all := slices.Clone(h.undecided)
	for i := range all {
		if h.cloudUnseen && all[i].Path == cloud {
			all[i].Totals = nil
		}
	}
	bytes := func(n storage.Node) int64 {
		if n.Totals == nil {
			return -1
		}
		return n.Totals.Bytes
	}
	slices.SortStableFunc(all, func(a, b storage.Node) int { return cmp.Compare(bytes(b), bytes(a)) })
	return all
}

// folders returns every folder that the household knows about.
func (h *household) folders() []storage.Node {
	all := slices.Concat(h.unassigned(), []storage.Node{scans}, leftOut(), insideRecordings())
	for _, c := range h.collections {
		for _, f := range c.Folders {
			n := storage.Node{Name: path.Base(f.Path), Path: f.Path, Facts: storage.Facts{Collection: c.ID}}
			if f.Size != nil { // otherwise no scan has seen it
				n.Totals = &storage.Totals{Bytes: *f.Size}
			}
			all = append(all, n)
		}
	}
	return all
}

// StorageTree returns the folders directly in another one. Those that only lead to
// folders of the household have what is in these.
func (a *App) StorageTree(_ context.Context, folder string) ([]storage.Node, error) {
	folder = cmp.Or(folder, storageDir)
	found := map[string]storage.Node{}
	between := map[string]bool{} // they only lead to others
	exists := folder == storageDir
	for _, n := range a.home.folders() {
		exists = exists || n.Path == folder
		rest, inside := strings.CutPrefix(n.Path, folder+"/")
		if !inside {
			continue
		}
		exists = true
		name, _, further := strings.Cut(rest, "/")
		if !further {
			n.CollectionsInside = found[name].CollectionsInside
			found[name] = n
			continue
		}
		above, known := found[name]
		if !known {
			above = storage.Node{Name: name, Path: folder + "/" + name, Facts: storage.Facts{Totals: &storage.Totals{}}}
			between[name] = true
		}
		// An undecided folder counts what is in it, unless a collection has that.
		counted := slices.ContainsFunc(a.home.undecided, func(u storage.Node) bool { return strings.HasPrefix(n.Path, u.Path+"/") })
		if above.Collection == "" && n.Totals != nil && (n.Collection != "" || between[name] && !counted) {
			above.Totals = &storage.Totals{Bytes: above.Totals.Bytes + n.Totals.Bytes}
		}
		if n.Collection != "" && !slices.Contains(above.CollectionsInside, n.Collection) {
			above.CollectionsInside = append(slices.Clone(above.CollectionsInside), n.Collection)
		}
		found[name] = above
	}
	if !exists {
		return nil, fault.New(fault.NotFound, "There is no folder %s.", folder)
	}
	all := make([]storage.Node, 0, len(found))
	for _, n := range found {
		all = append(all, n)
	}
	slices.SortFunc(all, func(a, b storage.Node) int { return cmp.Compare(a.Name, b.Name) })
	return all, nil
}

// PreviewCollection adds up the folders. Nobody knows about items in them, as before
// they are in a collection.
func (a *App) PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*app.CollectionPreview, error) {
	var bytes, files int64
	p := &app.CollectionPreview{Generation: 5}
	p.Files, p.Bytes, p.Waiting, p.TapesNeeded = &files, &bytes, &bytes, new(int64)
	if request.Collection != "" {
		return a.previewSettings(ctx, request)
	}
	if request.Folders == nil {
		return p, nil
	}
	known := a.home.folders()
	for _, f := range *request.Folders {
		i := slices.IndexFunc(known, func(n storage.Node) bool { return n.Path == f.Path })
		if i < 0 {
			err := fault.Invalid("path", "")
			err.Message = "There is no folder " + f.Path + "."
			return nil, err
		}
		if known[i].Totals != nil {
			bytes += known[i].Totals.Bytes
			files += known[i].Totals.Files
		}
		p.Folders = append(p.Folders, collection.PreviewFolder{Path: f.Path, Known: collection.KnowsTotals, ScannedAt: a.home.scan.StartedAt})
	}
	if a := request.Archive; a != nil && a.NewItems != nil && *a.NewItems == collection.ItemsLater {
		p.Waiting, p.Later = new(int64), &bytes
	}
	*p.TapesNeeded = (*p.Waiting + lto5 - 1) / lto5
	if request.Kind != nil && *request.Kind == collection.Snapshot {
		var err error
		if p.Chain, err = a.ChainOutlook(ctx, "", collection.Changes{Snapshot: request.Snapshot, Copies: request.Copies}, catalog.Amount{Files: files, Bytes: bytes}); err != nil {
			return nil, err
		}
		*p.TapesNeeded = int64(p.Chain.FullTapes)
	}
	return p, nil
}

// The actions.

func (a *App) CreateCollection(context.Context, collection.Changes, []collection.NewFolder) (*collection.Collection, error) {
	return nil, Refused()
}
func (a *App) AddFolders(context.Context, string, []collection.NewFolder) ([]collection.Folder, error) {
	return nil, Refused()
}
