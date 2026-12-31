package job

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// A job can end while its drive is missing, and then nobody asks about it any more.
func TestForgetJobsThatHaveEnded(t *testing.T) {
	e := New(Config{})
	e.missing[1], e.missing[2] = time.Now(), time.Now()
	e.forget([]*gen.Job{{ID: 2}, {ID: 3}})
	if _, stays := e.missing[2]; !stays || len(e.missing) != 1 {
		t.Errorf("it still knows %v", e.missing)
	}
}
