//go:build scale

package archiving

import "testing"

func init() { thorough = true }

// See TestInterruptedAtEveryMoment.
func TestInterruptedAtEveryMomentInEveryWay(t *testing.T) { interruptAll(t, 1) }

// See TestRandomCourses.
func TestManyRandomCourses(t *testing.T) { randomCourses(t, 1000, 1400, 0) }

// See TestRandomCoursesWithASpool.
func TestManyRandomCoursesWithASpool(t *testing.T) { randomCourses(t, 2000, 2400, spoolSizes...) }

// See TestSeveralVolumesInterrupted.
func TestSeveralVolumesInterruptedInEveryWay(t *testing.T) { interruptVolumes(t, 1) }

func TestTapeEndsAnywhereInEveryWay(t *testing.T) { endAnywhere(t, 1) }
