package drives

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote/remotetest"
)

// write mounts the volume and puts a file on it.
func write(d tape.Drive, path string) error {
	ctx := context.Background()
	v, err := d.Mount(ctx, tape.ReadWrite)
	if err != nil {
		return err
	}
	f, err := v.Create(ctx, path, time.Time{})
	if err != nil {
		return errors.Join(err, v.Unmount())
	}
	_, err = f.Write([]byte("some content"))
	return errors.Join(err, f.Close(), v.Unmount())
}

// read mounts the volume and reads a file to its end.
func read(d tape.Drive, path string) error {
	ctx := context.Background()
	v, err := d.Mount(ctx, tape.ReadOnly)
	if err != nil {
		return err
	}
	r, err := v.Open(ctx, path, 0, tape.ToEnd)
	if err != nil {
		return errors.Join(err, v.Unmount())
	}
	_, err = io.ReadAll(r)
	r.Read(make([]byte, 1)) // the same file fails once
	return errors.Join(err, r.Close(), v.Unmount())
}

func TestHistory(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		device := r.addDrive("HU1")
		r.connect(device)
		r.run()
		onTape := r.insert(device, fake.TapeOptions{})
		settle(time.Minute)
		want := func(when string, want *Reads) {
			t.Helper()
			h, err := r.History(t.Context(), "HU1")
			must(t, err)
			if !reflect.DeepEqual(h.Reads, want) {
				t.Errorf("%s: %+v, want %+v", when, h.Reads, want)
			}
		}
		use := func(job int64, f func(tape.Drive) error) error {
			t.Helper()
			defer settle(time.Minute)
			return r.Use(t.Context(), "HU1", job, f)
		}
		must(t, use(1, func(d tape.Drive) error {
			return d.Format(t.Context(), tape.FormatOptions{Name: "PS5 Vol. 1", Barcode: "T00001L5"})
		}))
		want("no job has mounted a tape", nil)
		device.CorrectReads(100) // of nobody
		settle(time.Minute)

		var first time.Time
		must(t, use(2, func(d tape.Drive) error {
			defer func() {
				device.CorrectReads(3)
				first = time.Unix(time.Now().Unix(), 0)
			}()
			return write(d, "a")
		}))
		want("a job without a failure", &Reads{Since: first, Uses: 1, Corrected: new(int64(3))})

		must(t, onTape.MakeUnreadable("a", 4))
		time.Sleep(24 * time.Hour)
		wantError(t, "read", use(3, func(d tape.Drive) error { return read(d, "a") }), tape.ErrMedia)
		must(t, use(4, func(d tape.Drive) error {
			ReadWrong(d)
			return write(d, "b")
		}))
		ReadWrong(device) // of somebody who has no lease
		want("a file that cannot be read, and one that was wrong", &Reads{Since: first, Uses: 3, Corrected: new(int64(3)), Failed: 2})

		r.stop() // half a year of questions takes a minute
		time.Sleep(ReadsWithin - 12*time.Hour)
		want("the first job is too long ago", &Reads{Since: first, Uses: 2, Corrected: new(int64(0)), Failed: 2})
		time.Sleep(ReadsWithin)
		want("nothing was read", &Reads{Since: first})

		// The drive is gone at the end, so it cannot say anything about the job.
		must(t, use(5, func(d tape.Drive) error {
			defer device.PowerOff()
			return write(d, "c")
		}))
		want("without an answer", &Reads{Since: first, Uses: 1})
	})
}

