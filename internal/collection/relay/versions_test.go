package relay

import (
	"fmt"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
)

// Each version gets a number between those of the older and the newer ones on the tape, if there is one.
func TestNumbersOfVersions(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		there  []aged
		names  []string // of the files on the tape that the catalog does not know
		coming []int64
		files  []int64 // the ages; 0 is unknown
		want   string
		lost   bool // the order cannot be kept
	}{
		"nothing is there":              {files: []int64{3, 1, 2}, want: "[3 1 2]"},
		"after an older one with a gap": {there: []aged{{2, 1}}, files: []int64{2}, want: "[3]"},
		"in a gap":                      {there: []aged{{1, 1}, {3, 3}}, files: []int64{2, 4}, want: "[2 4]"},
		"before the first":              {there: []aged{{2, 5}}, files: []int64{4}, want: "[1]"},
		"others still come":             {coming: []int64{1, 3}, files: []int64{4, 2}, want: "[4 2]"},
		"no room for one that comes":    {there: []aged{{1, 2}}, coming: []int64{1}, files: []int64{3}, want: "[2]"},
		"no room":                       {there: []aged{{1, 2}}, files: []int64{1}, want: "[2]", lost: true},
		"no room among newer ones":      {there: []aged{{1, 2}, {2, 3}}, files: []int64{1, 4}, want: "[3 4]", lost: true},
		"a name is in use":              {names: []string{"a"}, files: []int64{1, 2}, want: "[2 3]"},
		"nobody knows the age":          {files: []int64{0, 7}, want: "[2 1]"},
	} {
		on := newFolder("")
		for _, name := range tt.names {
			on.add(&File{Name: name, Size: 1})
		}
		for _, a := range tt.there {
			on.add(&File{Name: nameWith(a.number), Size: 1})
		}
		names, err := namesOn(t.Context(), onTape{on})
		if err != nil {
			t.Fatal(err)
		}
		k := &versions{of: map[int64]catalog.OneOfSeveral{}}
		n := &numbers{naming: names, k: k, names: make([]string, len(tt.files))}
		of := &versionsOf{there: tt.there, coming: tt.coming}
		for i, age := range tt.files {
			k.of[int64(i+1)] = catalog.OneOfSeveral{N: age}
			n.files = append(n.files, unnamed{path: "a", ids: []int64{int64(i + 1)}})
			of.files = append(of.files, i)
		}
		kept := n.number("a", of)
		var got []int
		for _, name := range n.names {
			_, number := ontape.Version(name)
			got = append(got, number)
		}
		if fmt.Sprint(got) != tt.want || kept == tt.lost {
			t.Errorf("%s: the numbers are %v and kept is %v, want %s and %v", name, got, kept, tt.want, !tt.lost)
		}
	}
}

func nameWith(number int) string {
	if number == 1 {
		return "a"
	}
	return fmt.Sprintf("_tapeshelf/versions/%d/a", number)
}
