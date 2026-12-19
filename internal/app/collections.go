package app

import (
	"context"
	"errors"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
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
	return a.collections.Plan(ctx, id, tapesFor(a.drives.List()), false)
}

// tapesFor says what the drives can write. For an open volume, one that is switched off
// counts too, because a plan says what will happen, and jobs wait for their drives. One that
// is new and has no role yet counts as in writesTo.
func tapesFor(all []drives.Drive) collection.Tapes {
	return collection.Tapes{New: writesTo(all), Append: func(tape tape.Generation) bool {
		return slices.ContainsFunc(all, func(d drives.Drive) bool {
			return d.Role != drives.RoleReadOnly && d.Role != drives.RoleNewVolumes && d.Generation.Writes(tape)
		})
	}}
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
	request.Tapes = tapesFor(a.drives.List())
	preview, err := a.collections.Preview(ctx, request)
	if err != nil {
		return nil, err
	}
	return &CollectionPreview{Preview: *preview, Generation: request.Tapes.New}, nil
}

// writesTo returns the newest generation of tape that a drive writes, or 0. A drive that is
// switched off counts only if there is no other.
func writesTo(all []drives.Drive) (newest tape.Generation) {
	for _, gone := range []bool{false, true} {
		for _, d := range all {
			if d.Role != drives.RoleReadOnly && (d.State == drives.StateGone) == gone {
				newest = max(newest, d.Generation)
			}
		}
		if newest > 0 {
			break
		}
	}
	return newest
}

// UpdateCollection changes a collection. version is the one that the user has
// seen.
func (a *App) UpdateCollection(ctx context.Context, id string, version int64, set collection.Changes) (*collection.Collection, error) {
	return a.collections.Update(ctx, id, version, set)
}

// StopCollection ends the archiving of a collection. Its tapes remain.
func (a *App) StopCollection(ctx context.Context, id string) error {
	return a.collections.Stop(ctx, id)
}

// DeleteCollection removes a collection of which nothing is on tape.
func (a *App) DeleteCollection(ctx context.Context, id string) error {
	return a.collections.Delete(ctx, id)
}

// AddFolder adds a folder to a collection.
func (a *App) AddFolder(ctx context.Context, id string, folder collection.NewFolder) (*collection.Folder, error) {
	return a.collections.AddFolder(ctx, id, folder)
}

// FolderInfo looks at a folder that somebody wants to add to a collection: what is in it,
// to whom it belongs, and which collections can have it. It changes nothing.
func (a *App) FolderInfo(ctx context.Context, folder collection.NewFolder) (*collection.FolderInfo, error) {
	return a.collections.FolderInfo(ctx, folder)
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

// ChooseItems keeps items for later, or lets them go on tape. A job in the queue that has
// nothing left to write leaves it.
func (a *App) ChooseItems(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error) {
	choice, err := a.collections.Choose(ctx, id, request, tapesFor(a.drives.List()), false)
	if err != nil {
		return nil, err
	}
	nothingLeft := choice.RemovedJobs
	choice.RemovedJobs = nil
	for _, id := range nothingLeft {
		err := a.leaveQueue(ctx, id)
		if _, refused := errors.AsType[*fault.Error](err); refused {
			// It has begun or was removed since the choice was stored. One that has begun finds
			// nothing to write.
			continue
		} else if err != nil {
			return nil, err
		}
		choice.RemovedJobs = append(choice.RemovedJobs, id)
	}
	return choice, nil
}

// PlanChoice says what ChooseItems would give, and changes nothing.
func (a *App) PlanChoice(ctx context.Context, id string, request collection.ChoiceRequest) (*collection.Choice, error) {
	return a.collections.Choose(ctx, id, request, tapesFor(a.drives.List()), true)
}

// leaveQueue removes a job that has not begun, and gives back the tape number that it has
// reserved.
func (a *App) leaveQueue(ctx context.Context, id int64) error {
	if err := a.jobs.Remove(ctx, id); err != nil {
		return err
	}
	return a.library.Change(ctx, func(tx *library.Tx) error { return tx.Release(id) })
}

// Exclusions returns the folders that are left out on purpose.
func (a *App) Exclusions(ctx context.Context) ([]string, error) { return a.collections.Exclusions(ctx) }

// SetExclusions replaces the folders that are left out on purpose.
func (a *App) SetExclusions(ctx context.Context, paths []string) ([]string, error) {
	return a.collections.SetExclusions(ctx, paths)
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
