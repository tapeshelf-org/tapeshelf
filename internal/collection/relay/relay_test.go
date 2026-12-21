package relay

import "testing"

// The staging folder takes the data of the whole tape, and about 10 % more but at most 100 GB, so
// that write jobs keep their room: 10 % and 1 GB. "Copying a tape" in docs/product.md has the rule.
func TestRoomInStaging(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		used, want int64
	}{
		{"an empty tape", 0, 1e9},
		{"a small tape", 20e9, 20e9 + 2e9 + 1e9},
		{"10 % is under 100 GB", 800e9, 800e9 + 80e9 + 1e9},
		{"10 % is just 100 GB", 1_000e9, 1_000e9 + 100e9 + 1e9},
		{"a full LTO-5 tape", 1_500e9, 1_500e9 + 100e9 + 1e9},
		{"a full LTO-9 tape", 18_000e9, 18_000e9 + 100e9 + 1e9},
	} {
		if got := Needs(tt.used); got != tt.want {
			t.Errorf("%s: %d bytes need %d bytes, want %d", tt.name, tt.used, got, tt.want)
		}
	}
}
