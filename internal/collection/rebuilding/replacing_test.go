package rebuilding

import (
	"crypto/sha256"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// notReplaced says that Replace refuses something and changes nothing.
func (m *moving) notReplaced(id int64, r Replacement, says string, details map[string]any) {
	m.t.Helper()
	before, err := m.library.Tapes(m.t.Context())
	m.must(err)
	_, err = m.mover.Replace(m.t.Context(), id, r)
	if f, ok := errors.AsType[*fault.Error](err); !ok || !strings.Contains(f.Message, says) || details != nil && !reflect.DeepEqual(f.Details, details) {
		m.t.Errorf("Replace gives %v, want %q with %v", err, says, details)
	}
	after, err := m.library.Tapes(m.t.Context())
	m.must(err)
	if !reflect.DeepEqual(before, after) {
		m.t.Errorf("a refusal has changed the tapes from %+v to %+v", before, after)
	}
}

// unfinished adds a job that needs a tape, and returns how to remove it.
func (m *moving) unfinished(collection, number string) (id int64, remove func()) {
	m.t.Helper()
	m.must(m.store.WriteTx(m.t.Context(), func(q *gen.Queries) (err error) {
		id, err = q.AddJob(m.t.Context(), gen.AddJobParams{Kind: Name, Collection: collection, Tapes: `["` + number + `"]`, Params: "{}", State: "paused", Rank: 1000, Access: "read"})
		return err
	}))
	return id, func() {
		m.must(m.store.WriteTx(m.t.Context(), func(q *gen.Queries) error { return q.DeleteJob(m.t.Context(), id) }))
	}
}

// What has changed between the end of the job and the button. Nothing may be lost then.
func TestReplaceLooksAtEverythingOnceMore(t *testing.T) {
	withMoves(t, true, func(t *testing.T, m *moving) {
		m.three()
		m.mover.Capacity = m.tapeOf("T001").Usage.Used() + m.tapeOf("T002").Usage.Used() + 1
		id := m.start()
		m.done(id)
		m.wantMoved("T004", []string{"T001", "T002"})
		m.wantMoved("T005", []string{"T003"})

		for collection, number := range map[string]string{"games": "T099", "": "T002"} {
			other, remove := m.unfinished(collection, number)
			m.notReplaced(id, Replacement{}, "still works on the collection or with one of its tapes", map[string]any{"job": other})
			remove()
		}
		other, remove := m.unfinished("", "T005")
		m.notReplaced(id, Replacement{}, "still works", map[string]any{"job": other})
		remove()

		// Either everything happens or nothing: the power fails before the transaction ends.
		cut := errors.New("the power is gone")
		if err := m.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx, err := m.library.In(t.Context(), q)
			if err != nil {
				return err
			}
			all, err := replace(t.Context(), q, tx, id, Replacement{})
			if err != nil || len(all) != 5 {
				t.Errorf("%d tapes, %v", len(all), err)
			}
			return cut
		}); !errors.Is(err, cut) {
			t.Error(err)
		}
		m.wantOld()
		m.wantMoved("T004", []string{"T001", "T002"})

		// One of the two new tapes is damaged, so nothing takes the place of anything.
		m.must(m.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Damage("T005") }))
		m.notReplaced(id, Replacement{}, "What is on T003 is on no new tape yet.", map[string]any{"tapes": []string{"T003"}})
		m.wantOld()
		again := m.start()
		m.done(again)
		m.wantMoved("T006", []string{"T003"})
		_, err := m.mover.Replace(t.Context(), again, Replacement{})
		m.must(err)
		for number, want := range map[string]library.Condition{"T003": library.Replaced, "T004": library.OK, "T005": library.Replaced, "T006": library.OK} {
			if got := m.tapeOf(number).Condition; got != want {
				t.Errorf("%s is %s, want %s", number, got, want)
			}
		}
	})
}

