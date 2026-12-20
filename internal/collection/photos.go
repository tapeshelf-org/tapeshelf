package collection

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// PhotoCollection is a collection of the kind Photos, for the package preview.
type PhotoCollection struct {
	ID   int64
	Slug string
	PhotoSettings
}

// PhotoCollections returns all collections of the kind Photos. Ask in the transaction
// that stores something for one, because its settings can change at any time.
func PhotoCollections(tx catalog.Tx) ([]PhotoCollection, error) {
	all, err := tx.Collections()
	if err != nil {
		return nil, err
	}
	var photos []PhotoCollection
	for _, c := range all {
		if Kind(c.Kind) != Photos {
			continue
		}
		s, err := decode(Photos, c.Settings)
		if err != nil {
			return nil, err
		}
		photos = append(photos, PhotoCollection{c.ID, c.Slug, *s.Photos})
	}
	return photos, nil
}

// forgetPhotos deletes what the catalog must not know any more after a change: all
// details when the collection has another kind, and the positions when they are
// switched off.
func (s *state) forgetPhotos(before, after catalog.Collection) error {
	old, err := decode(Kind(before.Kind), before.Settings)
	if err != nil || old.Photos == nil {
		return err
	}
	settings, err := decode(Kind(after.Kind), after.Settings)
	switch {
	case err != nil:
		return err
	case settings.Photos == nil:
		return s.tx.ForgetPhotoDetails(after.ID)
	case old.Photos.SaveGPS && !settings.Photos.SaveGPS:
		return s.tx.ForgetPositions(after.ID)
	}
	return nil
}

// positions returns the collections that may say where their photos were taken. The catalog
// has no positions of the others; nobody sees one even if it had.
func (v files) positions() (map[int64]bool, error) {
	allowed := map[int64]bool{}
	for _, row := range v.rows {
		if Kind(row.Kind) != Photos {
			continue
		}
		s, err := decode(Photos, row.Settings)
		if err != nil {
			return nil, err
		}
		allowed[row.ID] = s.Photos.SaveGPS
	}
	return allowed, nil
}

// PhotoFilter says which photos of a collection to list. A field without a value leaves
// nothing out.
type PhotoFilter struct {
	Month string // such as "2019-12"
	// Tape is the number of the tape with the first copy that counts, or NoTape.
	Tape string
	Text string // words that must all be in the path, as in a Search
}

// NoTape stands for the photos that no tape has yet.
const NoTape = "none"

// PhotoMonth are the photos of one month whose first copy that counts is on the same tape.
type PhotoMonth struct {
	catalog.PhotoMonth
	Collection int64
	Tape       string // "" without one
}

// Photo is a photo or a video in the list by month.
type Photo struct {
	File
	// Shown and Taken are as in catalog.Photo.
	Shown *catalog.SHA256
	Taken time.Time
	// Pixels is the size of the previews of the collection.
	Pixels int
}

// viewPhotos finds the collection and what a filter means for the catalog. Nothing can be
// on a tape that the catalog does not know; then do is not called.
func (c *Collections) viewPhotos(ctx context.Context, id string, filter PhotoFilter, do func(files, catalog.Collection, catalog.PhotoFilter) error) error {
	f := catalog.PhotoFilter{Text: strings.Join(c.words(filter.Text), " ")}
	if filter.Month != "" {
		var err error
		if f.Month, err = catalog.ParseMonth(filter.Month); err != nil {
			return err
		}
	}
	return c.viewFiles(ctx, func(v files) error {
		row, err := v.collection(id)
		if err != nil {
			return err
		}
		if Kind(row.Kind) != Photos {
			return fault.New(fault.NotFound, "%s is not a collection of photos.", row.Name)
		}
		switch filter.Tape {
		case "":
		case NoTape:
			f.Tape = catalog.NoTape
		default:
			if f.Tape = v.tape(filter.Tape).Row; f.Tape == 0 {
				return nil
			}
		}
		return do(v, row, f)
	})
}

// tape returns the tape with a number, or the zero value.
func (v files) tape(id string) library.Tape {
	for _, t := range v.tapes {
		if t.ID == id {
			return t
		}
	}
	return library.Tape{}
}

// PhotoMonths returns how many photos a collection has in each month. See
// catalog.PhotoMonths about the pages, which only a text needs.
func (c *Collections) PhotoMonths(ctx context.Context, id string, filter PhotoFilter, cursor string) (page paging.Page[PhotoMonth], err error) {
	err = c.viewPhotos(ctx, id, filter, func(v files, row catalog.Collection, f catalog.PhotoFilter) error {
		list, err := v.tx.PhotoMonths(row.ID, f, cursor)
		page.Next = list.Next
		for _, m := range list.Items {
			page.Items = append(page.Items, PhotoMonth{m, row.ID, v.tapes[m.Tape].ID})
		}
		return err
	})
	return page, err
}

// Photos returns a page of the photos of a collection, from the newest to the oldest. See
// catalog.Photos about what happens when they change meanwhile.
func (c *Collections) Photos(ctx context.Context, id string, filter PhotoFilter, request paging.Request) (page paging.Page[Photo], err error) {
	err = c.viewPhotos(ctx, id, filter, func(v files, row catalog.Collection, f catalog.PhotoFilter) error {
		list, err := v.tx.Photos(row.ID, f, request)
		if err != nil {
			return err
		}
		settings, err := decode(Photos, row.Settings)
		if err != nil {
			return err
		}
		found := make([]catalog.File, len(list.Items))
		for i, p := range list.Items {
			found[i] = p.File
		}
		shown, err := v.all(found)
		if err != nil {
			return err
		}
		page.Next = list.Next
		for i, p := range list.Items {
			page.Items = append(page.Items, Photo{shown[i], p.Shown, p.Taken, settings.Photos.PreviewPx})
		}
		return nil
	})
	return page, err
}

// PictureOf returns what stands for a file in a list of photos. The file must be in a
// collection of photos.
func (c *Collections) PictureOf(ctx context.Context, file int64) (picture catalog.Picture, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		if picture, err = tx.PictureOf(file); err != nil {
			return err
		}
		photos, err := PhotoCollections(tx)
		if err == nil && !slices.ContainsFunc(photos, func(c PhotoCollection) bool { return c.ID == picture.Collection }) {
			return fault.New(fault.NotFound, "This file is in no collection of photos, so it has no preview.")
		}
		return err
	})
	return picture, err
}

// PicturesOf returns what stands for those of some files that are in collections of photos.
func (c *Collections) PicturesOf(ctx context.Context, files []int64) (pictures map[int64]catalog.Picture, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		if pictures, err = tx.PicturesOf(files); err != nil {
			return err
		}
		photos, err := PhotoCollections(tx)
		maps.DeleteFunc(pictures, func(_ int64, p catalog.Picture) bool {
			return !slices.ContainsFunc(photos, func(c PhotoCollection) bool { return c.ID == p.Collection })
		})
		return err
	})
	return pictures, err
}
