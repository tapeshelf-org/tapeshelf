package rebuilding

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// merged writes a tape of an earlier move by hand, with the volumes from first to last, and lets the
// library decide what the tapes are, as after a recovery of the catalog.
func (m *moving) merged(first, last int, all ...onOld) string {
	m.t.Helper()
	m.first = first
	m.volume(last, all...)
	m.first = 0
	number := fmt.Sprintf("T%03d", len(m.old))
	m.recovered(number)
	return number
}

// recovered says again what a tape says about itself.
func (m *moving) recovered(number string) {
	m.t.Helper()
	t := m.tapeOf(number)
	m.must(m.library.Change(m.t.Context(), func(tx *library.Tx) error {
		return tx.CloseDescribed(library.Described{UUID: t.UUID, WrittenAt: *t.WrittenAt, Full: true, Usage: t.Usage})
	}))
}

// kept writes two volumes and a newer tape for both that lacks a single file and one of a pack of the
// first volume, and does not say so. Only T001 has them.
func (m *moving) kept() {
	m.t.Helper()
	m.volume(1, one("a/1"), one("a/2"), packOf("b/one"), packOf("b/two"))
	m.volume(2, one("e/1"), one("e/2"))
	m.wait(2e9)
	m.merged(1, 2, one("a/1"), packOf("b/one"), one("e/1"), one("e/2"))
	m.remember()
	m.isNow("T001 1 of T003", "T002 replaced", "T003 1")
}

// isNow checks which copies tapes are, and of which other one.
func (m *moving) isNow(want ...string) {
	m.t.Helper()
	for _, one := range want {
		t := m.tapeOf(one[:4])
		is := t.ID + " " + string(t.Condition)
		if t.Condition == library.OK {
			is = fmt.Sprint(t.ID, " ", t.Copy)
		}
		if t.PartOf != "" {
			is += " of " + t.PartOf
		}
		if is != one {
			m.t.Errorf("it is %q now, want %q", is, one)
		}
	}
}

// deletesAll deletes everything from the NAS.
func (m *moving) deletesAll() {
	m.t.Helper()
	var all []string
	for name := range m.has {
		all = append(all, name)
	}
	slices.Sort(all)
	m.deletes(all...)
}

// What only an older copy has comes along with one drive and with two.
func TestMoveWithAKeptTape(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.kept()
		m.free.Store(1e15)
		m.deletesAll()
		id := m.start()
		m.done(id)
		m.wantMoved("T004", []string{"T001", "T002", "T003"})
		m.wantEmpty()
		m.wantSays(id, "2 files that other copies of the volume have are not on T003", "6 files of T003 are on T004. 2 files came from T001.")
		if from := m.moved(id).Tapes[0].From; len(from) != 1 || from[0].Older.Files != 2 || from[0].Files != 6 {
			t.Errorf("the job says %+v", from)
		}
		_, err := m.mover.Replace(t.Context(), id, Replacement{})
		m.must(err)
		m.isNow("T001 replaced", "T002 replaced", "T003 replaced", "T004 1")
	})
}

// Nobody finds the kept tape. The new tape lacks its files and says so, and the old one goes on counting,
// because they are only there.
func TestMoveWithoutTheKeptTape(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.kept()
		m.deletesAll()
		m.must(m.tape("T001").MakeUnreadable("a/2", 10))
		id := m.start()
		m.done(id)
		m.wantMoved("T004", []string{"T001", "T002", "T003"}, "a/2")
		m.notReplaced(id, Replacement{}, "1 file is missing on the new tapes", map[string]any{"missing_files": int64(1)})
		_, err := m.mover.Replace(t.Context(), id, Replacement{Missing: 1})
		m.must(err)
		m.isNow("T001 1 of T004", "T002 replaced", "T003 replaced", "T004 1")
	})
}

// A power cut at any moment of the way changes nothing in that.
func TestPowerCutWithAKeptTape(t *testing.T) {
	t.Parallel()
	for n := 2; n <= 32; n += 6 {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			withMoves(t, false, func(t *testing.T, m *moving) {
				m.kept()
				m.deletesAll()
				held, release := m.drive.HoldAfter(n)
				id := m.start()
				if j := m.serve(id, until(held)); j.State.Finished() {
					t.Fatalf("the job has only %d operations", len(m.drive.Operations()))
				}
				restart := m.crash()
				go release()
				restart()
				m.done(id)
				m.wantMoved(m.last(id), []string{"T001", "T002", "T003"})
				m.stillCount("T001", "T003")
				m.wantEmpty()
			})
		})
	}
}

// stillCount says that some tapes count as before, and that nothing is left on their lists.
func (m *moving) stillCount(numbers ...string) {
	m.t.Helper()
	for _, number := range numbers {
		if t := m.tapeOf(number); t.Condition != library.OK || t.Missing != 0 {
			m.t.Errorf("%s is %s now and lacks %d files", number, t.Condition, t.Missing)
		}
	}
}

