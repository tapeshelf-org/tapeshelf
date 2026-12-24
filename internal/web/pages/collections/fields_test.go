package collections

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// The place of a second copy can be chosen before there is a collection, and is stored with it.
func TestPlaceOfANewCollection(t *testing.T) {
	a := freshApp()
	places, err := a.Places(t.Context())
	if err != nil || len(places) == 0 {
		t.Fatalf("%v, %v", places, err)
	}
	v := typed()
	v[fieldCopies], v[fieldCopyPlaces] = []string{"2"}, []string{places[0].ID}
	vm := chosenWith(t, a, v)
	options := vm.New.Fields.Places[0].Options
	if len(options) != len(places)+1 || !options[1].Selected || options[1].Label != places[0].Name {
		t.Errorf("the places are %+v", options)
	}
	if rec := create(a, v); rec.Code != http.StatusOK || *a.set.Copies != 2 || !slices.Equal(*a.set.CopyPlaces, []string{places[0].ID}) {
		t.Errorf("%d, stored %+v", rec.Code, a.set)
	}
}

// Only who may add a place gets the link to the page where that is done.
func TestLinkToAddAPlace(t *testing.T) {
	fields := newFields("x", url.Values{fieldCopies: {"2"}}, around{}, problem{})
	for _, may := range []bool{true, false} {
		var html strings.Builder
		ctx := ui.WithMay(t.Context(), func(method, url string) bool { return may && method == "POST" && url == routes.Places() })
		if err := copyFields(fields).Render(ctx, &html); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(html.String(), `href="`+routes.Trips()+`"`); got != may {
			t.Errorf("may add a place: %t, but the link is there: %t", may, got)
		}
	}
}
