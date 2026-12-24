package collection

import (
	"cmp"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// As few tapes as possible are read. Each case has the files with the numbers of the tapes that have them. A number
// from 7 on is a suspect tape, which comes last.
func TestFewestTapes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, files, want string }{
		{"nothing", "", ""},
		{"one tape has everything", "12 12 23", "2"},
		{"the lower number of two that have the same", "12 12", "1"},
		{"each has something of its own", "1 2 3", "123"},
		{"the second most is on the others too", "12 12 12 1 1 23 3 3", "13"},
		{"the first one is on the others too", "12 12 13 13 2 3", "23"},
		{"a suspect tape has the most", "18 18 28 8", "128"},
		{"a suspect tape has the most of what only suspect ones have", "78 78 8 1", "18"},
		{"the same tape twice, as with two copies of a file on it", "11 11 2", "12"},
	} {
		tape := func(n rune) library.Tape { return library.Tape{Row: int64(n - '0'), Suspect: n >= '7'} }
		var parts []wanted
		for file := range strings.FieldsSeq(tt.files) {
			p := wanted{files: 1}
			for _, n := range file {
				p.from = append(p.from, tape(n))
			}
			parts = append(parts, p)
		}
		better := func(a, b library.Tape) int {
			if a.Suspect != b.Suspect {
				if b.Suspect {
					return -1
				}
				return 1
			}
			return cmp.Compare(a.Row, b.Row)
		}
		got := ""
		chosen := fewest(parts, func(a, b library.Tape) bool { return a.Suspect == b.Suspect }, better)
		for n := '1'; n <= '9'; n++ {
			for _, c := range chosen {
				if c.Row == int64(n-'0') {
					got += string(n)
				}
			}
		}
		if got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