// The first copy of a merged tape is lost, and copy 2 has everything. An old tape of one volume does not
// come in its place, because then the other volume and the later files would be left out.
func TestMoveFromTheCopyOfAMergedTape(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.volume(1, one("a/1"))
		m.volume(2, one("e/1"), one("e/old"))
		m.wait(2e9)
		m.merged(1, 2, one("a/1"), one("e/1"), one("e/2"))
		m.isNow("T001 replaced", "T002 1 of T003", "T003 1")
		m.copy, m.first = 2, 1
		m.volume(2, one("a/1"), one("e/1"), one("e/2"))
		m.copy, m.first = 0, 0
		m.recovered("T103")
		m.mark("T003", library.Lost)
		m.deletesAll()
		id := m.start()
		m.done(id)
		if from := m.moved(id).Tapes; len(from) != 1 || len(from[0].From) != 1 || !strings.HasPrefix(from[0].From[0].Tape, "T10") || from[0].First != 1 {
			t.Errorf("the files come from %+v", from)
		}
		if missing := m.tapeOf(m.last(id)).Missing; missing != 0 {
			t.Errorf("the new tape lacks %d files", missing)
		}
		_, err := m.mover.Replace(t.Context(), id, Replacement{})
		m.must(err)
		for _, name := range []string{"a/1", "e/1", "e/2", "e/old"} {
			if on := m.counted()[name]; on[m.tapeOf(m.last(id)).Row] == 0 {
				t.Errorf("%s is not on the new tape: %v", name, on)
			}
		}
	})
}

// The second copy can have a file that the first one does not have, too. As long as the new tape lacks it,
// the copy is not replaced.
func TestReplaceWithMoreOnACopy(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.volume(1, one("a/1"), one("a/2"))
		m.open, m.copy = true, 2
		m.volume(1, one("a/1"), one("a/2"))
		id := m.start()
		m.done(id)
		m.adds("T101", "a/late")
		m.notReplaced(id, Replacement{}, "T101 has 1 file that T002 does not have.", map[string]any{"tapes": []string{"T101"}})
		m.isNow("T001 1", "T101 2")
	})
}

// The newer tape is new enough already, so nothing moves. Somebody has to know which tape is still needed.
func TestNothingToMoveBesideAKeptTape(t *testing.T) {
	t.Parallel()
	t.Run("without one", func(t *testing.T) {
		withMovesTo(t, 6, false, jobtest.Everywhere, func(t *testing.T, m *moving) {
			m.next = 6
			m.volume(1, one("e/1"))
			m.refused("conflict", "nothing on tapes that are older than LTO-6, so there is nothing to move.")
		})
	})
	t.Run("with one", func(t *testing.T) {
		withMovesTo(t, 6, false, jobtest.Everywhere, func(t *testing.T, m *moving) {
			m.volume(1, one("a/1"), one("a/2"))
			m.wait(2e9)
			m.next = 6
			m.merged(1, 1, one("a/1"))
			m.isNow("T001 1 of T002", "T002 1")
			m.refused("conflict", "T001 has 1 file that the catalog does not have on T002, and a move does not bring them there. Keep T001")
		})
	})
}

