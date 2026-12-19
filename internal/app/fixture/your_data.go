package fixture

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// What the step Your data of the setup and its dialog need besides the collections.

const (
	cloud      = "/storage/cloud"
	recordings = "/storage/home/mikolaj/recordings"
	movies     = "/storage/movies"
	vmImages   = "/storage/projects/vm-images"
)

// leftOut are the folders that are left out on purpose, without what collections have in
// them.
func leftOut() []storage.Node {
	folder := func(path, name string, bytes, files int64) storage.Node {
		return storage.Node{Name: name, Path: path, Facts: storage.Facts{Totals: &storage.Totals{Bytes: bytes, Files: files}}}
	}
	return []storage.Node{folder(movies, "movies", 6120*gb, 1_904), folder(vmImages, "vm-images", 120*gb, 14)}
}

// insideRecordings are the folders that the dialog counts. Their sizes are made up.
func insideRecordings() []storage.Node {
	var all []storage.Node
	for i, name := range []string{"2019", "2020", "2021", "2022", "2023", "2024"} {
		all = append(all, storage.Node{Name: name, Path: recordings + "/" + name, Facts: storage.Facts{
			Totals: &storage.Totals{Bytes: int64(3+i) * gb, Files: int64(24 + i)},
		}})
	}
	return all
}

// Suggestions are those of the first evening, when the collections are new.
func (a *App) Suggestions(context.Context) (app.Suggestions, error) {
	if a.scenario != FreshInstall {
		return app.Suggestions{}, nil
	}
	return app.Suggestions{
		Collections: []app.CollectionSuggestion{
			{Collection: ps5, Reason: app.GrowingItems, Items: 9},
			{Collection: ps4, Reason: app.LikeAnother, Like: ps5},
			{Collection: retro, Reason: app.SmallFiles},
			{Collection: photos, Reason: app.NewFolders},
			{Collection: docs, Reason: app.OftenChanged},
		},
		Folders: []app.FolderSuggestion{
			{Path: "/storage/home/mikolaj/Downloads", Reason: app.ShortLived},
			{Path: recordings, Reason: app.Quiet, To: family},
			{Path: "/storage/home/shared", Reason: app.PartlyChanging, Kind: collection.Archive},
		},
	}, nil
}

// FolderInfo looks at a folder as the package collection does.
func (a *App) FolderInfo(_ context.Context, folder collection.NewFolder) (*collection.FolderInfo, error) {
	h := a.home
	all := h.folders()
	i := slices.IndexFunc(all, func(n storage.Node) bool { return n.Path == folder.Path })
	around := slices.ContainsFunc(all, func(n storage.Node) bool { return strings.HasPrefix(n.Path, folder.Path+"/") })
	if i < 0 && !around || folder.Path == storageDir || folder.Path == "" {
		err := fault.Invalid("path", "")
		err.Message = "There is no folder " + folder.Path + "."
		return nil, err
	}
	info := &collection.FolderInfo{Path: folder.Path, Deep: strings.Count(folder.Path, "/") > catalog.StatsDepth+1, MountKind: storage.Local, Refused: map[string]string{}}
	for _, m := range mounts() {
		if within(folder.Path, m.Path) {
			info.MountKind = m.Kind
		}
	}
	if i >= 0 && all[i].Totals != nil {
		info.Amount, info.ScannedAt = &catalog.Amount{Files: all[i].Totals.Files, Bytes: all[i].Totals.Bytes}, h.scan.StartedAt
	}
	if folder.Path == recordings {
		share := func(percent int64) catalog.Amount {
			return catalog.Amount{Files: info.Amount.Files * percent / 100, Bytes: info.Amount.Bytes * percent / 100}
		}
		info.Details = &catalog.FolderDetails{
			Newest: at(2025, time.January, 12, 18, 0).Unix(),
			Kinds:  map[string]catalog.Amount{".wav": share(88), ".flac": share(8), "": share(4)},
		}
	}

	for _, c := range h.collections {
		for _, f := range c.Folders {
			switch {
			case within(folder.Path, f.Path) && len(f.Path) > len(info.Of):
				info.Owner, info.Of = c.ID, f.Path
			case within(f.Path, folder.Path) && !slices.Contains(info.Inside, c.ID):
				info.Inside = append(info.Inside, c.ID)
			}
		}
	}
	for _, n := range leftOut() {
		if within(folder.Path, n.Path) && len(n.Path) > len(info.Of) {
			info.Owner, info.Of, info.LeftOut = "", "", n.Path
		}
	}
	info.Inside = slices.DeleteFunc(info.Inside, func(id string) bool { return id == info.Owner })
	for _, c := range append(slices.Clone(h.collections), collected{}) {
		switch {
		case info.Of == folder.Path && c.ID == info.Owner:
			info.Refused[c.ID] = folder.Path + " is already in " + c.Name + "."
		case info.Of == folder.Path:
			info.Refused[c.ID] = folder.Path + " belongs to " + h.collection(info.Owner).Name + ". Remove it there first."
		case info.LeftOut == folder.Path:
			info.Refused[c.ID] = folder.Path + " is left out on purpose. Take it off the list of those folders first."
		case info.Owner != "" && c.ID == info.Owner:
			info.Refused[c.ID] = folder.Path + " is already in " + c.Name + ", as a part of " + info.Of + "."
		case folder.IncludeSubfolders && slices.Contains(info.Inside, c.ID):
			for _, f := range c.Folders {
				if within(f.Path, folder.Path) {
					info.Refused[c.ID] = f.Path + " is already in " + c.Name + ". Remove it before you add the folder around it."
				}
			}
		}
	}
	return info, nil
}

func (a *App) StartScan(context.Context, scan.Options) (scan.Status, error) {
	return scan.Status{}, Refused()
}
func (a *App) CancelScan(context.Context) (scan.Status, error) { return scan.Status{}, Refused() }
