package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// Suggestions returns the collections that tapeshelf suggests from the last complete scan,
// and a guess for each folder without a collection. It does not look at the NAS.
func (a *App) Suggestions(ctx context.Context) (*collection.Suggestions, error) {
	return a.collections.Suggestions(ctx)
}

// AcceptSuggestion creates the collection of a suggestion as it was shown. created is false
// if somebody has accepted it before.
func (a *App) AcceptSuggestion(ctx context.Context, id string) (c *collection.Collection, created bool, err error) {
	return a.collections.AcceptSuggestion(ctx, id)
}

// UndoSuggestion removes the collection of an accepted suggestion, unless something has used
// or changed it.
func (a *App) UndoSuggestion(ctx context.Context, id string) error {
	return a.collections.UndoSuggestion(ctx, id)
}

// UnassignedFolders returns the folders that belong to no collection, the largest first.
func (a *App) UnassignedFolders(ctx context.Context) ([]UnassignedFolder, error) {
	changes, err := a.collections.Changes(ctx)
	if err != nil {
		return nil, err
	}
	var all []UnassignedFolder
	for _, f := range changes.NotInCollection.Folders {
		all = append(all, UnassignedFolder{Path: f.Path, Whole: f.Whole, Amount: f.Amount})
	}
	return all, nil
}
