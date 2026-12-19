package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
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

// CreateCollection adds a collection. Its id is made from the name.
func (a *App) CreateCollection(ctx context.Context, set collection.Changes, folders []collection.NewFolder) (*collection.Collection, error) {
	return a.collections.Create(ctx, set, folders)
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

// RemoveFolder removes a folder from a collection. Its files on the NAS stay as
// they are.
func (a *App) RemoveFolder(ctx context.Context, id string, folder int64) error {
	return a.collections.RemoveFolder(ctx, id, folder)
}

// Exclusions returns the folders that are left out on purpose.
func (a *App) Exclusions(ctx context.Context) ([]string, error) { return a.collections.Exclusions(ctx) }

// SetExclusions replaces the folders that are left out on purpose.
func (a *App) SetExclusions(ctx context.Context, paths []string) ([]string, error) {
	return a.collections.SetExclusions(ctx, paths)
}
