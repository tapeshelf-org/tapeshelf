package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// SearchSummaries returns a page of the entries of summaries that have all words of a text.
func (a *App) SearchSummaries(ctx context.Context, search collection.Search, page paging.Request) (found paging.Page[collection.SummaryEntry], err error) {
	if search.Tape != "" {
		if _, err := a.Tape(ctx, search.Tape); err != nil {
			return found, err
		}
	}
	if found, err = a.collections.SearchSummaries(ctx, search, page); err != nil {
		return found, err
	}
	all := make([]*collection.SummaryEntry, len(found.Items))
	for i := range found.Items {
		all[i] = &found.Items[i]
	}
	return found, a.tagPictures(ctx, all)
}

// SummaryThings returns the first things that a search finds in all summaries; see
// collection.Collections.
func (a *App) SummaryThings(ctx context.Context, search collection.Search, open string, most int) (collection.SummaryThings, error) {
	found, err := a.collections.SummaryThings(ctx, search, open, most)
	if err != nil {
		return found, err
	}
	first := make([]*collection.SummaryEntry, len(found.Things))
	for i, thing := range found.Things {
		first[i] = &thing.Versions[0]
	}
	return found, a.tagPictures(ctx, first)
}

// tagPictures fills in PictureTag.
func (a *App) tagPictures(ctx context.Context, entries []*collection.SummaryEntry) error {
	hashes := map[string][]catalog.SHA256{}
	for _, e := range entries {
		if e.PictureHash != nil {
			hashes[e.Collection] = append(hashes[e.Collection], *e.PictureHash)
		}
	}
	for id, some := range hashes {
		tags, err := a.EntryPictures(ctx, id, some)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.Collection == id && e.PictureHash != nil {
				e.PictureTag = tags[*e.PictureHash]
			}
		}
	}
	return nil
}

// PlainSearch returns a search with one space between its words, as the views of the summaries read
// it.
func PlainSearch(text string) string { return catalog.PlainSearch(text) }
