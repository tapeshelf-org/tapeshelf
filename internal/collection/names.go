package collection

import (
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// sameName says whether two collections would look as if they had one name on a shelf of
// tapes. Capital letters make no difference, nor does whether an accent is a character of
// its own, as in names from a Mac, nor how many spaces there are in one place. Accents
// themselves do: "Zdjęcia" is not "Zdjecia".
func sameName(a, b string) bool {
	plain := func(name string) string { return norm.NFC.String(strings.Join(strings.Fields(name), " ")) }
	return strings.EqualFold(plain(a), plain(b))
}

// nameFree refuses the name of a collection that another one has already, also a stopped
// one, because its tapes stay. Call it in the transaction that stores the name, and only for
// a new name: a catalog from before this rule can have the same name twice, and everything
// else about such a collection can still change.
func (s *state) nameFree(row catalog.Collection) error {
	i := slices.IndexFunc(s.rows, func(other catalog.Collection) bool { return other.ID != row.ID && sameName(other.Name, row.Name) })
	if i < 0 {
		return nil
	}
	taken := fault.Invalid("name", "is already taken by the collection "+s.rows[i].Name+".")
	taken.Details["collection"] = s.rows[i].Slug
	return taken
}
