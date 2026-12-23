package ontape

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
)

// The catalog learns from the lines of a manifest which version of a file each one is, and which others the
// tape has, wherever these are.
func TestDescribedVersions(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	w := h.newTape()
	texts := []string{"first", "second", "third"}
	for i, text := range texts {
		files := map[string]string{"A/large": text, "A/packed": "packed " + text}
		if i == 0 {
			files["A/one"] = "1"
		}
		h.scan(files)
		if i == 0 {
			w.add("A/one")
		}
		if text == "third" {
			w.part("A/large", 0, 2)
			w.part("A/large", 2, 5)
		} else {
			w.add("A/large")
		}
		w.pack("A/packed")
		w.record()
	}
	w.finish()
	f, err := Open(t.Context(), w.volume)
	h.ok(err)
	var got []string
	h.ok(f.Described(t.Context(), 2, func(lines []catalog.Described, _ []int) error {
		for _, l := range lines {
			one := fmt.Sprint(l.Path, " ", l.Version, ":")
			if l.WrittenAt.IsZero() {
				t.Errorf("nobody knows when %s was written", l.Path)
			}
			for n, text := range texts {
				for _, other := range l.Others {
					if other.SHA256 == sha256.Sum256([]byte(text)) || other.SHA256 == sha256.Sum256([]byte("packed "+text)) {
						one += fmt.Sprintf(" %d %t", n+1, other.Newer)
					}
				}
			}
			got = append(got, one)
		}
		return nil
	}))
	slices.Sort(got)
	want := []string{
		"A/large 1: 2 true 3 true", "A/large 2: 1 false 3 true", "A/large 3: 1 false 2 false", "A/large 3: 1 false 2 false", "A/one 1:",
		"A/packed 1: 2 true 3 true", "A/packed 2: 1 false 3 true", "A/packed 3: 1 false 2 false",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the lines are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
