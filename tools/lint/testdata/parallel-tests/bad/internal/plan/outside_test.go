package plan_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan/plantest"
)

func TestHelperOfAnotherPackage(t *testing.T) {
	plantest.Case(t, "a", func(t *testing.T) {
		if !plan.Fits(1) {
			t.Error("does not fit")
		}
	})
}
