package plan

import (
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
)

// with makes its test parallel.
func with(t *testing.T, f func(t *testing.T)) {
	t.Parallel()
	synctest.Test(t, f)
}

// cases runs what it gets as cases, and makes the test parallel.
func cases(t *testing.T, f func(t *testing.T)) {
	t.Parallel()
	each(t, f)
}

func each(t *testing.T, f func(t *testing.T)) {
	for _, name := range []string{"a", "b"} {
		t.Run(name, f)
	}
}

func TestBothParallel(t *testing.T) {
	t.Parallel()
	t.Run("a", func(t *testing.T) { t.Parallel() })
}

func TestHelperMakesItParallel(t *testing.T) {
	cases(t, func(t *testing.T) { with(t, func(t *testing.T) {}) })
}

// The other tests that use the same helper have parallel cases.
func TestCasesOneAfterTheOther(t *testing.T) {
	each(t, func(t *testing.T) {})
}

func TestWithoutCases(t *testing.T) {
	with(t, func(t *testing.T) {
		if err := exec.Command("true").Run(); err != nil {
			t.Error(err)
		}
	})
}

// In a bubble, nothing can have cases. These are methods of something else.
func TestOtherMethods(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		Planner{}.Run("a", func(p Planner) { p.Parallel() })
	})
}

// This test needs the whole environment.
//
// Not parallel: it changes PATH, which the programs of the other tests
// need.
func TestException(t *testing.T) {
	t.Setenv("PATH", os.TempDir())
	t.Run("a", func(t *testing.T) { t.Parallel() })
}

// A test without parallel cases holds up nobody for long, and may say why it is alone.
//
// Not parallel: it counts goroutines.
func TestAlone(t *testing.T) {}

type suite struct{}

// It is a method, so it is no test.
func (suite) TestMethod(t *testing.T) {
	t.Run("a", func(t *testing.T) { t.Parallel() })
}
