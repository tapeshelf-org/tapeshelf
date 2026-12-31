package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// UseCollections sets what the methods in this file use. Call it before anything
// else.
func (a *App) UseCollections(c *collection.Collections) { a.collections = c }

// Collections returns all collections, the oldest first.
func (a *App) Collections(ctx context.Context) ([]collection.Collection, error) {
	return a.collections.List(ctx)
}

// Collection returns one collection.
func (a *App) Collection(ctx context.Context, id string) (*collection.Collection, error) {
	return a.collections.Get(ctx, id)
}

// PlannedCollection returns one collection with the volumes that are going to be written.
// It takes longer than Collection, because it goes through all items that wait.
func (a *App) PlannedCollection(ctx context.Context, id string) (*collection.Planned, error) {
	return a.collections.Plan(ctx, id, collection.TapesFor(a.drives.List()), false)
}

// CreateCollection adds a collection. Its id is made from the name.
func (a *App) CreateCollection(ctx context.Context, set collection.Changes, folders []collection.NewFolder) (*collection.Collection, error) {
	return a.collections.Create(ctx, set, folders)
}

// CollectionPreview is what certain settings would do.
type CollectionPreview struct {
	collection.Preview
	Generation tape.Generation // of TapesNeeded; 0 without a drive that writes
}

// PreviewCollection says what settings that are not stored would do. It changes nothing.
func (a *App) PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*CollectionPreview, error) {
	request.Tapes = collection.TapesFor(a.drives.List())
	preview, err := a.collections.Preview(ctx, request)
	if err != nil {
		return nil, err
	}
	return &CollectionPreview{Preview: *preview, Generation: request.Tapes.New}, nil
}

// ChainOutlook says what settings that are not stored would mean for the chains of a snapshot
// collection, or of a new one if id is "", with more in its folders. It changes nothing.
func (a *App) ChainOutlook(ctx context.Context, id string, set collection.Changes, more catalog.Amount) (*collection.ChainOutlook, error) {
	return a.collections.ChainOutlook(ctx, id, set, more, collection.TapesFor(a.drives.List()))
}

// UpdateCollection changes a collection. version is the one that the user has
// seen.
func (a *App) UpdateCollection(ctx context.Context, id string, version int64, set collection.Changes) (*collection.Collection, error) {
	c, err := a.collections.Update(ctx, id, version, set)
	if err != nil {
		return nil, err
	}
	if set.Exporter != nil || set.Kind != nil {
		// The change is stored, so what follows from it must not end when the client goes away.
		err = a.exporterChanged(context.WithoutCancel(ctx), id)
	}
	return c, err
}

// StopCollection ends the archiving of a collection. Its tapes remain.
func (a *App) StopCollection(ctx context.Context, id string) error {
	return a.collections.Stop(ctx, id)
}

// DeleteCollection removes a collection of which nothing is on tape.
func (a *App) DeleteCollection(ctx context.Context, id string) error {
	if err := a.collections.Delete(ctx, id); err != nil {
		return err
	}
	if a.summaries != nil {
		a.summaries.Settle(ctx, id)
	}
	return nil
}

// AddFolder adds a folder to a collection.
func (a *App) AddFolder(ctx context.Context, id string, folder collection.NewFolder) (*collection.Folder, error) {
	return a.collections.AddFolder(ctx, id, folder)
}

// AddFolders adds several folders to a collection: all of them, or none if one is refused.
func (a *App) AddFolders(ctx context.Context, id string, folders []collection.NewFolder) ([]collection.Folder, error) {
	return a.collections.AddFolders(ctx, id, folders)
}

// FoldersInfo looks at folders that somebody wants to add to a collection together: what is
// in them, to whom they belong, and which collections can have them. It changes nothing.
func (a *App) FoldersInfo(ctx context.Context, folders []collection.NewFolder) (*collection.FoldersInfo, error) {
	return a.collections.FoldersInfo(ctx, folders)
}

// RemoveFolder removes a folder from a collection. Its files on the NAS stay as
// they are.
func (a *App) RemoveFolder(ctx context.Context, id string, folder int64) error {
	return a.collections.RemoveFolder(ctx, id, folder)
}

// CollectionItems returns a page of the items of a collection, with their choice.
func (a *App) CollectionItems(ctx context.Context, id string, filter collection.ItemFilter, page paging.Request) (paging.Page[collection.ItemEntry], error) {
	return a.collections.Items(ctx, id, filter, page)
}

