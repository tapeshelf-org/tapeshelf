package relay

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// listed are drives for Config.Drives.
type listed []drives.Drive

func (l listed) List() []drives.Drive { return l }

// Of several pairs that could make a copy, the drive that finishes open volumes writes, and then the
// newest one. docs/product.md, "A copy with two drives", "Which two drives", has the rule.
func TestWhichDriveWritesTheCopy(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, drives string // the serial number, the generation and the role, the oldest first
		want         string
	}{
		{"the only one that may write", "A5:read_only B5:all", "B"},
		{"the newer one", "A5:read_only B6:all C7:all", "C"},
		{"also if it came first", "A7:all B6:all C5:read_only", "A"},
		{"the one that finishes comes before the newer one", "A5:read_only B6:finish_volumes C7:all", "B"},
		{"no drive can read the original", "A8:all B8:all", ""},
		{"nobody may write", "A5:read_only B6:read_only", ""},
	} {
		var all listed
		for word := range strings.FieldsSeq(tt.drives) {
			name, role, _ := strings.Cut(word, ":")
			d := drives.Drive{Role: drives.Role(role), State: drives.StateIdle}
			d.Serial = name[:1]
			if _, err := fmt.Sscan(name[1:], &d.Generation); err != nil {
				t.Fatal(err)
			}
			all = append(all, d)
		}
		b := &Base{Config: Config{Drives: all}}
		got := ""
		if w := b.Couple(5, 0, 5, false); w != nil {
			got = w.Serial
		}
		if got != tt.want {
			t.Errorf("%s: %q writes, want %q", tt.name, got, tt.want)
		}
	}
}
