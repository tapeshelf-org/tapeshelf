package plan

import (
	"testing"
	"testing/synctest"
)

type rig struct {
	t    *testing.T
	size int
}

func newRig(t *testing.T) *rig { return &rig{t: t} }

func (r *rig) start() *rig {
	r.t.Parallel()
	return r
}

type embedding struct{ *testing.T }

// with makes its test parallel, and runs it on the fake clock.
func with(t *testing.T, f func(*rig)) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { f(newRig(t)) })
}

// each runs what it gets as cases.
func each(t *testing.T, f func(t *testing.T, size int)) {
	for _, size := range []int{1, 2} {
		t.Run("size", func(t *testing.T) { f(t, size) })
	}
}

func fits(size int) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		if !Fits(size) {
			t.Error("does not fit")
		}
	}
}

var cases = map[string]func(*testing.T){"small": fits(1)}
