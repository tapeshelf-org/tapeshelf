package ontape

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func withColour(colour string) filemeta.Attributes {
	return filemeta.Attributes{List: []filemeta.Attribute{{Name: "user.colour", Value: []byte(colour)}}}
}

// What the user does not want to keep is not on the tape, also if the catalog still has it.
func TestManifestWithAndWithoutDetails(t *testing.T) {
	t.Parallel()
	for n := range 4 {
		keep := filemeta.Keep{Owner: n&1 > 0, Attributes: n&2 > 0}
		t.Run(fmt.Sprintf("%+v", keep), func(t *testing.T) {
			h := newHousehold(t)
			h.keep = keep
			old, now, red, blue := filemeta.Owner{UID: 1000, GID: 100, Mode: 0o640}, filemeta.Owner{UID: 1001, GID: 100, Mode: 0o4755}, withColour("red"), withColour("blue")
			h.seen = map[string]catalog.Seen{"A/one": {Owner: &old, Attributes: &red}}
			h.scan(map[string]string{"A/one": "1", "A/two": "2"})
			w := h.newTape()
			w.pack("A/one", "A/two")
			w.record()
			h.seen["A/one"] = catalog.Seen{Owner: &now, Attributes: &blue}
			h.scan(map[string]string{"A/one": "new"})
			w.add("A/one")
			w.finish()

			want := map[string]Line{"A/one v1 outdated": {Owner: &old, Attributes: red}, "A/one v2": {Owner: &now, Attributes: blue}, "A/two v1": {}}
			for _, l := range w.lines() {
				name, _, _ := strings.Cut(strings.TrimPrefix(inShort(l), string(l.Kind)+" "), " in ")
				want, ok := want[name]
				if !keep.Owner {
					want.Owner = nil
				}
				if !keep.Attributes {
					want.Attributes = filemeta.Attributes{}
				}
				if !ok || !reflect.DeepEqual(l.Owner, want.Owner) || !reflect.DeepEqual(l.Attributes, want.Attributes) {
					t.Errorf("%s has %+v and %v", name, l.Owner, l.Attributes)
				}
			}
			text, err := os.ReadFile(filepath.Join(w.tape.FilesDir(), "_tapeshelf", "README.txt"))
			h.ok(err)
			if strings.Contains(string(text), `"owner" and "mode"`) != keep.Owner || strings.Contains(string(text), "setfattr") != keep.Attributes {
				t.Error("the README does not explain what the tape has, or more")
			}

			// They can be secret, so no copy of the catalog may have them either.
			if sets := storetest.Rows(t, h.store, "attribute_sets"); (sets > 0) != keep.Attributes {
				t.Errorf("the catalog has %d sets of attributes", sets)
			}
			if owners := storetest.Rows(t, h.store, "owners"); owners != 2 {
				t.Errorf("the catalog has %d owners", owners)
			}
		})
	}
}