// What only an older copy has comes from the NAS if that still has it, however the two tapes have their
// files: in a pack, alone, in part, empty, or twice. If the NAS gives a file of a pack, and
// then the whole pack comes from the older copy, that file counts once.
func TestMoveBesideAnOlderCopyWithTheNAS(t *testing.T) {
	t.Parallel()
	large, twice := content("c/large"), content("twice")
	part := onOld{path: "c/large", content: large[:partSize], whole: large}
	for name, tt := range map[string]struct {
		older, newer []onOld
		meanwhile    func(*moving) // with the NAS
		nas, others  int64         // how many files come from there
	}{
		"a file of a pack": {
			older: []onOld{one("a/1"), one("a/2"), packOf("b/one"), packOf("b/two")}, newer: []onOld{one("a/1"), packOf("b/one")}, nas: 2,
		},
		"another pack": {
			older: []onOld{packOf("b/two"), packOf("b/three")}, newer: []onOld{packOf("b/one")}, nas: 2,
		},
		"in a pack there and alone here": {
			older: []onOld{packOf("b/one"), packOf("b/two"), packOf("b/three")}, newer: []onOld{one("b/one"), packOf("b/two")}, nas: 1,
		},
		"alone there and in a pack here": {
			older: []onOld{one("b/one"), one("b/two")}, newer: []onOld{packOf("b/one"), packOf("b/three")}, nas: 1,
		},
		"a part of a large file": {
			older: []onOld{part, packOf("b/two")}, newer: []onOld{packOf("b/one")}, nas: 2,
		},
		"a part there and the whole file here": {
			older: []onOld{part, packOf("b/two")}, newer: []onOld{one("c/large"), packOf("b/one")}, nas: 1,
		},
		"an empty file": {
			older: []onOld{one("a/empty"), packOf("b/empty"), packOf("b/two")}, newer: []onOld{packOf("b/one")}, nas: 1,
		},
		"the same content twice": {
			older: []onOld{{path: "b/x", content: twice, pack: true}, {path: "b/y", content: twice, pack: true}, {path: "a/z", content: twice}}, newer: []onOld{packOf("b/one")}, nas: 3,
		},
		"it has changed on the NAS": {
			older: []onOld{one("a/2"), packOf("b/two"), packOf("b/three")}, newer: []onOld{packOf("b/one")}, nas: 1, others: 2,
			meanwhile: func(m *moving) { m.put("a/2", twice); m.put("b/two", twice) },
		},
		"an older version of a file": {
			older: []onOld{one("a/1"), {path: "b/one", content: twice, pack: true}, packOf("b/two")},
			newer: []onOld{{path: "a/1", content: []byte("newer")}, packOf("b/one")}, nas: 1, others: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, m *moving, two bool) {
				m.volume(1, tt.older...)
				m.volume(2, one("e/1"))
				m.wait(2e9)
				m.merged(1, 2, append(tt.newer, one("e/1"))...)
				m.isNow("T001 1 of T003", "T002 replaced", "T003 1")
				if tt.meanwhile != nil {
					tt.meanwhile(m)
				}
				m.free.Store(1e15)
				id := m.start()
				m.done(id)
				m.wantMoved("T004", []string{"T001", "T002", "T003"})
				m.wantEmpty()
				if from := m.moved(id).Tapes[0].From[0]; from.FromNAS != tt.nas || from.FromOthers != tt.others || from.Missing != 0 || len(m.made) != 1 {
					t.Errorf("the job has used %d tapes and says %+v", len(m.made), from)
				}
				if tt.others > 0 {
					m.wantSays(id, fmt.Sprintf("%s came from the NAS. %s came from T001.", relay.Count(tt.nas, "file"), relay.Count(tt.others, "file")))
				}
				_, err := m.mover.Replace(t.Context(), id, Replacement{})
				m.must(err)
				m.isNow("T001 replaced", "T002 replaced", "T003 replaced", "T004 1")
			})
		})
	}
}

// A tape with two packs of an item loses a file of the second one, and the NAS has it. The new pack does
// not take the name of the first one.
func TestTheNASCompletesTheSecondPack(t *testing.T) {
	t.Parallel()
	second := func(name string) onOld { return onOld{path: name, content: content(name), pack: true, next: true} }
	all := []onOld{one("a/1"), packOf("b/one"), packOf("b/two"), second("b/three"), second("b/four")}
	t.Run("move", func(t *testing.T) {
		bothWays(t, func(t *testing.T, m *moving, two bool) {
			m.volume(1, all...)
			m.free.Store(1e15)
			m.must(m.tape("T001").MakeUnreadable("b/pack-0002.tar", 40_000))
			id := m.start()
			m.done(id)
			m.wantMoved("T002", []string{"T001"})
			m.wantEmpty()
		})
	})
	t.Run("rebuild", func(t *testing.T) {
		withMovesTo(t, 5, false, jobtest.Everywhere, func(t *testing.T, m *moving) {
			m.volume(1, all...)
			m.must(m.tape("T001").MakeUnreadable("b/pack-0002.tar", 40_000))
			m.suspect("T001")
			id, err := m.queue(Request{Tape: "T001"})
			m.must(err)
			m.done(id)
			m.isNow("T001 replaced", "T002 1")
			if len(m.made) != 1 {
				t.Errorf("the job has used %d tapes", len(m.made))
			}
			for _, f := range all {
				if on := m.counted()[f.path]; on[m.tapeOf("T002").Row] != 1 {
					t.Errorf("%s is on %v", f.path, on)
				}
			}
		})
	})
}

// An old tape has two versions of a file, and the new one gets both, each with the name that it had.
func TestMoveTwoVersionsOnOneTape(t *testing.T) {
	bothWays(t, func(t *testing.T, m *moving, two bool) {
		m.volume(1, onOld{path: "a/1", content: []byte("older")}, onOld{path: "a/1", content: []byte("newer"), as: "_tapeshelf/versions/2/a/1"}, one("a/2"))
		m.free.Store(1e15)
		m.done(m.start())
		m.wantMoved("T002", []string{"T001"})
		for name, want := range map[string]string{"a/1": "older", "_tapeshelf/versions/2/a/1": "newer"} {
			if has, err := m.tape("T002").ReadFile(name); err != nil || string(has) != want {
				t.Errorf("%s has %q, %v", name, has, err)
			}
		}
		if len(m.made) != 1 {
			t.Errorf("the job has used %d tapes", len(m.made))
		}
	})
}
