package rebuilding

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// on returns the place of a file on a tape.
func (r *rig) on(number, name string) catalog.Location {
	r.t.Helper()
	row, all := r.tapeOf(number).Row, r.known(name).Locations
	i := slices.IndexFunc(all, func(l catalog.Location) bool { return l.Tape == row })
	if i < 0 {
		r.t.Fatalf("%s is not on %s", name, number)
	}
	return all[i]
}

func (r *rig) change(f func(catalog.Tx) error) {
	r.t.Helper()
	r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) error { return f(catalog.In(r.t.Context(), q)) }))
}

// cannotRead stores what a check of a tape could not read there. It names all such files of one pack at once.
func (r *rig) cannotRead(number string, names ...string) {
	r.t.Helper()
	bad := map[int64][]int64{}
	for _, name := range names {
		l := r.on(number, name)
		offset := int64(0)
		if l.Pack != 0 {
			offset = l.Offset
		}
		bad[l.TapeFile] = append(bad[l.TapeFile], offset)
	}
	for id, offsets := range bad {
		r.change(func(c catalog.Tx) error { return c.Checked(id, offsets, true) })
	}
}

// readsAgain is a check of a tape that reads one of these files after all.
func (r *rig) readsAgain(number, name string) {
	r.t.Helper()
	r.change(func(c catalog.Tx) error { return c.Checked(r.on(number, name).TapeFile, nil, true) })
}

// readUpTo says that a check has read a tape up to a file.
func (r *rig) readUpTo(number, name string) {
	r.t.Helper()
	l := r.on(number, name)
	r.change(func(c catalog.Tx) error {
		return c.ReadUpTo(l.Tape, catalog.Recorded{ID: l.TapeFile, Partition: l.Partition, Block: l.Block}, time.Now())
	})
}

// said is such as "T101 2 without T001, needed by 5".
func said(all []Unread) string {
	var text []string
	for _, u := range all {
		one := fmt.Sprint(u.Tape.ID, " ", u.Files)
		if u.Without != "" {
			one += " without " + u.Without
		}
		if u.Job != 0 {
			one += fmt.Sprint(", needed by ", u.Job)
		}
		text = append(text, one)
	}
	return cmp.Or(strings.Join(text, "; "), "nothing")
}

func (r *rig) wantUnread(number string, gone bool, want string) {
	r.t.Helper()
	all, err := r.kind.UnreadForRebuild(r.t.Context(), number, gone)
	r.must(err)
	if got := said(all); got != want {
		r.t.Errorf("for %s, gone %t, it says %q, want %q", number, gone, got, want)
	}
}