// adds says that a file is on a tape too, which was read back there.
func (m *moving) adds(number, name string) {
	m.t.Helper()
	m.put(name, content(name))
	m.scan(name)
	f := m.known(name)
	entries := []catalog.Written{{Size: f.Size, Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256(content(name))}}}
	ids, err := m.catalog.RecordWritten(m.t.Context(), m.tapeOf(number).Row, 1, time.Now(), entries)
	m.must(errors.Join(err, m.catalog.Verified(m.t.Context(), ids, time.Now())))
}

// An old tape can get a file after the new one was made, such as one that somebody has found again.
func TestReplaceWithMoreOnTheOldTape(t *testing.T) {
	withMoves(t, true, func(t *testing.T, m *moving) {
		m.volume(1, one("a/1"))
		m.open = true
		m.volume(2, one("e/1"))
		m.remember()
		id := m.start()
		m.done(id)
		m.adds("T002", "a/late")
		m.notReplaced(id, Replacement{}, "T002 has 1 file that T003 does not have.", map[string]any{"tapes": []string{"T002"}})
		m.wantOld()
	})
}

// A damaged older copy has files that nothing else has, and the job has not read it. Nobody loses them without
// having seen their number, also if the old tape that came to the new one is lost by now.
func TestReplaceWithFilesLeftBehind(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.kept()
		m.deletesAll()
		m.mark("T001", library.Damaged)
		id := m.start()
		m.done(id)
		two := map[string]any{"left_behind_files": int64(2), "tapes": []string{"T001"}}
		says := "2 files are only on T001. The move leaves that behind, because its job does not read an older copy that is marked as damaged."
		m.notReplaced(id, Replacement{}, says, two)
		m.notReplaced(id, Replacement{Missing: 2}, "Nothing is missing on the new tapes now", nil) // another number
		m.notReplaced(id, Replacement{Left: 1}, says, two)
		m.notReplaced(id, Replacement{Unknown: true}, says, two)

		// Nobody knows how many files there are that the catalog does not know.
		m.unlisted("T001", true)
		const unknown = "T001 can have files that the catalog does not know. The move leaves them behind"
		m.notReplaced(id, Replacement{Left: 2}, unknown, two)
		m.notReplaced(id, Replacement{Unknown: true}, says, two)
		m.mark("T003", library.Lost)
		m.notReplaced(id, Replacement{Left: 2}, unknown, two)
		m.unlisted("T001", false)
		m.notReplaced(id, Replacement{}, says, two)

		for _, name := range []string{"a/2", "b/two"} {
			m.put(name, content(name))
		}
		m.scan("a/2") // back on the NAS
		m.notReplaced(id, Replacement{Left: 2}, "1 file is only on T001.", map[string]any{"left_behind_files": int64(1), "tapes": []string{"T001"}})
		m.scan("b/two")
		m.notReplaced(id, Replacement{Left: 1}, "The move leaves no file behind now", map[string]any{"left_behind_files": int64(0), "tapes": []string{}})
		_, err := m.mover.Replace(t.Context(), id, Replacement{Unknown: true}) // which changes nothing if the catalog knows all
		m.must(err)
		m.isNow("T001 replaced", "T003 replaced", "T004 1")
	})
}

// With the right number and the field for what nobody knows, the new tape takes its place.
func TestReplaceAllTheSame(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.kept()
		m.deletesAll()
		m.mark("T001", library.Damaged)
		m.unlisted("T001", true)
		id := m.start()
		m.done(id)
		_, err := m.mover.Replace(t.Context(), id, Replacement{Left: 2, Unknown: true})
		m.must(err)
		m.isNow("T001 replaced", "T004 1")
	})
}

// A rebuild ends by itself, where nobody could answer. It leaves such a tape as it is.
func TestRebuildBesideADamagedOlderCopy(t *testing.T) {
	withMovesTo(t, 5, false, jobtest.Everywhere, func(t *testing.T, m *moving) {
		m.kept()
		m.deletes("a/2", "b/two")
		m.mark("T001", library.Damaged)
		m.isNow("T001 damaged of T003")
		m.must(m.tape("T003").MakeUnreadable("e/1", 0))
		number := m.rebuilds("T003")
		m.isNow("T001 damaged of "+number, "T003 replaced", number+" 1")
	})
}
