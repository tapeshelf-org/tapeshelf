package collection_test

import (
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

func TestCopyPlaces(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	one, err := l.Create(t.Context(), collection.Changes{Name: new("Games"), Kind: new(collection.Archive), CopyPlaces: &[]string{"home"}}, nil)
	l.must(err)
	if got := fmt.Sprint(one.CopyPlaces, one.Version); got != "[home] 1" {
		t.Errorf("created with %s", got)
	}
	l.create("Other", collection.Archive)
	l.published()
	for _, c := range []struct {
		set  *[]string
		want string
	}{{&[]string{"home"}, "[home] 1"}, {&[]string{"", "home"}, "[ home] 2"}, {nil, "[ home] 2"}, {&[]string{}, "[] 3"}} {
		one, err := l.Update(t.Context(), "games", l.get("games").Version, collection.Changes{CopyPlaces: c.set})
		l.must(err)
		stored := l.get("games")
		if a, b := fmt.Sprint(one.CopyPlaces, one.Version), fmt.Sprint(stored.CopyPlaces, stored.Version); a != c.want || b != c.want {
			t.Errorf("%v gives %s and stores %s, want %s", c.set, a, b, c.want)
		}
	}
	if got := l.published(); got != "games games" {
		t.Errorf("the events are %q", got)
	}
	if other := l.get("other"); len(other.CopyPlaces) != 0 || other.Version != 1 {
		t.Errorf("the other collection has %v, version %d", other.CopyPlaces, other.Version)
	}
	// The places of the copies do not keep a collection.
	_, err = l.Update(t.Context(), "games", 3, collection.Changes{CopyPlaces: &[]string{"home"}})
	l.must(err)
	l.must(l.Delete(t.Context(), "games"))
}