// Before a rebuild, somebody learns which tape the job will not ask for although only that one has a file.
func TestUnreadForRebuild(t *testing.T) {
	t.Parallel()
	const lost = library.Lost
	for _, tt := range []struct {
		name  string
		do    func(r *rig)
		is    library.Condition // of T001
		want  string            // for the plan
		wants string            // as if T001 were lost; the same if empty
	}{
		{"every file can be read", func(r *rig) { r.deletes("a/2", "b/two") }, lost, "nothing", ""},
		{"the NAS has it", func(r *rig) { r.cannotRead("T101", "a/2", "b/two") }, lost, "nothing", ""},
		{"files and one of a pack", func(r *rig) { r.deletes("a/2", "b/two", "b/three"); r.cannotRead("T101", "a/2", "b/two") }, lost, "T101 2", ""},
		{"a part of a file", func(r *rig) { r.deletes("c/large"); r.cannotRead("T101", "c/large") }, lost, "T101 1", ""},
		{"an empty file", func(r *rig) { r.deletes("b/empty"); r.cannotRead("T101", "b/empty") }, lost, "nothing", ""},
		{"a check has read it again", func(r *rig) { r.deletes("a/2"); r.cannotRead("T101", "a/2"); r.readsAgain("T101", "a/2") }, lost, "nothing", ""},
		{"the other tape is damaged", func(r *rig) { r.deletes("a/2"); r.cannotRead("T101", "a/2"); r.mark("T101", library.Damaged) }, lost, "T101 1", ""},
		{"the other tape is lost", func(r *rig) { r.deletes("a/2"); r.cannotRead("T101", "a/2"); r.mark("T101", lost) }, lost, "nothing", ""},
		{"the tape still counts", func(r *rig) { r.deletes("a/2"); r.cannotRead("T101", "a/2") }, library.OK, "nothing", "T101 1 without T001"},
		{"nobody has read the damaged tape", func(r *rig) { r.deletes("a/2"); r.cannotRead("T101", "a/2") }, library.Damaged, "T101 1 without T001", ""},
		{"a check has read the damaged tape", func(r *rig) { r.deletes("a/2"); r.cannotRead("T101", "a/2"); r.readUpTo("T001", "a/3") }, library.Damaged, "nothing", "T101 1 without T001"},
		{"a check came only up to another file", func(r *rig) {
			r.deletes("a/2", "b/two")
			r.cannotRead("T101", "a/2", "b/two")
			r.readUpTo("T001", "a/2")
		}, library.Damaged, "T101 1 without T001", "T101 2 without T001"},
		{"the damaged tape does not have it either", func(r *rig) {
			r.deletes("a/2", "a/3")
			r.cannotRead("T101", "a/2", "a/3")
			r.readUpTo("T001", "a/3")
			r.cannotRead("T001", "a/2")
		}, library.Damaged, "T101 1 without T001", "T101 2 without T001"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				if tt.is != library.OK {
					r.mark("T001", tt.is) // first, because it forgets what was read
				}
				tt.do(r)
				r.wantUnread("T001", false, tt.want)
				r.wantUnread("T001", true, cmp.Or(tt.wants, tt.want))
			})
		})
	}
}

// The tape that the job has made lacks files, and the copy that has them could not be read there.
func TestUnreadForWhatIsMissing(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.damaged()
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.insert(r.tape("T001"))
		r.done(id)
		r.wantOn("T002", "b/two", "c/large")
		r.wantUnread("T002", false, "nothing")
		r.cannotRead("T101", "b/two")
		r.wantUnread("T002", false, "T101 1")
		r.wantUnread("T001", false, "nothing") // its place is taken
	})
}

func TestUnreadIsRefused(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.wantUnread("T999", false, "nothing") // nothing is unreadable, so nobody looks
		r.deletes("a/2")
		r.cannotRead("T101", "a/2")
		if _, err := r.kind.UnreadForRebuild(t.Context(), "T999", false); !isNotFound(err) {
			t.Errorf("an unknown tape gets %v", err)
		}
	})
}

// Another tape is this copy of the volume already, so nobody rebuilds the lost one.
func TestUnreadWhereThePlaceIsTaken(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.mark("T001", library.Lost)
		r.deletes("a/2")
		r.cannotRead("T101", "a/2")
		r.wantUnread("T001", false, "T101 1")
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tapes, err := q.ListTapes(t.Context())
			if err != nil {
				return err
			}
			one := tapes[slices.IndexFunc(tapes, func(o gen.Tape) bool { return o.ID == r.tapeOf("T101").Row })]
			return q.SetTape(t.Context(), gen.SetTapeParams{
				ID: one.ID, Copy: 1, UsedBytes: one.UsedBytes, CapacityBytes: one.CapacityBytes, WrittenAt: one.WrittenAt,
				FullAt: one.FullAt, Condition: one.Condition, Place: one.Place, Version: one.Version,
			})
		}))
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "T101 is already copy 1")
		r.wantUnread("T001", false, "nothing")
	})
}

func isNotFound(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.NotFound
}

func (m *moving) wantUnreadMove(want string) {
	m.t.Helper()
	all, err := m.mover.UnreadForMove(m.t.Context(), "games", 7)
	m.must(err)
	if got := said(all); got != want {
		m.t.Errorf("the plan of the move says %q, want %q", got, want)
	}
}

