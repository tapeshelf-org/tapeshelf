package format

import (
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// PlaceName returns the name of a place, or its id if it was deleted since.
func PlaceName(places []library.Place, id string) string {
	if i := slices.IndexFunc(places, func(p library.Place) bool { return p.ID == id }); i >= 0 {
		return places[i].Name
	}
	return id
}
