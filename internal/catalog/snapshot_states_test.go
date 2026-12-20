package catalog_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// Before a job has finished its snapshot, only the description of the tape has it.
func TestSnapshotCountsWhenItIsDone(t *testing.T) {
	st := storetest.New(t)
	filled := catalogtest.Fill(t, st, 300)
	tape := filled.Tapes[0]
	var slug string
	do := func(f func(catalog.Tx) error) {
		t.Helper()
		if err := st.WriteTx(t.Context(), func(q *gen.Queries) error { return f(catalog.In(t.Context(), q)) }); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, everybody, onTape int) {
		t.Helper()
		do(func(tx catalog.Tx) error {
			all, err := tx.Snapshots(filled.Collection)
			if err != nil {
				return err
			}
			on, err := tx.SnapshotsOnTape(tape)
			if len(all) != everybody || len(on) != onTape {
				t.Errorf("%s, there are %d snapshots, and the tape has %d; want %d and %d", when, len(all), len(on), everybody, onTape)
			}
			return err
		})
	}
	do(func(tx catalog.Tx) error {
		all, err := tx.Collections()
		slug = all[0].Slug
		return err
	})
	freeze := func(job int64) (id int64) {
		do(func(tx catalog.Tx) (err error) { id, err = tx.Freeze(slug, job, catalogtest.Now); return err })
		return id
	}
	put := func(id int64) {
		do(func(tx catalog.Tx) error { _, err := tx.PutSnapshotOnTape(id, tape, 1, true); return err })
	}

	first := freeze(1)
	want("frozen", 0, 0)
	put(first)
	want("on its tape", 0, 1)
	do(func(tx catalog.Tx) error { return tx.TakeSnapshotOffTape(first) })
	want("off the tape", 0, 0)
	put(first)
	do(func(tx catalog.Tx) error { return tx.SnapshotDone(first) })
	want("done", 1, 1)

	// The end of another job takes only its own one.
	put(freeze(2))
	want("the second on its tape", 1, 2)
	do(func(tx catalog.Tx) error { return tx.ForgetSnapshotOf(2) })
	do(func(tx catalog.Tx) error { return tx.ForgetSnapshotOf(1) })
	want("the second given up", 1, 1)
}
