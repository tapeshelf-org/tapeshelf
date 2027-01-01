package drivecheck

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// A drive checks the tapes that count, that it has not written, and whose generation it can read.
// One without an end of data would say nothing about the drive.
// docs/product.md, "Two drives at work", "Can it read the old tapes?", has the rule.
func TestWhichTapesADriveChecks(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(t, err)
	current, err := settings.Open(t.Context(), cfg, st)
	must(t, err)
	lib := library.New(st, events.New(), current)
	_, err = catalog.New(st).AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", LabelName: "Games", Kind: "archive", Copies: 1, CreatedAt: time.Now()})
	must(t, err)

	must(t, st.WriteTx(t.Context(), func(q *gen.Queries) error {
		for _, serial := range []string{"OLD", "OTHER", "NEW", "LTO8"} {
			if _, err := q.AddDrive(t.Context(), gen.AddDriveParams{Serial: serial, Generation: 5, AddedAt: time.Now().Unix()}); err != nil {
				return err
			}
		}
		return nil
	}))

	// write makes the next volume on a tape of a generation, written by a drive.
	job := int64(0)
	write := func(g tape.Generation, by string) (id string) {
		t.Helper()
		job++
		must(t, lib.Change(t.Context(), func(tx *library.Tx) error {
			reserved, err := tx.Reserve(job, library.Target{Collection: "games", Copy: 1})
			if err != nil {
				return err
			}
			begun, err := tx.Begin(job, tape.Tape{Cartridge: fmt.Sprint("C", job), Generation: g})
			if err != nil {
				return err
			}
			usage := tape.Usage{Capacity: 1000, Free: 900}
			if _, err := tx.Formatted(job, tape.VolumeInfo{UUID: "uuid " + reserved.ID, Barcode: begun.Barcode}, usage); err != nil {
				return err
			}
			id = reserved.ID
			return tx.Written(id, usage)
		}))
		must(t, st.WriteTx(t.Context(), func(q *gen.Queries) error {
			return q.AddDriveWrite(t.Context(), gen.AddDriveWriteParams{Drive: by, VolumeUuid: "uuid " + id})
		}))
		return id
	}
	left := []string{write(5, "OLD"), write(6, "OTHER")}
	damaged := write(5, "OLD")
	left = append(left, damaged)
	own := write(6, "NEW")
	newer := write(8, "LTO8")
	lost, retired, checked, noEnd := write(5, "OLD"), write(5, "OLD"), write(5, "OLD"), write(5, "OLD")
	must(t, lib.Change(t.Context(), func(tx *library.Tx) error {
		return errors.Join(tx.Damage(damaged), tx.Lose(lost), tx.Retire(retired), tx.NoEnd(noEnd))
	}))
	must(t, st.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetDriveCheck(t.Context(), gen.SetDriveCheckParams{Drive: "NEW", VolumeUuid: "uuid " + checked, CheckedAt: time.Now().Unix(), Files: 20, Readable: 1})
	}))
	// A tape of a job that has not written anything yet.
	must(t, lib.Change(t.Context(), func(tx *library.Tx) error {
		_, err := tx.Reserve(100, library.Target{Collection: "games", Copy: 1})
		return err
	}))

	k := New(Config{Store: st, Library: lib})
	results, got, err := k.Results(t.Context(), tape.DriveInfo{Serial: "NEW", Generation: 6})
	must(t, err)
	var numbers []string
	for _, one := range got {
		numbers = append(numbers, one.ID)
	}
	if strings.Join(numbers, " ") != strings.Join(left, " ") {
		t.Errorf("the tapes left to check are %v, want %v; written by the drive %s, of LTO-8 %s, lost %s, retired %s, without an end of data %s", numbers, left, own, newer, lost, retired, noEnd)
	}
	if len(results) != 1 || results[0].Tape.ID != checked {
		t.Errorf("the results are %+v, want one for %s", results, checked)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
