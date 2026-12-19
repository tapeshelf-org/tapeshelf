package fixture

import (
	"errors"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// The snapshots, the tape and the collection are three places with the same facts.
func TestSnapshots(t *testing.T) {
	for _, s := range []Scenario{Everyday, Migration} {
		a := Open(s)
		got, err := a.Snapshots(t.Context(), docs)
		if err != nil {
			t.Fatal(err)
		}
		var size, files int64
		for i, one := range got.Taken {
			size += one.SizeBytes
			if older := got.Taken[i:]; len(older) > 1 {
				files = older[1].Files + one.New - one.Deleted
				if one.Files != files || one.Full {
					t.Errorf("%s: snapshot %d has %d files, want %d after the one before", s, one.ID, one.Files, files)
				}
			} else if !one.Full {
				t.Errorf("%s: the chain begins with changes", s)
			}
		}
		c := a.home.collection(docs)
		if used := a.home.tape("T009").Usage.Used(); size != used || size != c.Statistics.OnTapeBytes {
			t.Errorf("%s: the snapshots have %d bytes, the tape %d and the collection %d", s, size, used, c.Statistics.OnTapeBytes)
		}
		if got.Next == nil || got.Next.SizeBytes != c.waiting.bytes || got.Room != 36 {
			t.Errorf("%s: the next one is %+v, with room for %d", s, got.Next, got.Room)
		}
	}
	if got, err := Open(FreshInstall).Snapshots(t.Context(), docs); err != nil || len(got.Taken) > 0 || got.Next != nil {
		t.Errorf("right after the setup: %+v, %v", got, err)
	}
	for _, id := range []string{ps5, "nothing"} {
		if _, err := Open(Everyday).Snapshots(t.Context(), id); !isNotFound(err) {
			t.Errorf("%s: %v, want that there are none", id, err)
		}
	}
}

func isNotFound(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.NotFound
}
