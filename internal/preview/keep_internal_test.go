package preview

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

func TestWhatStaysWithoutADate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for setting, want := range map[string]bool{"all": true, "10y": true, "5y": true, "1y": true, "none": false} {
		if got := keeps(setting, catalog.PhotoDetails{}, false, now); got != want {
			t.Errorf("%s: an undated photo stays = %t, want %t", setting, got, want)
		}
	}
}