// A drive in another computer hashes there, and what it cannot read counts all the same. A drive beside
// the program does not offer that.
func TestHistoryOfHashes(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		device := r.addDrive("HU1")
		away, cable := remotetest.Away(t, device)
		r.connect(away)
		r.run()
		onTape := r.insert(device, fake.TapeOptions{})
		settle(time.Minute)
		failed := func(when string, want int64) {
			t.Helper()
			settle(time.Minute)
			h, err := r.History(t.Context(), "HU1")
			must(t, err)
			if h.Reads == nil || h.Reads.Failed != want {
				t.Errorf("%s: %+v, want %d failures", when, h.Reads, want)
			}
		}
		digest := func(done func(tape.Range, tape.Digest) error, names ...string) error {
			return r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error {
				v, err := d.Mount(t.Context(), tape.ReadOnly)
				if err != nil {
					return err
				}
				digester, ok := tape.As[tape.Digester](v)
				if !ok {
					t.Fatal("the volume is no Digester")
				}
				var ranges []tape.Range
				for _, name := range names {
					ranges = append(ranges, tape.Range{Path: name, Length: tape.ToEnd})
				}
				return errors.Join(digester.Digest(t.Context(), ranges, nil, done), v.Unmount())
			})
		}
		fine := func(tape.Range, tape.Digest) error { return nil }
		must(t, r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error {
			return errors.Join(d.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00001L5"}), write(d, "a"), write(d, "b"), write(d, "c"))
		}))
		must(t, digest(fine, "a", "missing", "c"))
		failed("nothing is damaged", 0)
		must(t, onTape.MakeUnreadable("a", 4))
		must(t, onTape.MakeUnreadable("b", 4))
		must(t, digest(fine, "a", "b", "c"))
		failed("two files that cannot be read", 2)
		mine := errors.New("mine")
		wantError(t, "done", digest(func(tape.Range, tape.Digest) error { return errors.Join(mine, tape.ErrMedia) }, "c"), mine)
		failed("an error of the caller", 2)
		cable.Cut()
		if err := digest(fine, "c"); err == nil {
			t.Error("the drive can be used without a connection")
		}
	})
	bubble(t, func(t *testing.T, r *room) {
		device := r.addDrive("HU1")
		r.connect(device)
		r.run()
		r.insert(device, fake.TapeOptions{})
		settle(time.Minute)
		must(t, r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error {
			must(t, d.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00001L5"}))
			v, err := d.Mount(t.Context(), tape.ReadOnly)
			must(t, err)
			if _, ok := tape.As[tape.Digester](v); ok {
				t.Error("the volume is a Digester")
			}
			return v.Unmount()
		}))
	})
}

func TestTapesWritten(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		device := r.addDrive("HU1")
		r.connect(device)
		r.run()
		r.insert(device, fake.TapeOptions{})
		settle(time.Minute)
		want := func(when string, n int) {
			t.Helper()
			h, err := r.History(t.Context(), "HU1")
			must(t, err)
			if h.TapesWritten != n {
				t.Errorf("%s: %d tapes, want %d", when, h.TapesWritten, n)
			}
		}
		use := func(f func(tape.Drive) error) {
			t.Helper()
			must(t, r.Use(t.Context(), "HU1", 1, f))
			settle(time.Minute)
		}
		use(func(d tape.Drive) error {
			return d.Format(t.Context(), tape.FormatOptions{Name: "PS5 Vol. 1", Barcode: "T00001L5"})
		})
		r.recordTape(r.get("HU1").Loaded.Cartridge.Volume.UUID)
		use(func(d tape.Drive) error {
			v, err := d.Mount(t.Context(), tape.ReadWrite)
			if err != nil {
				return err
			}
			f, err := v.Create(t.Context(), "dropped", time.Time{})
			if err != nil {
				return err
			}
			f.Abort()
			return v.Unmount()
		})
		want("without a file", 0)
		use(func(d tape.Drive) error { return errors.Join(write(d, "a"), write(d, "b")) })
		want("two files on one tape", 1)
		must(t, device.Eject())
		r.insert(device, fake.TapeOptions{})
		settle(time.Minute)
		use(func(d tape.Drive) error {
			return errors.Join(d.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00002L5"}), write(d, "a"))
		})
		want("a tape that is not in the library, as in a drive test", 1)
	})
}

// recordTape puts a tape into the library.
func (r *room) recordTape(uuid string) {
	r.Helper()
	ctx := r.Context()
	must(r.T, r.store.WriteTx(ctx, func(q *gen.Queries) error {
		collection, err := q.AddCollection(ctx, gen.AddCollectionParams{Slug: "ps5", Name: "PS5", Kind: "archive", State: "active", LabelName: "PS5", Copies: 1, Settings: "{}"})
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
		return errors.Join(q.BeginTape(ctx, gen.BeginTapeParams{BegunAt: new(int64(1)), Generation: 5, Barcode: new("T00001L5"), ID: row.ID}),
			q.FormatTape(ctx, gen.FormatTapeParams{VolumeUuid: &uuid, FormattedAt: new(int64(1)), ID: row.ID}))
	}))
}

