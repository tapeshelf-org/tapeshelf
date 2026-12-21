package catalog_test

import (
	"fmt"
	"maps"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	tapelibrary "github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
)

// The monthly "only on tape" count needs a copy that counts, just as a restore does.
func TestGonePhotoMonths(t *testing.T) {
	t.Parallel()
	for _, packed := range []bool{false, true} {
		name := "file"
		if packed {
			name = "pack"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, scenario := range []string{"only tape lost", "not read back", "another readable copy"} {
				t.Run(scenario, func(t *testing.T) {
					t.Parallel()
					l := newPhotoLibrary(t)
					photo := found("gone.jpg", "gone", 0)
					photo.Item = photo.Path
					l.record(photo, found("present.jpg", "present", 0), found("next.jpg", "next", 0))
					l.taken("gone", day(2019, 12, 15))
					l.taken("present", day(2019, 12, 16))
					l.taken("next", day(2020, 1, 15))

					cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
					l.must(err)
					current, err := settings.Open(t.Context(), cfg, l.store)
					l.must(err)
					registry := tapelibrary.New(l.store, events.New(), current)
					mark := func(tape int64, condition tapelibrary.Condition) {
						t.Helper()
						marked, err := registry.Mark(t.Context(), fmt.Sprintf("T%03d", tape), condition)
						l.must(err)
						if marked.Condition != condition {
							t.Fatalf("tape %d is %s, want %s", tape, marked.Condition, condition)
						}
					}
					write := func(tape int64) int64 {
						if !packed {
							return l.write(tape, "gone.jpg", "gone")
						}
						f := l.at("gone.jpg")
						return l.put(tape, catalog.Written{Size: 2048, Pack: &catalog.WrittenPack{
							Item: f.Item, Members: []catalog.PackMember{{WrittenContent: content(f, "gone"), Offset: 512}},
						}})
					}

					// Read through PhotoMonths so that the persisted totals are checked, including
					// an unaffected photo of the same month and one of the following month.
					type bucket struct {
						month catalog.Month
						tape  int64
					}
					type count struct{ files, bytes, gone int64 }
					want := map[bucket]count{
						{201912, 0}: {1, 7, 0},
						{202001, 0}: {1, 4, 0},
					}
					check := func(when string, tape int64) {
						t.Helper()
						expected := maps.Clone(want)
						if tape != 0 {
							expected[bucket{201912, tape}] = count{1, 4, 1}
						}
						got := map[bucket]count{}
						for _, m := range l.months(catalog.PhotoFilter{}) {
							got[bucket{m.Month, m.Tape}] = count{m.Files, m.Bytes, m.Gone}
						}
						if !maps.Equal(got, expected) {
							t.Errorf("%s: monthly counts (files, bytes, only on tape) = %v, want %v", when, got, expected)
						}
					}

					written := write(1)
					if scenario == "not read back" {
						l.gone(l.at("gone.jpg").ID)
						check("written but not read back", 0)
						l.verified(written)
						check("read back after leaving the NAS", 1)
						return
					}

					l.verified(written)
					if scenario == "another readable copy" {
						l.verified(l.put(2, catalog.Written{CopyOf: written}))
					}
					l.gone(l.at("gone.jpg").ID)
					check("gone from the NAS, before losing a tape", 1)
					mark(1, tapelibrary.Lost)
					if scenario == "another readable copy" {
						check("the first tape is lost, the other copy still counts", 2)
						mark(2, tapelibrary.Lost)
						check("the last readable copy is lost too", 0)
					} else {
						check("the only tape is lost", 0)
						mark(1, tapelibrary.OK)
						check("the only tape is found again", 1)
					}
				})
			}
		})
	}
}
