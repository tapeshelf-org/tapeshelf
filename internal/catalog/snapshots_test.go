package catalog

import (
	"slices"
	"testing"
)

func TestSnapshotNumbers(t *testing.T) {
	for text, want := range map[string][]int{"": nil, "1": {1}, "1-3": {1, 2, 3}, "2 4-5 9": {2, 4, 5, 9}} {
		var made SnapshotNumbers
		for _, n := range want {
			made = made.with(n)
		}
		if made.String() != text {
			t.Errorf("%v is %q, want %q", want, made, text)
		}
		read, err := ParseSnapshotNumbers(text)
		if err != nil || !slices.Equal(read, made) {
			t.Errorf("%q is read as %v, %v", text, read, err)
		}
		for n := range 12 {
			if read.Has(n) != slices.Contains(want, n) {
				t.Errorf("%q has %d: %v", text, n, read.Has(n))
			}
		}
	}
	// A tape is foreign input.
	for _, text := range []string{"0", "-1", "a", "1,2", "3-2", "2 1", "1-3 3", "1 ", " 1", "1-", "1-2-3"} {
		if read, err := ParseSnapshotNumbers(text); err == nil {
			t.Errorf("%q is read as %v", text, read)
		}
	}
}
