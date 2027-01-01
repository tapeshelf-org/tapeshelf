package restoring

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// losesEnd takes the end of the data from a tape with jobtest.LoseEnd or NotUnmounted, and with it these files,
// which the catalog has recorded. The tape does not count then, and the library knows it.
func (r *rig) losesEnd(cut func(testing.TB, *fake.Shelf, *fake.Tape, ...func(*jobtest.Hand)), tp *fake.Tape, number string, late ...string) {
	r.t.Helper()
	made, err := r.library.Tape(r.t.Context(), number)
	r.must(err)
	cut(r.t, r.shelf, tp, func(on *jobtest.Hand) {
		h := &hand{Hand: on, r: r}
		h.files(late...)
		h.Place(h.names, h.entries)
		ids, err := r.catalog.RecordWritten(r.t.Context(), made.Row, 2000, time.Now(), h.entries)
		r.must(err)
		r.must(r.catalog.Verified(r.t.Context(), ids, time.Now()))
	})
	r.change(func(tx *library.Tx) error { return tx.NoEnd(number) })
}

// Files that only a tape without an end of data has come back after a confirmation, and nobody is asked for the
// write-protect tab. What another tape has comes from that one. A file that the old index does not have is named, and the job
// goes on. The same is true in a drive that cannot say that the end is missing, because the library knows it.
func TestRestoreFromATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	for _, away := range []bool{false, true} {
		for _, silent := range []bool{false, true} {
			t.Run(fmt.Sprintf("away %t, silent %t", away, silent), func(t *testing.T) {
				with(t, func(t *testing.T, r *rig) {
					for _, name := range []string{"both", "only", "late", "a", "b"} {
						r.put("g/one/"+name, 50_000)
					}
					g := r.collect("g")
					r.scan()
					old, without := r.tape(g, 1, 1, func(h *hand) {
						h.files("g/one/both", "g/one/only")
						h.pack("g/one/pack-0001.tar", "g/one/a", "g/one/b")
					})
					good, second := r.tape(g, 1, 2, func(h *hand) { h.files("g/one/both") })
					cut := jobtest.LoseEnd
					if silent {
						cut = jobtest.NotUnmounted
					}
					r.losesEnd(cut, old, without, "g/one/late")
					r.drives(away, silent)
					// If the job read it from here, it would not come back.
					r.must(old.Corrupt("g/one/both", 10))
					sum, before := jobtest.Checksum(t, old), r.tree()

					r.refused(object{"files": r.selected("g/one/only")}, without)
					p := r.plan(r.all(g, "g", "back"))
					if got := numbers(p.Tapes); got != second+":1" || !slices.Equal(p.Rest.Damaged(), []string{without}) {
						t.Errorf("without a confirmation, the plan reads %s, and the rest is on %v", got, p.Rest.Damaged())
					}

					r.insert(old)
					id := r.queue(allowed(r.all(g, "g", "back")))
					r.asks(id, second)
					r.wantSome("back/g/one/only")
					r.insert(good)
					r.until(id, job.Done)
					r.wantNew(before, below("back", "g/one/both", "g/one/only", "g/one/a", "g/one/b"))
					r.says(id, without+" has no end of data, so it is read without LTFS", "“back/g/one/late” could not be restored: its tape does not have it where the catalog says",
						"4 files were restored", "1 could not be read.")
					if told := r.lines(id); strings.Contains(told, "write-protect tab") || strings.Count(told, "no end of data") != 1 {
						t.Errorf("the job says\n%s", told)
					}
					r.insert(nil)
					if jobtest.Checksum(t, old) != sum {
						t.Error("the job has changed the tape")
					}
					r.stays(without)
				})
			})
		}
	}
}

// Nobody knows before the job that the tape has no end of data. Once the job has found it out, the files need the
// same confirmation as those on every damaged tape.
func TestARestoreFindsNoEnd(t *testing.T) {
	t.Parallel()
	for _, silent := range []bool{false, true} {
		for _, confirmed := range []bool{false, true} {
			t.Run(fmt.Sprintf("silent %t, confirmed %t", silent, confirmed), func(t *testing.T) {
				with(t, func(t *testing.T, r *rig) {
					r.put("g/one/only", 50_000)
					g := r.collect("g")
					r.scan()
					old, number := r.tape(g, 1, 1, func(h *hand) { h.files("g/one/only") })
					jobtest.LoseEnd(t, r.shelf, old)
					r.drives(false, silent)
					before, params := r.tree(), r.all(g, "g", "back")
					if confirmed {
						params = allowed(params)
					}
					r.insert(old)
					id := r.queue(params)
					want, ends := map[string]string{}, job.Failed // none of its files came back
					if confirmed {
						want, ends = below("back", "g/one/only"), job.Done
					}
					r.until(id, ends)
					r.wantNew(before, want)
					r.stays(number)
					if tp, err := r.library.Tape(t.Context(), number); err != nil || tp.NoEndAt == nil {
						t.Errorf("the library has %+v, %v", tp, err)
					}
				})
			})
		}
	}
}
