//go:build scale

package e2e

// The power is cut at every moment of powercut_test.go.
func init() { thorough = true }
