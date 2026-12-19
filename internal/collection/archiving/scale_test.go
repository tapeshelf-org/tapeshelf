//go:build scale

package archiving

import "testing"

// See TestInterruptedAtEveryMoment.
func TestInterruptedAtEveryMomentInEveryWay(t *testing.T) { interruptAll(t, 1) }

// See TestRandomCourses.
func TestManyRandomCourses(t *testing.T) { randomCourses(t, 1000, 1400) }

func TestTapeEndsAnywhereInEveryWay(t *testing.T) { endAnywhere(t, 1) }