// Only T001, which was kept, has two files, and the last check could not read them there.
func TestUnreadForMove(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.kept()
		m.cannotRead("T001", "a/1", "a/2", "b/two")
		m.wantUnreadMove("nothing") // the NAS has them
		m.deletesAll()
		m.wantUnreadMove("T001 2") // a/1 is on T003 too
		m.wantUnread("T001", false, "T001 2")
		m.wantUnread("T001", true, "nothing")
		if all, err := m.mover.UnreadForMove(t.Context(), "nobody", 7); len(all) != 0 || err != nil {
			t.Errorf("an unknown collection gets %v, %v", all, err)
		}
		if all, err := m.mover.UnreadForMove(t.Context(), "games", 5); len(all) != 0 || err != nil {
			t.Errorf("tapes of the same generation are not moved, and it says %v, %v", all, err)
		}
		m.drives.Set() // the new drive has no jobs yet, and the plan is there
		m.wantUnreadMove("T001 2")

		m.readsAgain("T001", "a/2")
		m.wantUnreadMove("T001 1")
		m.cannotRead("T003", "a/1")
		m.wantUnreadMove("T001 2") // the job reads T003 whatever a check has said, so it is not named
		m.readsAgain("T001", "a/1")
		m.wantUnreadMove("T001 1")
	})
}

// A damaged older copy is no source of a move, so the page names what only that one has.
func TestLeftByMove(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		want := func(want string) {
			t.Helper()
			all, err := m.mover.LeftByMove(t.Context(), "games", 7)
			m.must(err)
			if got := said(all); got != want {
				t.Errorf("the move leaves behind %q, want %q", got, want)
			}
		}
		m.kept()
		m.deletesAll()
		want("nothing") // the older copy counts, so the job reads it
		m.mark("T001", library.Damaged)
		m.unlisted("T003", true)
		want("T001 2") // a/1 is on T003 too
		if all, err := m.mover.LeftByMove(t.Context(), "games", 5); len(all) != 0 || err != nil {
			t.Errorf("tapes of the same generation are not moved, and it says %v, %v", all, err)
		}
		if all, err := m.mover.LeftByMove(t.Context(), "nobody", 7); len(all) != 0 || err != nil {
			t.Errorf("an unknown collection gets %v, %v", all, err)
		}
	})
}

// If the NAS has all of it, the tape matters only if nobody knows everything that is on it.
func TestLeftByMoveWithoutAList(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.kept()
		m.mark("T001", library.Damaged)
		for _, unlisted := range []bool{false, true} {
			m.unlisted("T001", unlisted)
			all, err := m.mover.LeftByMove(t.Context(), "games", 7)
			m.must(err)
			if unlisted != (len(all) == 1 && all[0].Files == 0 && all[0].Tape.ID == "T001") {
				t.Errorf("unlisted %t: %+v", unlisted, all)
			}
		}
	})
}

// A job that needs the tape for another file is named, because nobody can check the tape at the same time.
func TestUnreadWhileAJobNeedsIt(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.mark("T001", library.Lost)
		r.deletes("a/2", "b/two")
		r.cannotRead("T101", "a/2")
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		r.waitsFor(id, "T101")
		r.wantUnread("T001", false, fmt.Sprint("T101 1, needed by ", id))
	})
}

// No drive here reads the tape, so nobody can check it.
func TestUnreadOnATapeNoDriveReads(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.mark("T001", library.Lost)
		r.deletes("a/2")
		r.cannotRead("T101", "a/2")
		c := r.kind.c
		c.Drives = onlyNew{}
		all, err := New(c).UnreadForRebuild(t.Context(), "T001", false)
		if len(all) != 0 || err != nil {
			t.Errorf("it says %s, %v", said(all), err)
		}
	})
}

type onlyNew struct{}

func (onlyNew) List() []drives.Drive {
	return []drives.Drive{{DriveInfo: tape.DriveInfo{Generation: 9}, Role: drives.RoleAll}}
}
