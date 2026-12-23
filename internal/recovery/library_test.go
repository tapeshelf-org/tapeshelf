package recovery

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// What two tapes say about each other, in both orders.
func TestWhetherTwoTapesBelongTogether(t *testing.T) {
	t.Parallel()
	day := func(n int) time.Time { return time.Date(2026, 6, n, 12, 0, 0, 0, time.UTC) }
	listed := func(number, uuid string, at int) *collected {
		return &collected{Info: ontape.Info{Tape: number, VolumeUUID: uuid, WrittenAt: day(at)}}
	}
	// with has a copy of the catalog of a library, which has these tapes besides.
	with := func(c *collected, library string, names []string, others ...*collected) *collected {
		c.Library, c.Names, c.Knows = library, names, map[string]string{c.Info.VolumeUUID: c.Info.Tape}
		for _, o := range others {
			c.Knows[o.Info.VolumeUUID] = o.Info.Tape
		}
		return c
	}
	second := listed("T002", "two", 2)
	for name, tt := range map[string]struct {
		a, b *collected
		want bond
	}{
		"only lists":                          {listed("T001", "one", 1), second, unclear},
		"the same name":                       {with(listed("T001", "one", 1), "x", nil), with(listed("T002", "two", 2), "x", nil), ours},
		"an earlier name":                     {with(listed("T001", "one", 1), "x", nil), with(listed("T002", "two", 2), "z", []string{"y", "x"}), ours},
		"another name":                        {with(listed("T001", "one", 1), "x", nil), with(listed("T002", "two", 2), "z", nil), theirs},
		"another name, and it knows the tape": {with(listed("T001", "one", 1), "x", nil), with(listed("T002", "two", 2), "z", nil, listed("T001", "one", 1)), ours},
		"a list that it knows":                {with(listed("T003", "three", 3), "x", nil, second), second, ours},
		"a list that it does not know":        {with(listed("T003", "three", 3), "x", nil), second, theirs},
		"a list that is newer":                {with(listed("T001", "one", 1), "x", nil), second, unclear},
		"a newer list with a number that is taken": {
			with(listed("T001", "one", 1), "x", nil, listed("T002", "somebody else's", 1)), second, theirs,
		},
		"a known tape with another number": {with(listed("T003", "three", 3), "x", nil, listed("T004", "two", 2)), second, theirs},
		"without a UUID":                   {with(listed("T003", "three", 3), "x", nil, listed("T002", "", 2)), listed("T002", "", 2), theirs},
	} {
		if got, back := bondOf(tt.a, tt.b), bondOf(tt.b, tt.a); got != tt.want || back != tt.want {
			t.Errorf("%s: %d, and in the other order %d, want %d", name, got, back, tt.want)
		}
	}
}

// A library came back from the lists of two of its three tapes, so what it writes then has another name of it. The
// catalog is lost once more. Only a tape that both know says that they are of the same library, and then the third
// tape belongs to it too, which the newest catalog does not know.
func TestALibraryWithTwoNames(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		for _, tp := range []*fake.Tape{docs, music} {
			r.must(tp.Corrupt(copied, 100))
		}
		r.lose()
		r.read(docs)
		r.read(music)
		r.must(r.setup.End(r.Context()))
		r.drive.mu.Lock()
		r.drive.reading = false
		r.drive.mu.Unlock()
		_, err := r.collections.AddFolder(r.Context(), "docs", collection.NewFolder{Path: filepath.Join(r.nas, "docs"), IncludeSubfolders: true})
		r.must(err)
		one, err := r.collections.Get(r.Context(), "docs")
		r.must(err)
		zero := int64(0) // the settings of the lost collection are in no list
		_, err = r.collections.Update(r.Context(), "docs", one.Version, collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: &zero, KeepOpenAbove: &zero}})
		r.must(errors.Join(err, docs.ClearFaults(), music.ClearFaults()))
		r.put(map[string]string{"docs/Three/new.bin": strings.Repeat("new", 10_000)})
		r.archive("docs", docs)

		r.lose()
		r.read(docs)
		r.has(true, "T002 source, T003 wanted")
		r.says(r.read(games), "This tape belongs to another tapeshelf")
		r.read(music)
		r.has(true, "T002 source, T003 read")
		r.read(games)
		if got := r.ended(); got != "T001 ok; T002 ok; T003 ok" {
			r.Errorf("the tapes are %s", got)
		}
		if names := r.rows("SELECT * FROM library_names"); len(names) != 1 {
			r.Errorf("the library has the other names %v", names)
		}
		r.must(r.setup.End(r.Context()))
		r.says(r.read(games), "with a warning: false")
		r.has(false, "")
	})
}
