package plantest

import "testing"

// Case is a helper of another package.
func Case(t *testing.T, name string, f func(t *testing.T)) {
	t.Run(name, func(t *testing.T) {
		t.Parallel()
		f(t)
	})
}
