package settings

import (
	"slices"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// The sample data has the names of a new catalog, each with an amount, and together the
// 3.2 GB of the mockup.
func TestNamesThatAreAlwaysLeftOut(t *testing.T) {
	t.Parallel()
	want, err := collection.New(storetest.New(t), events.New(), nil).Patterns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e, err := fixture.Open(fixture.Everyday).Exclusions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.Patterns, want) {
		t.Errorf("the names are %q, a new catalog has %q", e.Patterns, want)
	}
	bytes := int64(0)
	for i, c := range e.Counted {
		if bytes += c.Bytes; c.Pattern != want[i] {
			t.Errorf("amount %d is for %q, want %q", i, c.Pattern, want[i])
		}
	}
	if len(e.Counted) != len(want) || bytes/100_000_000 != 32 {
		t.Errorf("%d names have %d bytes", len(e.Counted), bytes)
	}
}
