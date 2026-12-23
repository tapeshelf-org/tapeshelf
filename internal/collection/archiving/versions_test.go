package archiving

import (
	"fmt"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// numbersOf returns under which numbers a tape has a file.
func (r *rig) numbersOf(tp *fake.Tape, file string) (numbers []int) {
	r.t.Helper()
	files, err := tp.Files()
	r.must(err)
	for _, f := range files {
		if name, number := ontape.Version(f.Path); name == file {
			numbers = append(numbers, number)
		}
	}
	return numbers
}

// A file changes again and again, and each version goes on the same tape. If that tape is known to lack one,
// the number of it stays free, because somebody can add it later.
func TestVersionsKeepTheirOrder(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		const file = "ps5/one/large"
		r.item("ps5/one")
		r.collect("ps5")
		archive := func() {
			r.scan()
			r.finish(r.queue("ps5"))
		}
		wants := func(tp *fake.Tape, want string) {
			t.Helper()
			if got := fmt.Sprint(r.numbersOf(tp, file)); got != want {
				t.Errorf("the tape has the numbers %s, want %s", got, want)
			}
		}
		one, two := r.blank(), r.blank()
		r.insert(one)
		archive()
		r.replace(file, 160_000, false)
		archive()
		wants(one, "[1 2]")

		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.Fill("T001") }))
		r.item("ps5/two")
		r.insert(two)
		archive()
		rows := map[string]int64{}
		for _, known := range r.tapes() {
			rows[known.ID] = known.Row
		}
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return catalog.In(t.Context(), q).MissOfOlder(rows["T002"], rows["T001"])
		}))
		for _, want := range []string{"[3]", "[3 4]"} {
			r.replace(file, 170_000, false)
			archive()
			wants(two, want)
		}
	})
}
