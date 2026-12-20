package app

import (
	"context"
	"encoding/hex"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// EntryPictures returns which pictures of entries of a collection are there, with the tag of
// each. The hashes are those of catalog.SummaryEntry.PictureHash.
func (a *App) EntryPictures(ctx context.Context, id string, hashes []catalog.SHA256) (map[catalog.SHA256]string, error) {
	if a.summaries == nil || len(hashes) == 0 {
		return nil, nil
	}
	return a.summaries.PictureTags(ctx, id, hashes)
}

// EntryPicture returns the picture that tapeshelf has made for an entry of a collection. hash is
// catalog.SummaryEntry.PictureHash in hexadecimal digits.
func (a *App) EntryPicture(ctx context.Context, id, hash string) (PreviewImage, error) {
	missing := fault.New(fault.NotFound, "There is no such picture.")
	raw, err := hex.DecodeString(hash)
	if err != nil || len(raw) != len(catalog.SHA256{}) || a.summaries == nil {
		return PreviewImage{}, missing
	}
	content, tag, err := a.summaries.Picture(ctx, id, catalog.SHA256(raw))
	if err == nil && content == nil {
		err = missing
	}
	return PreviewImage{Tag: tag, Content: content}, err
}
