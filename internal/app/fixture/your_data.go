package fixture

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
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

// Suggestions has a guess for each folder without a collection. On the first evening it
// also has the reasons for the collections that were suggested: Photos, and Projects & docs,
// which began with /storage/projects. The others are the user's own, because tapeshelf
// suggests /storage/games as one. Nobody can undo a suggestion any more, because each has a
// job. What the numbers say is as in the mockup, and the numbers are made up.
func (a *App) Suggestions(context.Context) (*collection.Suggestions, error) {
	h := a.home
	all := &collection.Suggestions{ScannedAt: h.scan.StartedAt}
	for _, f := range h.unassigned() {
		guess := collection.FolderGuess{Path: f.Path, Reason: collection.NotScanned, Action: collection.GuessNothing}
		if f.Totals != nil {
			files := f.Totals.Files
			guess.Facts.Amount = catalog.Amount{Files: files, Bytes: f.Totals.Bytes}
			switch f.Path {
			case recordings:
				guess.Reason, guess.Action, guess.To = collection.Quiet, collection.GuessAdd, family
				guess.Facts.Newest = at(2025, time.January, 12, 18, 0).Unix()
			case "/storage/home/shared":
				guess.Reason, guess.Action, guess.Kind = collection.PartlyChanging, collection.GuessNew, collection.Archive
				guess.Facts.LastYear = files / 2
			case cloud:
				guess.Reason = collection.Unclear
			default:
				guess.Reason, guess.Action = collection.ShortLived, collection.GuessLeaveOut
				guess.Facts.LastMonth, guess.Facts.LastQuarter = files*55/100, files*96/100
			}
		}
		all.Folders = append(all.Folders, guess)
	}
	if a.scenario != FreshInstall {
		return all, nil
	}
	for _, one := range []struct {
		collection string
		reason     collection.Reason
		measured   func(f *collection.Facts)
	}{
		{photos, collection.Pictures, func(f *collection.Facts) { f.Images, f.Videos = f.Files*94/100, f.Files*5/100 }},
		{docs, collection.OftenChanged, func(f *collection.Facts) { f.LastQuarter = f.Files * 62 / 100 }},
	} {
		c := h.collection(one.collection)
		accepted := collection.AcceptedSuggestion{Collection: c.ID}
		accepted.ID, accepted.Name, accepted.Kind, accepted.Settings, accepted.Reason = c.ID, c.Name, c.Kind, c.Settings, one.reason
		accepted.Facts.Amount, accepted.Facts.Items = catalog.Amount{Files: c.Statistics.Files, Bytes: c.Statistics.Bytes}, c.Statistics.Items
		for _, f := range c.Folders {
			accepted.Folders = append(accepted.Folders, f.Path)
		}
		one.measured(&accepted.Facts)
		all.Accepted = append(all.Accepted, accepted)
	}
	return all, nil
}

func (a *App) AcceptSuggestion(context.Context, string) (*collection.Collection, bool, error) {
	return nil, false, Refused()
}
func (a *App) UndoSuggestion(context.Context, string) error { return Refused() }

// FoldersInfo looks at folders as the package collection does.
func (a *App) FoldersInfo(_ context.Context, folders []collection.NewFolder) (*collection.FoldersInfo, error) {
	var all []collection.FolderInfo
	var names []string
	for _, c := range a.home.collections {
		names = append(names, c.Name)
	}
	for _, folder := range folders {
		if !slices.ContainsFunc(all, func(f collection.FolderInfo) bool { return f.Path == folder.Path }) {
			all = append(all, a.folderInfo(folder))
		}
	}
	return collection.Together(all, storageDir, names), nil
}

func (a *App) folderInfo(folder collection.NewFolder) collection.FolderInfo {
	h := a.home
	all := h.folders()
	i := slices.IndexFunc(all, func(n storage.Node) bool { return n.Path == folder.Path })
	around := slices.ContainsFunc(all, func(n storage.Node) bool { return strings.HasPrefix(n.Path, folder.Path+"/") })
	if i < 0 && !around || folder.Path == storageDir || folder.Path == "" {
		return collection.FolderInfo{Path: folder.Path, Gone: "There is no folder " + folder.Path + ".", Refused: map[string]string{}}
	}
	info := collection.FolderInfo{Path: folder.Path, TopOnly: !folder.IncludeSubfolders, Deep: strings.Count(folder.Path, "/") > catalog.StatsDepth+1, MountKind: storage.Local, Refused: map[string]string{}}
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
	return info
}

func (a *App) StartScan(context.Context, scan.Options) (scan.Status, error) {
	return scan.Status{}, Refused()
}
func (a *App) CancelScan(context.Context) (scan.Status, error) { return scan.Status{}, Refused() }
