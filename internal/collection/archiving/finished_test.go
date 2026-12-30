package archiving

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
)

// A copy of the catalog says that its job was finished only if that is certain.
func TestFinishedWhenItMadeTheCopy(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change   func(*checkpoint)
		snapshot bool
		want     bool
	}{
		"finished":                         {func(*checkpoint) {}, false, true},
		"without files that were not read": {func(c *checkpoint) { c.Left = 2 }, false, true},
		"another volume":                   {func(c *checkpoint) { c.UUID = "other" }, false, false},
		"no volume yet":                    {func(c *checkpoint) { c.UUID = "" }, false, false},
		"not described yet":                {func(c *checkpoint) { c.DescribedFrom = time.Time{} }, false, false},
		"the tape was full too early":      {func(c *checkpoint) { c.End = noSpace }, false, false},
		"a file goes on on the next tape":  {func(c *checkpoint) { c.End = filled }, false, false},
		"the tape is suspect":              {func(c *checkpoint) { c.End = untrue }, false, false},
		"an item had no room":              {func(c *checkpoint) { c.Dropped = c.Volume }, false, false},
		"an item had no room before":       {func(c *checkpoint) { c.Dropped = c.Volume - 1 }, false, true},
		"nothing was right":                {func(c *checkpoint) { c.Read = job.Amount{} }, false, false},
		"no snapshot":                      {func(*checkpoint) {}, true, false},
		"a snapshot":                       {func(c *checkpoint) { c.Taken = &catalog.Snapshot{} }, true, true},
		"a snapshot without new files":     {func(c *checkpoint) { c.Taken, c.Read = &catalog.Snapshot{}, job.Amount{} }, true, true},
		"a snapshot that goes on":          {func(c *checkpoint) { c.Taken, c.End = &catalog.Snapshot{}, noSpace }, true, false},
	} {
		c := checkpoint{Volume: 2, Own: worktape.Own{Tape: "T002", UUID: "own"}, DescribedFrom: time.Now(), Read: job.Amount{Bytes: 5, Files: 1}}
		tt.change(&c)
		if got := c.finished("own", tt.snapshot); got != tt.want {
			t.Errorf("%s: finished is %t", name, got)
		}
		if c.UUID == "" && c.finished("", tt.snapshot) {
			t.Errorf("%s: it was finished on no volume", name)
		}
	}
}
