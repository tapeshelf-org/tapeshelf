package preview

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image/jpeg"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
)

// This file is for the jobs that have read previews on a tape: to check them after writing,
// or to load them.

// OnTape records that a zip file with these previews was right when it was read from a tape,
// which is known by its volume. From then on, they may go here.
func (s *Service) OnTape(ctx context.Context, slug, volume string, zip int64, contents []catalog.SHA256) error {
	row, err := s.Row(ctx, slug)
	if err != nil {
		return err
	}
	return s.Previews.WriteTx(ctx, func(q *previews.Queries) error {
		tape, err := q.AddPreviewTape(ctx, previews.AddPreviewTapeParams{Uuid: volume, CollectionID: row})
		if err != nil {
			return err
		}
		for _, content := range contents {
			if err := q.SetPreviewOnTape(ctx, previews.SetPreviewOnTapeParams{Sha256: content[:], Tape: tape, Zip: zip}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Damaged records that a zip file on a tape is not right any more, or all of them if zip is 0.
// Their previews stay here from then on, or are made again, as far as that is possible.
func (s *Service) Damaged(ctx context.Context, volume string, zip int64) error {
	return s.Previews.WriteTx(ctx, func(q *previews.Queries) error {
		tape, err := q.FindPreviewTape(ctx, volume)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return q.DoubtPreviewsOnTape(ctx, previews.DoubtPreviewsOnTapeParams{Tape: tape, Zip: zip})
	})
}

// OnlyThere returns how many previews a tape has, as far as that is known, and how many of
// them are not here.
func (s *Service) OnlyThere(ctx context.Context, volume string) (all, missing int64, err error) {
	row, err := s.Previews.Read().CountPreviewsOnTape(ctx, volume)
	return row.Files, row.Missing, err
}

// Volumes returns the UUIDs of the tapes of which tapeshelf knows what previews they have. A
// tape is not among them if none was ever read back there, or if the database was lost.
func (s *Service) Volumes(ctx context.Context) (map[string]bool, error) {
	list, err := s.Previews.Read().ListPreviewVolumes(ctx)
	volumes := make(map[string]bool, len(list))
	for _, uuid := range list {
		volumes[uuid] = true
	}
	return volumes, err
}

// Row returns the number of a collection in the catalog, by its id.
func (s *Service) Row(ctx context.Context, slug string) (int64, error) {
	list, err := s.collections(ctx)
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(list, func(c collection.PhotoCollection) bool { return c.Slug == slug })
	if i < 0 {
		return 0, fmt.Errorf("there is no collection of photos %q", slug)
	}
	return list[i].ID, nil
}

// ToLoad returns those of some contents that belong to a collection and have no picture here.
func (s *Service) ToLoad(ctx context.Context, collection int64, contents []catalog.SHA256) ([]catalog.SHA256, error) {
	owners, err := s.Catalog.Owners(ctx, contents)
	if err != nil {
		return nil, err
	}
	hashes := make([][]byte, 0, len(contents))
	for _, content := range contents {
		if owners[catalog.Owner{SHA256: content, Collection: collection}] {
			hashes = append(hashes, content[:])
		}
	}
	rows, err := s.Previews.Read().ListPreviews(ctx, previews.ListPreviewsParams{CollectionID: collection, Hashes: hashes})
	if err != nil {
		return nil, err
	}
	var list []catalog.SHA256
	for _, hash := range notHere(hashes, rows) {
		list = append(list, catalog.SHA256(hash))
	}
	return list, nil
}

// Loaded is a preview from a tape.
type Loaded struct {
	Content catalog.SHA256
	JPEG    []byte
	px      int
}

// NewLoaded checks a picture from a tape, which can be any file. It keeps the slice.
func NewLoaded(content catalog.SHA256, picture []byte) (Loaded, error) {
	c, err := jpeg.DecodeConfig(bytes.NewReader(picture))
	if err != nil {
		return Loaded{}, err
	}
	// The tape does not say with which setting it was made. A small photo has a smaller one
	// than that, and then the worst that can happen is that it is made again.
	px := max(c.Width, c.Height)
	i := slices.IndexFunc(collection.PreviewSizes, func(size int) bool { return px <= size })
	if i < 0 {
		return Loaded{}, fmt.Errorf("the picture has %d×%d pixels, and no preview is that large", c.Width, c.Height)
	}
	return Loaded{content, picture, collection.PreviewSizes[i]}, nil
}

// AddLoaded stores previews from a tape. They stay for a while, whatever the collection keeps.
func (s *Service) AddLoaded(ctx context.Context, collection int64, loaded []Loaded) error {
	now := time.Now().Unix()
	return s.Previews.WriteTx(ctx, func(q *previews.Queries) error {
		for _, one := range loaded {
			id, err := q.AddPreviewImage(ctx, one.JPEG)
			if err != nil {
				return err
			}
			if err := q.SetLoadedPreview(ctx, previews.SetLoadedPreviewParams{
				Sha256: one.Content[:], Collection: collection, Px: int64(one.px), Version: Version, At: now, Image: &id, Bytes: int64(len(one.JPEG)),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
