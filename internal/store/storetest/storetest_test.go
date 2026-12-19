package storetest

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func TestNewReturnsSeparateMigratedDatabases(t *testing.T) {
	first, second := New(t), New(t)
	err := first.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "k", Value: "v"})
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := second.Read().ListSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("the second database has %v, want nothing", got)
	}
}

// Hundreds of tests will call New. The fastest of several calls is measured, so
// that a busy machine does not fail the test.
func TestNewIsFast(t *testing.T) {
	New(t) // migrates the template
	fastest := time.Hour
	for range 10 {
		started := time.Now()
		New(t)
		fastest = min(fastest, time.Since(started))
	}
	t.Logf("fastest call: %s", fastest)
	if fastest >= 50*time.Millisecond {
		t.Errorf("New takes %s, want less than 50ms", fastest)
	}
}