// silent is a drive that does not say anything about its health.
type silent struct{ tape.Drive }

func (s *silent) Status(ctx context.Context) (tape.Status, error) {
	st, err := s.Drive.Status(ctx)
	return tape.Status{State: st.State, Tape: st.Tape}, err
}

func TestSilentDrive(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		device := &silent{deviceOf(r.addDrive("HU1"))}
		r.connect(device)
		r.run()
		settle(time.Minute)
		check := func(when string) {
			t.Helper()
			if d := r.get("HU1"); d.PowerOnHours != nil || d.Loads != nil || d.AlertsKnown {
				t.Errorf("%s: %+v", when, d)
			}
		}
		check("connected")
		r.stop()
		r.open(r.source)
		check("after a restart")
		r.run()
		check("asked again")
	})
}

// TestTriedAgain: the errors on a tape come from a dirty drive only as long as nobody has cleaned
// the drive and tried the same tape there again.
func TestTriedAgain(t *testing.T) {
	t.Parallel()
	const first, cleaned, later = 1000, 2000, 3000
	type use struct {
		drive, kind, tapes, state string
		at, failed                int64
	}
	check := func(drive string, at, failed int64) use { return use{drive, "check", `["T001"]`, "done", at, failed} }
	well := use{"HU1", "write", `["T002"]`, "done", later + 1, 0}
	for _, tt := range []struct {
		name    string
		cleaned bool
		uses    []use
		want    TriedAgain
	}{
		{"no check", true, nil, TriedAgain{}},
		{"never cleaned", false, []use{check("HU1", first, 3), check("HU1", later, 3), well}, TriedAgain{}},
		{"cleaned and not tried again", true, []use{check("HU1", first, 3), well}, TriedAgain{}},
		{"the first check was after the cleaning", true, []use{check("HU1", later, 3)}, TriedAgain{}},
		{"the same errors", true, []use{check("HU1", first, 3), check("HU1", later, 2)}, TriedAgain{Cleaned: new(time.Unix(cleaned, 0))}},
		{"it reads others", true, []use{check("HU1", first, 3), check("HU1", later, 2), well}, TriedAgain{new(time.Unix(cleaned, 0)), true}},
		{"no errors any more", true, []use{check("HU1", first, 3), check("HU1", later, 0), well}, TriedAgain{}},
		{"first in another drive", true, []use{check("HU2", first, 3), check("HU1", later, 2)}, TriedAgain{}},
		{"first without an error", true, []use{check("HU1", first, 0), check("HU1", later, 2)}, TriedAgain{}},
		{
			"others do not count", true,
			[]use{
				check("HU1", first, 3), check("HU1", later, 2), {"HU2", "write", `["T002"]`, "done", later, 0}, {"HU1", "write", `["T002"]`, "done", first, 0},
				{"HU1", "write", `["T002"]`, "failed", later, 0}, {"HU1", "write", `["T002"]`, "done", later, 1}, {"HU1", "copy", `["T001","T101"]`, "done", later, 0},
				{"HU1", "clean", `[]`, "done", later, 0},
			},
			TriedAgain{Cleaned: new(time.Unix(cleaned, 0))},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := &Registry{store: storetest.New(t)}
			must(t, r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
				for _, serial := range []string{"HU1", "HU2"} {
					if _, err := q.AddDrive(t.Context(), gen.AddDriveParams{Serial: serial, Generation: 5, Role: new(string(RoleAll))}); err != nil {
						return err
					}
				}
				if tt.cleaned {
					if err := q.UpdateDriveFacts(t.Context(), gen.UpdateDriveFactsParams{Serial: "HU1", Generation: 5, TapeAlerts: "null", CleanedAt: new(int64(cleaned))}); err != nil {
						return err
					}
				}
				for _, u := range tt.uses {
					id, err := q.AddJob(t.Context(), gen.AddJobParams{Kind: u.kind, Tapes: u.tapes, State: u.state, Params: "{}"})
					if err := errors.Join(err, q.AddDriveReads(t.Context(), gen.AddDriveReadsParams{Drive: u.drive, Job: id, At: u.at, Failed: u.failed})); err != nil {
						return err
					}
				}
				return nil
			}))
			if got, err := r.TriedAgain(t.Context(), "T001"); err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("%+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}
