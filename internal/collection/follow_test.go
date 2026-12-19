package collection

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

func TestFollowChoice(t *testing.T) {
	t.Parallel()
	jobs := []job.Unfinished{
		{ID: 1, Kind: WriteJob, Started: true, ItemsFixed: true}, {ID: 2, Kind: WriteJob, Started: true}, {ID: 3, Kind: "copy"}, {ID: 4, Kind: "verify", Started: true}, {ID: 5, Kind: WriteJob},
	}
	for _, test := range []struct {
		name           string
		jobs           []job.Unfinished
		left           int64
		follow, remove []int64
	}{
		{"no jobs", nil, 0, nil, nil},
		{"less is left", jobs, 1, []int64{2, 5}, nil},
		{"nothing is left", jobs, 0, nil, []int64{2, 5}},
		{"only one that writes already", jobs[:1], 0, nil, nil},
	} {
		if follow, remove := followChoice(test.jobs, test.left); !slices.Equal(follow, test.follow) || !slices.Equal(remove, test.remove) {
			t.Errorf("%s: %v follow and %v leave, want %v and %v", test.name, follow, remove, test.follow, test.remove)
		}
	}
}
