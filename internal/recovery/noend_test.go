package recovery

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote/remotetest"
)

// stands says what the catalog has of each tape: its condition, and how many of its files are known and count.
func (r *rig) stands() string {
	r.Helper()
	all, err := r.library.Tapes(r.Context())
	r.must(err)
	var text []string
	for _, t := range all {
		one := fmt.Sprintf("%s %s", t.ID, t.Condition)
		if t.NoEndAt != nil {
			one += " without an end"
		}
		if t.PartOf != "" {
			one += " beside " + t.PartOf
		}
		files := r.rows(fmt.Sprintf("SELECT count(*) AS n, coalesce(sum(readable), 0) AS counts FROM tape_files WHERE tape_id = %d", t.Row))
		text = append(text, strings.TrimSpace(one+" "+strings.Join(files, " ")))
	}
	return strings.Join(text, "\n")
}

// losesEnd takes the end of the data from a tape.
func (r *rig) losesEnd(t *fake.Tape) {
	r.Helper()
	r.insert(nil)
	jobtest.LoseEnd(r, r.shelf, t)
}

// One of three tapes has no end of data, whichever it is and whenever it is read, here or in another
// computer. The guard of the rig fails the test if anything could change it.
func TestRecoverFromATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	for lost := range 3 {
		for n, order := range [][]int{{0, 1, 2}, {2, 1, 0}} {
			away := (lost+n)%2 == 1
			t.Run(fmt.Sprintf("away %t, T00%d, %v", away, lost+1, order), func(t *testing.T) {
				with(t, func(r *rig) {
					var tapes [3]*fake.Tape
					tapes[0], tapes[1], tapes[2] = r.three()
					want := strings.Split(r.stands(), "\n")
					r.losesEnd(tapes[lost])
					before := r.trees(tapes[:]...)
					if away {
						far, _ := remotetest.Away(r.T, r.drive)
						r.far = far
					}
					r.lose()
					for _, i := range order {
						told := r.read(tapes[i])
						if says := strings.Contains(told, "has no end of data"); says != (i == lost) || strings.Contains(told, "write-protect tab") {
							r.Errorf("about T00%d, the job says\n%s", i+1, told)
						}
					}
					s := r.has(true, "T001 read, T002 read, T003 source")
					for _, one := range s.Tapes {
						if one.WrittenAt == nil || (one.NoEndAt != nil) != (one.ID == fmt.Sprintf("T00%d", lost+1)) {
							r.Errorf("the page has %s, written at %v, without an end since %v", one.ID, one.WrittenAt, one.NoEndAt)
						}
					}
					id := fmt.Sprintf("T00%d", lost+1)
					n, _, _ := strings.Cut(strings.TrimPrefix(want[lost], id+" ok "), " ")
					want[lost] = id + " damaged without an end " + n + " counts=0"
					if got := r.stands(); got != strings.Join(want, "\n") {
						r.Errorf("the catalog has\n%s\nwant\n%s", got, strings.Join(want, "\n"))
					}
					if r.trees(tapes[:]...) != before {
						r.Error("something has changed on a tape")
					}
				})
			})
		}
	}
}

// A tape that the catalog in use does not know is added with its files, also if the job is cut off in the middle.
func TestReadATapeWithoutAnEnd(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, _ := r.three()
		want := strings.Split(r.stands(), "\n")
		r.losesEnd(docs)
		r.lose()
		r.read(games)
		r.goesOn()
		told := r.read(docs)
		r.says(told, "T002 has no end of data")
		r.adds("T002", true, "")
		want[1] = "T002 damaged without an end n=3 counts=0"
		if got := r.stands(); got != strings.Join(want[:2], "\n") {
			r.Errorf("the catalog has\n%s\nwant\n%s", got, strings.Join(want[:2], "\n"))
		}
		// Once more, with the files that are there already.
		before := r.stands()
		r.read(docs)
		if got := r.stands(); got != before {
			r.Errorf("after the second time, the catalog has\n%s\nwant\n%s", got, before)
		}
	})
}

// The drive cannot say that the end is missing. What the catalog in use knows counts too, so nobody has to close
// the tab of a tape that was not unmounted.
func TestRecoverInADriveThatCannotSayIt(t *testing.T) {
	with(t, func(r *rig) {
		silent, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: 1000, EndUnknown: true})
		r.must(err)
		games, docs, _ := r.three()
		r.losesEnd(docs)
		r.close()
		r.insert(nil)
		r.drive = &guarded{Drive: silent, t: r.T, reading: true}
		r.open(r.TempDir())
		told := r.read(docs)
		r.says(told, "T002 has no end of data")
		r.has(true, "T001 wanted, T002 source")
		r.read(games)
		if got := r.stands(); !strings.Contains(got, "T002 damaged without an end") {
			r.Errorf("the catalog has\n%s", got)
		}
		r.goesOn()
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.NoEnd("T001") }))
		r.insert(nil)
		jobtest.NotUnmounted(r, r.shelf, games)
		if told := r.read(games); !strings.Contains(told, "T001 has no end of data") || strings.Contains(told, "write-protect tab") {
			r.Errorf("the job says\n%s", told)
		}
	})
}

// The tape to which a collection has moved has no end of data. The old tapes do not give way to it, whether the files
// come from the copy of the catalog or from the lists. TestTheOrderOfRecoveredTapes of the library has every order.
func TestNothingGivesWayToATapeWithoutAnEnd(t *testing.T) {
	with(t, func(r *rig) {
		all := r.twoAndMoved()
		r.losesEnd(all[2])
		recovers := func(order ...int) {
			r.Helper()
			r.lose()
			for _, i := range order {
				r.read(all[i])
			}
			if got, _ := r.counts(); got != "T001 ok with 2, T002 ok with 2, T003 damaged with 0" {
				r.Errorf("in the order %v, the tapes are %s", order, got)
			}
			r.ended()
		}
		recovers(2, 1, 0)
		for _, tp := range all {
			r.must(tp.Corrupt(copied, 100))
		}
		recovers(0, 2, 1)
	})
}

// A check has closed a tape that was not unmounted properly, and the tape itself says that it is open. To read the
// catalog from it once more does not open it again.
func TestATapeThatACheckHasClosedStaysClosed(t *testing.T) {
	t.Parallel()
	for _, interrupted := range []bool{true, false} {
		t.Run(fmt.Sprint(interrupted), func(t *testing.T) {
			with(t, func(r *rig) {
				tp := r.one()
				r.goesOn()
				r.insert(nil)
				if interrupted {
					jobtest.NotUnmounted(r, r.shelf, tp)
				}
				r.must(tp.SetWriteProtected(true))
				r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.CloseForGood("T001") }))
				for range 2 {
					r.read(tp)
					if one, err := r.library.Tape(r.Context(), "T001"); err != nil || one.Full != interrupted {
						r.Errorf("T001 is %+v, %v", one, err)
					}
				}
			})
		})
	}
}