// ChooseItems keeps items for later, or lets them go on tape. A job that has not begun to
// write follows, and if it has nothing left to write, it leaves the queue.
func (a *App) ChooseItems(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error) {
	choice, err := a.collections.Choose(ctx, id, request, collection.TapesFor(a.drives.List()), false)
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx) // the choice is stored, and the jobs follow also if the client goes away
	following := slices.Concat(choice.Jobs, choice.RemovedJobs)
	choice.Jobs, choice.RemovedJobs = nil, nil
	for _, id := range following {
		left, err := a.jobs.Follow(ctx, id)
		if f, refused := errors.AsType[*fault.Error](err); refused {
			if f.Code == fault.NotFound {
				continue // somebody has just removed it
			}
			// The choice is stored, and the job looks at it when it begins. Nobody can say now
			// how large it is, such as without a drive.
			left = true
		} else if err != nil {
			return nil, err
		}
		if left {
			choice.Jobs = append(choice.Jobs, id)
		} else {
			choice.RemovedJobs = append(choice.RemovedJobs, id)
		}
	}
	return choice, nil
}

// PlanChoice says what ChooseItems would give, and changes nothing.
func (a *App) PlanChoice(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error) {
	return a.collections.Choose(ctx, id, request, collection.TapesFor(a.drives.List()), true)
}

// Changes returns what the NAS has and the tapes do not know yet, as of the last scan.
func (a *App) Changes(ctx context.Context) (*collection.NASChanges, error) {
	return a.collections.Changes(ctx)
}

// ChangedFolders says where the new and changed files are, for a list that is too long to
// look at each of them.
func (a *App) ChangedFolders(ctx context.Context, filter collection.ChangeFilter) (collection.ChangedFolders, error) {
	return a.collections.ChangedFolders(ctx, filter)
}

// ChangedFiles returns a page of the files behind Changes.
func (a *App) ChangedFiles(ctx context.Context, filter collection.ChangeFilter, page paging.Request) (paging.Page[collection.ChangedFile], error) {
	return a.collections.ChangedFiles(ctx, filter, page)
}

// Files returns a page of what is directly in a folder of a collection. The folders have
// counts, and with filter.OnlyFolders they are the tree.
func (a *App) Files(ctx context.Context, id string, filter collection.FolderFilter, page paging.Request) (paging.Page[collection.Entry], error) {
	return a.collections.Files(ctx, id, filter, page)
}

// Folder returns a folder of a collection with the totals of everything in it.
func (a *App) Folder(ctx context.Context, id, folder string) (collection.FolderEntry, error) {
	return a.collections.Folder(ctx, id, folder)
}

// TapeFiles returns a page of what was written to a tape: what is directly in a folder, or
// everything below it in the order of its place on the tape.
func (a *App) TapeFiles(ctx context.Context, id, folder string, inOrder bool, page paging.Request) (paging.Page[collection.OnTapeEntry], error) {
	return a.collections.TapeFiles(ctx, id, folder, inOrder, page)
}

// File returns a file of the catalog with all its versions and where they are.
func (a *App) File(ctx context.Context, id int64) (collection.File, error) {
	return a.collections.File(ctx, id)
}

// Item returns an item of the catalog.
func (a *App) Item(ctx context.Context, id int64) (collection.Item, error) {
	return a.collections.Item(ctx, id)
}

// Search returns a page of the files whose paths have all words of a text.
func (a *App) Search(ctx context.Context, search collection.Search, page paging.Request) (paging.Page[collection.File], error) {
	return a.collections.Search(ctx, search, page)
}

// PastFiles returns a page of what a snapshot had in a folder, or of what it or the next one has
// changed there.
func (a *App) PastFiles(ctx context.Context, id string, filter collection.PastFilter, page paging.Request) (collection.PastPage, error) {
	return a.collections.Past(ctx, id, filter, page)
}

// SnapshotList returns the complete snapshots of a collection, the newest first. Snapshots also
// says what comes next, which takes longer.
func (a *App) SnapshotList(ctx context.Context, id string) ([]catalog.Snapshot, error) {
	return a.collections.Snapshots(ctx, id)
}

// SnapshotFor returns the place of the snapshot that counts for a time in a SnapshotList, or -1.
func SnapshotFor(all []catalog.Snapshot, at time.Time) int { return collection.SnapshotFor(all, at) }

// SelectedPast says what a snapshot has of a selection, without the tapes for its folders.
func (a *App) SelectedPast(ctx context.Context, selection collection.Selection) (collection.Selected, error) {
	return a.collections.SelectedPast(ctx, selection)
}

// Selected says what the tapes have of a selection, and which of them a restore needs.
func (a *App) Selected(ctx context.Context, selection collection.Selection) (collection.Selected, error) {
	return a.collections.Selected(ctx, selection, nil)
}
