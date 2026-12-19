package collection

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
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
