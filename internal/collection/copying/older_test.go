package copying

import (
	"errors"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// The collection has moved to a new tape, and the old one goes on counting as copy 2 of it. Then the new
// tape gets more files and is full, so a job makes an ordinary copy 2. The old tape is not replaced by it.
func TestACopyBesideAnOlderOne(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		_, old := r.original()
		r.open, r.target = true, library.Target{Collection: "games", Volume: 1, Copy: 1, Instead: true, Moves: true}
		tp, number := r.original()
		r.must(r.library.Change(t.Context(), func(t *library.Tx) error {
			return errors.Join(t.Complete(number), t.TakePlace(number, true))
		}))
		want := func(when string, sets, copies int) {
			t.Helper()
			if one := r.tapeOf(old); one.Condition != library.OK || one.Copy != 2 || one.PartOf != number || one.ReplacedBy != "" {
				t.Errorf("%s, the old tape is %+v", when, one)
			}
			all, err := r.library.Volumes(t.Context(), "games")
			r.must(err)
			if v := all[0]; len(all) != 1 || v.OlderSets != sets || len(v.Older) != 1 || v.Older[0].Tape != old || v.GoodCopies() != copies {
				t.Errorf("%s, the volumes are %+v", when, all)
			}
			for _, one := range r.recorded(old) {
				if !one.Verified {
					t.Errorf("%s, %+v does not count", when, one)
				}
			}
		}
		want("after the move", 1, 2)

		r.wait(time.Hour)
		usage := r.tapeOf(number).Usage
		r.must(r.library.Change(t.Context(), func(t *library.Tx) error { return errors.Join(t.Written(number, usage), t.Fill(number)) }))
		want("after more files", 0, 1)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if j := r.serve(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		made := r.get(id).Tapes[1]
		r.wantCopyOf(tp, number, r.copies[0], made)
		want("after the copy "+made, 0, 2)
	})
}

// After a recovery of the catalog, a newer tape can lack files of an older copy, so the answer does not say
// that it has all of them. A first copy is an older one only for that reason.
func TestRefusesAnOlderCopy(t *testing.T) {
	for number, want := range map[int]string{
		1: "T001 is an older copy of T012, and copies are made only of the newer tape. The catalog does not have every file of T001 on T012, so it is still needed.",
		2: "T001 is an older copy of T012, and copies are made only of the newer tape. Copy that one when it is full.",
	} {
		p := Plan{Block: BlockOlder, From: library.Tape{ID: "T001", Copy: number, PartOf: "T012"}}
		if err := p.Refused(); err == nil || err.Error() != want {
			t.Errorf("copy %d: %v, want %s", number, err, want)
		}
	}
	p := Plan{Block: BlockOlder, From: library.Tape{ID: "T001", Copy: 1, PartOf: "T012", PartOfIs: library.Lost}}
	want := "T001 is an older copy of T012, and copies are made only of the newer tape, which is lost. Rebuild T012: the job takes files from T001 too."
	if err := p.Refused(); err == nil || err.Error() != want {
		t.Errorf("without T012: %v, want %s", err, want)
	}
}
