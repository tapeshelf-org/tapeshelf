package ejecting_test

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/ejecting"
)

func TestDueWorkDoesNotKeepATape(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"check", "copy"} {
		t.Run(kind, func(t *testing.T) {
			with(t, 5, func(t *testing.T, r *rig) {
				r.engine.Stop() // No job is queued; only the ejector and registry need to run.
				r.insert("T001")
				in := r.loaded().Cartridge
				formatted, copies := time.Now(), 1
				if kind == "check" {
					formatted = formatted.AddDate(-2, 0, 0)
				} else {
					copies = 2
				}
				ctx := t.Context()
				r.must(r.store.WriteTx(ctx, func(q *gen.Queries) error {
					collection, err := catalog.In(ctx, q).Add(catalog.Collection{
						Slug: "games", Name: "Games", Kind: "archive", State: "active", LabelName: "Games", Copies: copies, Settings: "{}",
					})
					if err != nil {
						return err
					}
					volume, err := q.AddVolume(ctx, gen.AddVolumeParams{CollectionID: collection, Number: 1})
					if err != nil {
						return err
					}
					row, err := q.ReserveTape(ctx, gen.ReserveTapeParams{Prefix: "T", Number: 1, Digits: 3, VolumeID: &volume.ID, Copy: 1, JobID: new(int64(1))})
					if err != nil {
						return err
					}
					if err := q.BeginTape(ctx, gen.BeginTapeParams{ID: row.ID, BegunAt: new(formatted.Unix()), Cartridge: in.Cartridge, Generation: 5, Barcode: new("T00001L5")}); err != nil {
						return err
					}
					return q.FormatTape(ctx, gen.FormatTapeParams{ID: row.ID, VolumeUuid: &in.Volume.UUID, FormattedAt: new(formatted.Unix())})
				}))
				cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
				r.must(err)
				current, err := settings.Open(ctx, cfg, r.store)
				r.must(err)
				lib := library.New(r.store, r.bus, current)
				if kind == "check" {
					tp, err := lib.Tape(ctx, "T001")
					r.must(err)
					if tp.State != library.StateCheckDue || tp.NextCheckAt == nil || tp.NextCheckAt.After(time.Now()) {
						t.Fatalf("the loaded tape is not due for a check: %+v", tp)
					}
				} else {
					r.must(lib.Change(ctx, func(tx *library.Tx) error { return tx.Fill("T001") }))
					volumes, err := lib.Volumes(ctx, "games")
					r.must(err)
					if len(volumes) != 1 || len(volumes[0].MissingCopies()) != 1 {
						t.Fatalf("no copy is due: %+v", volumes)
					}
				}
				if n := storetest.Rows(t, r.store, "jobs"); n != 0 {
					t.Fatalf("due work has %d jobs, want none", n)
				}
				r.wantIn("only due", 5*time.Minute)
				r.wait(time.Until(r.loaded().Leaving.At) - time.Second)
				r.wantIn("one second before", time.Second)
				r.wait(30 * time.Second) // The eject itself takes 20 seconds on the fake drive.
				r.wantOut("due work without a job", ejecting.Ejection{Drive: serial, Tape: "T001"})
				if n := r.drive.ejects(); n != 1 {
					t.Errorf("the drive was asked to eject %d times, want once", n)
				}
			})
		})
	}
}
