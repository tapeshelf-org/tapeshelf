package preview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
)

// This file is what others ask for: where the pictures are, and the pictures.

// Place says where the preview of a photo is.
type Place string

const (
	Local  Place = "local"
	OnTape Place = "on_tape" // and not here any more
	None   Place = "none"    // nobody has made one yet, or it cannot be made
)

// Known is what there is of the preview of a content. The zero value stands for one that
// nobody has made yet.
type Known struct {
	Place Place
	// Failed means that none can be made.
	Failed bool
	// Tag is another one for another picture. It is "" unless the picture is here.
	Tag string
}

// Known returns what there is for some contents of a collection. One that is missing in
// the result has no preview yet.
func (s *Service) Known(ctx context.Context, collection int64, contents []catalog.SHA256) (map[catalog.SHA256]Known, error) {
	result := make(map[catalog.SHA256]Known, len(contents))
	for part := range slices.Chunk(contents, pageSize) {
		hashes := make([][]byte, len(part))
		for i := range part {
			hashes[i] = part[i][:]
		}
		rows, err := s.Previews.Read().ListPreviews(ctx, previews.ListPreviewsParams{CollectionID: collection, Hashes: hashes})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			known := Known{Place: OnTape}
			switch {
			case r.ImageID != nil: // also after a failure: then it is the picture from before
				known = Known{Place: Local, Tag: fmt.Sprintf("%x-%d-%d-%d", r.Sha256[:6], r.Px, r.Version, r.MadeAt)}
			case r.Failure != nil:
				known = Known{Place: None, Failed: true}
			}
			result[catalog.SHA256(r.Sha256)] = known
		}
	}
	return result, nil
}

// Picture returns the preview of a content, a JPEG. Without one here, it returns nil, and
// what is known says why.
func (s *Service) Picture(ctx context.Context, collection int64, content catalog.SHA256) ([]byte, Known, error) {
	known, err := s.Known(ctx, collection, []catalog.SHA256{content})
	if one := known[content]; err != nil || one.Place != Local {
		return nil, one, err
	}
	picture, err := s.Previews.Read().GetPreviewImage(ctx, previews.GetPreviewImageParams{Sha256: content[:], CollectionID: collection})
	if errors.Is(err, sql.ErrNoRows) { // deleted in between
		return nil, Known{}, nil
	}
	return picture, known[content], err
}
