package tape_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

type spooled struct{ tape.Spooled }

type wrapped struct{ tape.Volume }

func (w wrapped) Unwrap() tape.Volume { return w.Volume }

type closed struct{ tape.Volume }

func TestAs(t *testing.T) {
	t.Parallel()
	s := &spooled{}
	for _, tt := range []struct {
		name string
		v    tape.Volume
		want bool
	}{
		{"the volume itself", s, true},
		{"wrapped twice", wrapped{wrapped{s}}, true},
		{"another volume", wrapped{closed{}}, false},
		{"behind one that does not say what it wraps", wrapped{closed{s}}, false},
		{"nothing", nil, false},
	} {
		if got, ok := tape.As[tape.Spooled](tt.v); ok != tt.want || ok && got != tape.Spooled(s) {
			t.Errorf("%s: %v, %v", tt.name, got, ok)
		}
	}
}
