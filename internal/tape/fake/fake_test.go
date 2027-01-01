package fake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// bubble runs a test on the fake clock, with an LTO-5 drive at real speed.
func bubble(t *testing.T, test func(t *testing.T, s *Shelf, d *Drive)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s, err := Open(t.TempDir())
		must(t, err)
		test(t, s, addDrive(t, s, "HU1", 5))
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want %v", what, err, want)
	}
}

func addDrive(t *testing.T, s *Shelf, serial string, g tape.Generation) *Drive {
	t.Helper()
	d, err := s.AddDrive(DriveOptions{Serial: serial, Generation: g})
	must(t, err)
	return d
}

// insert adds a tape to the shelf, puts it into the drive and waits for it.
func insert(t *testing.T, s *Shelf, d *Drive, opts TapeOptions) *Tape {
	t.Helper()
	c, err := s.AddTape(opts)
	must(t, err)
	must(t, d.Insert(c))
	must(t, d.Load(t.Context()))
	return c
}

// insertVolume does the same with a tape of 1 MB and mounts its new volume.
func insertVolume(t *testing.T, s *Shelf, d *Drive) (*Tape, tape.Volume) {
	t.Helper()
	c := insert(t, s, d, TapeOptions{Generation: d.info.Generation, Capacity: 1_000_000})
	must(t, d.Format(t.Context(), tape.FormatOptions{Name: "PS5 Vol. 3", Barcode: "T00008L5"}))
	return c, mount(t, d, tape.ReadWrite)
}

func mount(t *testing.T, d *Drive, mode tape.MountMode) tape.Volume {
	t.Helper()
	v, err := d.Mount(t.Context(), mode)
	must(t, err)
	return v
}

func status(t *testing.T, d *Drive) tape.Status {
	t.Helper()
	st, err := d.Status(t.Context())
	must(t, err)
	return st
}

func writeFile(ctx context.Context, v tape.Volume, path string, data []byte) error {
	w, err := v.Create(ctx, path, time.Time{})
	if err != nil {
		return err
	}
	defer w.Abort()
	for len(data) > 0 {
		n, err := w.Write(data[:min(len(data), 1000)])
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return w.Close()
}

func readFile(t *testing.T, v tape.Volume, path string) ([]byte, error) {
	t.Helper()
	r, err := v.Open(t.Context(), path, 0, tape.ToEnd)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(r)
	return data, errors.Join(err, r.Close())
}

// paths lists the files on a volume.
func paths(t *testing.T, v tape.Volume) string {
	t.Helper()
	files, err := v.List(t.Context())
	must(t, err)
	var all []string
	for _, f := range files {
		all = append(all, f.Path)
	}
	return strings.Join(all, " ")
}

func data(size int) []byte { return bytes.Repeat([]byte("tapeshelf."), size/10+1)[:size] }

func TestKindsOfTape(t *testing.T) {
	format := tape.FormatOptions{Name: "x", Barcode: "T00001L5"}
	for _, tt := range []struct {
		name                     string
		drive                    tape.Generation
		tape                     TapeOptions
		content                  tape.Content
		formatErr, eraseErr      error
		mountReading, mountWrite error
	}{
		{"blank", 5, TapeOptions{Generation: 5},
			tape.ContentBlank, nil, nil, tape.ErrNoVolume, tape.ErrNoVolume},
		{"volume that tapeshelf does not know", 5, TapeOptions{Generation: 5, Content: tape.ContentVolume},
			tape.ContentVolume, tape.ErrNotBlank, nil, nil, nil},
		{"data of another program", 5, TapeOptions{Generation: 5, Content: tape.ContentOther},
			tape.ContentOther, tape.ErrNotBlank, nil, tape.ErrNoVolume, tape.ErrNoVolume},
		{"blank and write-protected", 5, TapeOptions{Generation: 5, WriteProtected: true},
			tape.ContentBlank, tape.ErrWriteProtected, tape.ErrWriteProtected, tape.ErrNoVolume, tape.ErrWriteProtected},
		{"volume, write-protected", 5, TapeOptions{Generation: 5, Content: tape.ContentVolume, WriteProtected: true},
			tape.ContentVolume, tape.ErrWriteProtected, tape.ErrWriteProtected, nil, tape.ErrWriteProtected},
		{"one generation older", 7, TapeOptions{Generation: 6, Content: tape.ContentVolume},
			tape.ContentVolume, tape.ErrNotBlank, nil, nil, nil},
		{"two generations older", 7, TapeOptions{Generation: 5, Content: tape.ContentVolume},
			tape.ContentVolume, tape.ErrGeneration, tape.ErrGeneration, nil, tape.ErrGeneration},
		{"too old", 8, TapeOptions{Generation: 6, Content: tape.ContentVolume},
			tape.ContentUnknown, tape.ErrGeneration, tape.ErrGeneration, tape.ErrGeneration, tape.ErrGeneration},
		{"older than LTFS", 5, TapeOptions{Generation: 4},
			tape.ContentUnknown, tape.ErrGeneration, tape.ErrGeneration, tape.ErrGeneration, tape.ErrGeneration},
		{"too new", 5, TapeOptions{Generation: 7},
			tape.ContentUnknown, tape.ErrGeneration, tape.ErrGeneration, tape.ErrGeneration, tape.ErrGeneration},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Shelf, _ *Drive) {
				d := addDrive(t, s, "HU2", tt.drive)
				insert(t, s, d, tt.tape)
				loaded := status(t, d).Tape
				if loaded.Content != tt.content || loaded.Generation != tt.tape.Generation || loaded.WriteProtected != tt.tape.WriteProtected {
					t.Errorf("tape = %+v", loaded)
				}
				if (loaded.Volume.UUID != "") != (tt.content == tape.ContentVolume) {
					t.Errorf("volume = %+v", loaded.Volume)
				}
				for mode, want := range map[tape.MountMode]error{tape.ReadOnly: tt.mountReading, tape.ReadWrite: tt.mountWrite} {
					v, err := d.Mount(t.Context(), mode)
					wantError(t, "Mount", err, want)
					if err == nil {
						must(t, v.Unmount())
					}
				}
				if after := status(t, d).Tape; *after != *loaded {
					t.Errorf("tape changed to %+v", after)
				}
				wantError(t, "Format", d.Format(t.Context(), format), tt.formatErr)
				wantError(t, "Erase", d.Erase(t.Context(), loaded.Cartridge), tt.eraseErr)
				if after := status(t, d).Tape; tt.eraseErr != nil && *after != *loaded {
					t.Errorf("tape changed to %+v", after)
				}
			})
		})
	}
}

// A tape of the catalog is recognised by its UUID when it comes back.
func TestTapeComesBack(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		known, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "a", data(10)))
		must(t, v.Unmount())
		if err := d.TakeOut(); err == nil {
			t.Error("a loaded tape can be taken out")
		}
		must(t, d.Eject())
		insert(t, s, d, TapeOptions{Generation: 5}) // replaces the ejected tape
		if got := status(t, d).Tape.Content; got != tape.ContentBlank {
			t.Errorf("content = %v, want blank", got)
		}
		must(t, d.Eject())
		must(t, d.TakeOut())
		wantError(t, "Load without a tape", d.Load(t.Context()), tape.ErrNoTape)
		must(t, known.SetWriteProtected(true))
		must(t, d.Insert(known))
		must(t, d.Load(t.Context()))
		if got := status(t, d).Tape; got.Volume != v.Info() || !got.WriteProtected {
			t.Errorf("tape = %+v, want volume %+v", got, v.Info())
		}
		if err := known.SetWriteProtected(false); err == nil {
			t.Error("the tab can be moved inside the drive")
		}
		v = mount(t, d, tape.ReadOnly)
		if got := paths(t, v); got != "a" {
			t.Errorf("files = %s", got)
		}
		must(t, v.Unmount())
	})
}

func TestCleaning(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		d.RaiseAlert(tape.AlertCleanNow)
		insert(t, s, d, TapeOptions{Generation: 5})
		if !status(t, d).NeedsCleaning() {
			t.Error("loading a tape cleaned the drive")
		}
		must(t, d.Eject())

		cleaner, err := s.AddTape(TapeOptions{Cleaning: true})
		must(t, err)
		must(t, d.Insert(cleaner))
		if got := status(t, d).State; got != tape.StateCleaning {
			t.Errorf("state = %v, want cleaning", got)
		}
		wantError(t, "Mount", mountError(d), tape.ErrBusy)
		wantError(t, "Eject", d.Eject(), tape.ErrBusy)
		start := time.Now()
		wantError(t, "Load", d.Load(t.Context()), tape.ErrNoTape)
		if got := time.Since(start); got < time.Minute {
			t.Errorf("cleaning took %s", got)
		}
		if st := status(t, d); st.State != tape.StateNoTape || st.NeedsCleaning() {
			t.Errorf("status = %+v, want no tape and a clean drive", st)
		}
		cleaned := status(t, d).CleanedAt
		if since := time.Since(cleaned); since < 0 || since > time.Minute {
			t.Errorf("the date of the cleaning is %v", cleaned)
		}
		// Load does not start another cleaning.
		wantError(t, "Load", d.Load(t.Context()), tape.ErrNoTape)

		// A used up cartridge does not clean.
		old, err := s.AddTape(TapeOptions{Cleaning: true, UsedUp: true})
		must(t, err)
		d.RaiseAlert(tape.AlertCleanPeriodic)
		must(t, d.Insert(old))
		wantError(t, "Load", d.Load(t.Context()), tape.ErrNoTape)
		if got := fmt.Sprint(status(t, d).Alerts); got != "[21 22]" {
			t.Errorf("alerts = %v, want 21 and 22", got)
		}
		if got := status(t, d).CleanedAt; !got.Equal(cleaned) {
			t.Errorf("a used up cartridge has changed the date to %v", got)
		}
	})
}

func mountError(d *Drive) error {
	_, err := d.Mount(context.Background(), tape.ReadWrite)
	return err
}

func TestAlertsLastUntilTheNextTape(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		insert(t, s, d, TapeOptions{Generation: 5})
		d.RaiseAlert(tape.AlertWriteFailure)
		d.RaiseAlert(tape.AlertReadFailure)
		must(t, d.Eject())
		for range 2 { // reading does not clear them
			if got := fmt.Sprint(status(t, d).Alerts); got != "[5 6]" {
				t.Errorf("alerts = %s", got)
			}
		}
		insert(t, s, d, TapeOptions{Generation: 5})
		if st := status(t, d); len(st.Alerts) != 0 || *st.Loads != 2 {
			t.Errorf("status with the next tape = %+v, want no alerts and 2 loads", st)
		}
	})
}

// A simulated tape holds little, but takes as long as a real one.
func TestTimes(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		took := func(what string, atLeast, atMost time.Duration, f func() error) {
			t.Helper()
			start := time.Now()
			must(t, f())
			if got := time.Since(start); got < atLeast || got > atMost {
				t.Errorf("%s took %s, want %s to %s", what, got, atLeast, atMost)
			}
		}
		blank, err := s.AddTape(TapeOptions{Generation: 5, Capacity: 1_000_000})
		must(t, err)
		must(t, d.Insert(blank))
		if st := status(t, d); st.State != tape.StateMoving || st.Tape != nil {
			t.Errorf("status after Insert = %+v, want a moving tape", st)
		}
		wantError(t, "Mount while loading", mountError(d), tape.ErrBusy)
		took("loading", 10*time.Second, time.Minute, func() error { return d.Load(t.Context()) })
		took("formatting", time.Minute, 5*time.Minute, func() error {
			return d.Format(t.Context(), tape.FormatOptions{Name: "x", Barcode: "T00001L5"})
		})
		var v tape.Volume
		took("mounting", 10*time.Second, 2*time.Minute, func() error { v, err = d.Mount(t.Context(), tape.ReadWrite); return err })
		must(t, writeFile(t.Context(), v, "first", data(1000)))
		took("writing the whole tape", 170*time.Minute, 180*time.Minute, func() error {
			return writeFile(t.Context(), v, "big", data(990_000))
		})
		d.SlowWrites(10)
		took("writing slowly", 60*time.Second, 80*time.Second, func() error {
			return writeFile(t.Context(), v, "slow", data(600))
		})
		took("sync", 5*time.Second, 30*time.Second, v.Sync)
		took("sync without changes", 0, 0, v.Sync)
		took("going back and reading", time.Minute, 2*time.Minute, func() error { _, err := readFile(t, v, "first"); return err })
		took("reading on", 0, 5*time.Second, func() error {
			r, err := v.Open(t.Context(), "big", 0, 1)
			if err != nil {
				return err
			}
			_, err = io.ReadAll(r)
			return errors.Join(err, r.Close())
		})
		took("reading the whole tape", 170*time.Minute, 180*time.Minute, func() error { _, err := readFile(t, v, "big"); return err })
		took("unmounting", 10*time.Second, 2*time.Minute, v.Unmount)
		took("ejecting from the end", time.Minute, 3*time.Minute, d.Eject)
		if got := *status(t, d).PowerOnHours; got != 6 {
			t.Errorf("power-on hours = %d, want 6", got)
		}
	})
}

// After a power cut, the drive starts before it loads the tape, and says so without a tape too.
func TestStartAfterAPowerCut(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		for _, inside := range []bool{false, true} {
			want := tape.ErrNoTape
			if inside {
				insert(t, s, d, TapeOptions{Generation: 5})
				want = nil
			}
			d.PowerOff()
			d.PowerOn()
			if st := status(t, d); st.State != tape.StateMoving || !slices.Equal(st.Alerts, []tape.Alert{tape.AlertLostStatistics}) {
				t.Errorf("tape %v: status = %+v, want a drive that starts", inside, st)
			}
			wantError(t, "Eject while it starts", d.Eject(), tape.ErrBusy)
			begun := time.Now()
			wantError(t, "Load", d.Load(t.Context()), want)
			if took := time.Since(begun); took < startTime || took > startTime+loadTime {
				t.Errorf("tape %v: the start took %v", inside, took)
			}
			if st := status(t, d); len(st.Alerts) != 0 {
				t.Errorf("tape %v: alerts %v after the start", inside, st.Alerts)
			}
		}
	})
}

func TestEjectWhileLoading(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		blank, err := s.AddTape(TapeOptions{Generation: 5})
		must(t, err)
		must(t, d.Insert(blank))
		loading := make(chan error)
		go func() { loading <- d.Load(t.Context()) }()
		synctest.Wait()
		ejecting := make(chan error)
		go func() { ejecting <- d.Eject() }()
		wantError(t, "Load", <-loading, tape.ErrBusy)
		if got := status(t, d).State; got != tape.StateMoving {
			t.Errorf("state = %v, want moving", got)
		}
		wantError(t, "second Eject", d.Eject(), tape.ErrBusy)
		must(t, <-ejecting)
		if got := status(t, d).State; got != tape.StateNoTape {
			t.Errorf("state = %v, want no tape", got)
		}
	})
}

// TestCalibration is a new LTO-9 tape, which begins again after a power cut.
func TestCalibration(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, _ *Drive) {
		d := addDrive(t, s, "HU9", 9)
		blank, err := s.AddTape(TapeOptions{Generation: 9, Calibration: time.Hour})
		must(t, err)
		must(t, d.Insert(blank))
		time.Sleep(50 * time.Minute)
		if st := status(t, d); st.State != tape.StateMoving || time.Since(st.Calibrating) != 50*time.Minute {
			t.Errorf("after 50 minutes: %+v", st)
		}
		wantError(t, "Eject", d.Eject(), tape.ErrBusy)
		d.PowerOff()
		d.PowerOn()
		begun := time.Now()
		must(t, d.Load(t.Context()))
		if took := time.Since(begun) - startTime; took < time.Hour || took > time.Hour+time.Minute {
			t.Errorf("it took %v after the power cut, want the whole hour again", took)
		}
		if st := status(t, d); !st.Calibrating.IsZero() || st.Tape == nil {
			t.Errorf("afterwards: %+v", st)
		}
		// It happens once.
		must(t, d.Eject())
		must(t, d.Insert(blank))
		begun = time.Now()
		must(t, d.Load(t.Context()))
		if took := time.Since(begun); took > time.Minute {
			t.Errorf("the second time it took %v", took)
		}
	})
}

// TestRefusedTapes are never written, whatever asks for it.
func TestRefusedTapes(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, _ *Drive) {
		d := addDrive(t, s, "HU8", 8)
		for _, opts := range []TapeOptions{
			{Generation: 8, Variant: tape.VariantM8}, {Generation: 8, Variant: tape.VariantWORM}, {Generation: 4}, {Generation: 6}, {Generation: 9},
		} {
			c, err := s.AddTape(opts)
			must(t, err)
			must(t, d.Insert(c))
			time.Sleep(time.Minute)
			st := status(t, d)
			if st.Tape == nil || st.Tape.Variant != opts.Variant {
				t.Fatalf("%+v: %+v", opts, st)
			}
			wantError(t, "Format", d.Format(t.Context(), tape.FormatOptions{Name: "PS5 Vol. 3", Barcode: "T00008L8"}), tape.ErrGeneration)
			wantError(t, "Erase", d.Erase(t.Context(), st.Tape.Cartridge), tape.ErrGeneration)
			must(t, d.Eject())
		}
	})
}

func TestInterruptedLoadGoesOn(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		blank, err := s.AddTape(TapeOptions{Generation: 5})
		must(t, err)
		must(t, d.Insert(blank))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		wantError(t, "Load", d.Load(ctx), context.DeadlineExceeded)
		time.Sleep(loadTime)
		if got := status(t, d).State; got != tape.StateLoaded {
			t.Errorf("state = %v, want loaded", got)
		}
	})
}

// Format and Erase that do not finish leave a tape that only Erase accepts.
func TestInterruptedFormatAndErase(t *testing.T) {
	format := tape.FormatOptions{Name: "x", Barcode: "T00001L5"}
	for _, tt := range []struct {
		name      string
		content   tape.Content
		interrupt func(d *Drive, cancel func())
		want      error
	}{
		{"cancelled Format", tape.ContentBlank, func(_ *Drive, cancel func()) { cancel() }, context.Canceled},
		{"cancelled Erase", tape.ContentVolume, func(_ *Drive, cancel func()) { cancel() }, context.Canceled},
		{"power cut in Format", tape.ContentBlank, func(d *Drive, _ func()) { d.PowerOff(); d.PowerOn() }, tape.ErrDriveGone},
		{"power cut in Erase", tape.ContentVolume, func(d *Drive, _ func()) { d.PowerOff(); d.PowerOn() }, tape.ErrDriveGone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
				insert(t, s, d, TapeOptions{Generation: 5, Content: tt.content})
				cartridge := status(t, d).Tape.Cartridge
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error)
				go func() {
					if tt.content == tape.ContentBlank {
						done <- d.Format(ctx, format)
					} else {
						done <- d.Erase(ctx, cartridge)
					}
				}()
				time.Sleep(30 * time.Second)
				wantError(t, "Mount meanwhile", mountError(d), tape.ErrBusy)
				wantError(t, "Eject meanwhile", d.Eject(), tape.ErrBusy)
				start := time.Now()
				tt.interrupt(d, cancel)
				wantError(t, tt.name, <-done, tt.want)
				if got := time.Since(start); got != 0 {
					t.Errorf("returned after %s", got)
				}
				must(t, d.Load(t.Context()))
				if got := status(t, d).Tape.Content; got != tape.ContentOther {
					t.Errorf("content = %v, want other data", got)
				}
				wantError(t, "Mount", mountError(d), tape.ErrNoVolume)
				wantError(t, "Format", d.Format(t.Context(), format), tape.ErrNotBlank)
				must(t, d.Erase(t.Context(), cartridge))
				must(t, d.Format(t.Context(), format))
			})
		})
	}
}

// Wherever the power fails, the files of the last sync are there and no others.
func TestPowerCutAtEveryByte(t *testing.T) {
	const size = 25
	for at := int64(0); at <= 4*size; at += 5 {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
				c, v := insertVolume(t, s, d)
				d.PowerOffAfter(at)
				synced, written := "", ""
				var err error
				for i := range 4 {
					path := fmt.Sprint("file", i)
					if err = writeFile(t.Context(), v, path, data(size)); err != nil {
						break
					}
					written = strings.TrimSpace(written + " " + path)
					if i == 1 {
						if err = v.Sync(); err != nil {
							break
						}
						synced = written
					}
				}
				wantError(t, "writing", err, tape.ErrDriveGone)
				_, statusErr := d.Status(t.Context())
				wantError(t, "Status", statusErr, tape.ErrDriveGone)
				_, listErr := v.List(t.Context())
				wantError(t, "List", listErr, tape.ErrDriveGone)
				wantError(t, "Load", d.Load(t.Context()), tape.ErrDriveGone)
				wantError(t, "Eject", d.Eject(), tape.ErrDriveGone)

				d.PowerOn()
				must(t, d.Load(t.Context()))
				wantError(t, "Mount before Unmount", mountError(d), tape.ErrBusy)
				wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
				_, err = d.Mount(t.Context(), tape.ReadOnly)
				wantError(t, "read-only Mount", err, tape.ErrNeedsRepair)

				v = mount(t, d, tape.ReadWrite)
				if got := paths(t, v); got != synced {
					t.Errorf("files = %q, want %q", got, synced)
				}
				// The lost data still takes its space.
				usage, err := v.Usage()
				must(t, err)
				if used := at + c.indexSize()*min(int64(len(synced)), 1); usage.Used() != used {
					t.Errorf("used = %d, want %d", usage.Used(), used)
				}
				must(t, writeFile(t.Context(), v, "file1 again", data(size)))
				must(t, v.Unmount())
				v = mount(t, d, tape.ReadOnly)
				if got := paths(t, v); got != strings.TrimSpace(synced+" file1 again") {
					t.Errorf("files after repair = %q", got)
				}
				must(t, v.Unmount())
			})
		})
	}
}

func TestPowerCutInSync(t *testing.T) {
	for _, tt := range []struct {
		name  string
		phase SyncPhase
		want  string
	}{
		{"before the index", BeforeIndex, "manifest a"},
		{"after the index", AfterIndex, "a manifest"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
				c, v := insertVolume(t, s, d)
				d.PowerOffAtSync(2, tt.phase)
				must(t, writeFile(t.Context(), v, "manifest", data(10)))
				must(t, writeFile(t.Context(), v, "a", data(10)))
				must(t, v.Sync())
				must(t, v.Sync()) // without changes, so it does not count
				must(t, v.Remove("manifest"))
				must(t, writeFile(t.Context(), v, "manifest", data(20)))

				called := false
				d.OnPowerOff(func() {
					called = true
					_, err := d.Status(t.Context()) // must not block
					wantError(t, "Status", err, tape.ErrDriveGone)
				})
				wantError(t, "Sync", v.Sync(), tape.ErrDriveGone)
				if !called {
					t.Error("the function of OnPowerOff did not run before Sync returned")
				}
				wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
				d.PowerOn()
				must(t, d.Load(t.Context()))
				v = mount(t, d, tape.ReadWrite)
				if got := paths(t, v); got != tt.want {
					t.Errorf("files = %s, want %s", got, tt.want)
				}
				content, err := readFile(t, v, "manifest")
				must(t, err)
				shown, err := os.ReadFile(filepath.Join(c.FilesDir(), "manifest"))
				must(t, err)
				if !bytes.Equal(content, shown) {
					t.Errorf("FilesDir shows %d bytes, the volume has %d", len(shown), len(content))
				}
				must(t, v.Unmount())
			})
		})
	}
}

func TestPowerCutInUnmount(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		_, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "a", data(10)))
		d.PowerOffAtSync(1, BeforeIndex)
		wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
		must(t, v.Unmount())
		d.PowerOn()
		must(t, d.Load(t.Context()))
		v = mount(t, d, tape.ReadWrite)
		if got := paths(t, v); got != "" {
			t.Errorf("files = %s, want none", got)
		}
		must(t, v.Unmount())
	})
}

// A tape that is pulled out stops an operation at once, and the volume does not
// come back with the tape.
func TestTapeIsPulledOut(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "synced", data(10)))
		must(t, v.Sync())
		w, err := v.Create(t.Context(), "file", time.Time{})
		must(t, err)
		writing := make(chan error)
		go func() {
			_, err := w.Write(data(500_000))
			writing <- err
		}()
		time.Sleep(time.Hour)
		start := time.Now()
		must(t, d.PullOut())
		wantError(t, "Write", <-writing, tape.ErrNoTape)
		if got := time.Since(start); got != 0 {
			t.Errorf("Write returned after %s", got)
		}
		if got := status(t, d).State; got != tape.StateNoTape {
			t.Errorf("state = %v, want no tape", got)
		}
		must(t, d.Insert(c))
		must(t, d.Load(t.Context()))
		wantError(t, "Close", w.Close(), tape.ErrNoTape)
		wantError(t, "Sync", v.Sync(), tape.ErrNoTape)
		wantError(t, "Unmount", v.Unmount(), tape.ErrNoTape)
		v = mount(t, d, tape.ReadWrite)
		if got := paths(t, v); got != "synced" {
			t.Errorf("files = %s", got)
		}
		must(t, v.Unmount())
	})
}

func TestMediaErrorWhileWriting(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "good", data(5000)))
		must(t, v.Sync())
		must(t, c.FailWritesAt(8000))
		// The file that hits the spot looks fine, as on a real drive.
		must(t, writeFile(t.Context(), v, "bad", data(3000)))
		wantError(t, "Sync", v.Sync(), tape.ErrMedia)
		wantError(t, "Create", writeFile(t.Context(), v, "next", data(1)), tape.ErrMedia)
		wantError(t, "Remove", v.Remove("good"), tape.ErrMedia)
		if _, err := readFile(t, v, "good"); err != nil {
			t.Errorf("a synced file cannot be read: %v", err)
		}
		_, err := readFile(t, v, "bad")
		wantError(t, "reading the bad file", err, tape.ErrMedia)
		if got := fmt.Sprint(status(t, d).Alerts); got != "[6]" {
			t.Errorf("alerts = %s, want the one for write failures", got)
		}
		wantError(t, "Unmount", v.Unmount(), tape.ErrMedia)

		// The rest of the tape stays bad.
		v = mount(t, d, tape.ReadWrite)
		if got := paths(t, v); got != "good" {
			t.Errorf("files = %s, want good", got)
		}
		must(t, writeFile(t.Context(), v, "next", data(1)))
		wantError(t, "Sync", v.Sync(), tape.ErrMedia)
		wantError(t, "Unmount", v.Unmount(), tape.ErrMedia)

		must(t, c.ClearFaults())
		v = mount(t, d, tape.ReadWrite)
		must(t, writeFile(t.Context(), v, "next", data(1)))
		must(t, v.Unmount())
	})
}

func TestMediaErrorIsReportedByTheNextCall(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, c.FailWritesAt(1500))
		must(t, writeFile(t.Context(), v, "a", data(2000)))
		// Create reports the damage of the file before.
		_, err := v.Create(t.Context(), "b", time.Time{})
		wantError(t, "Create", err, tape.ErrMedia)
		wantError(t, "Unmount", v.Unmount(), tape.ErrMedia)

		v = mount(t, d, tape.ReadWrite)
		wantError(t, "writing", writeFile(t.Context(), v, "a", data(10_000)), tape.ErrMedia)
		wantError(t, "Unmount", v.Unmount(), tape.ErrMedia)
	})
}

func TestDamagedFiles(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, c.Corrupt("flipped", 500)) // before the file exists
		for _, path := range []string{"fine", "flipped", "unreadable"} {
			must(t, writeFile(t.Context(), v, path, data(2000)))
		}
		must(t, c.MakeUnreadable("unreadable", 1000))
		must(t, v.Sync())

		got, err := readFile(t, v, "flipped")
		must(t, err)
		want := data(2000)
		if bytes.Equal(got, want) {
			t.Error("the corrupted file reads back as it was written")
		}
		if got[500] ^= 0xff; !bytes.Equal(got, want) {
			t.Error("more than one byte is different")
		}
		got, err = readFile(t, v, "unreadable")
		wantError(t, "reading", err, tape.ErrMedia)
		if !bytes.Equal(got, want[:1000]) {
			t.Errorf("%d bytes before the damage, want 1000", len(got))
		}
		if _, err := readFile(t, v, "fine"); err != nil {
			t.Errorf("the next file: %v", err)
		}
		r, err := v.Open(t.Context(), "unreadable", 0, 1000)
		must(t, err)
		if _, err := io.ReadAll(r); err != nil {
			t.Errorf("the part before the damage: %v", err)
		}
		must(t, r.Close())
		must(t, v.Unmount())

		// A file that replaces a damaged one is fine.
		v = mount(t, d, tape.ReadWrite)
		for _, path := range []string{"flipped", "unreadable"} {
			must(t, v.Remove(path))
			must(t, writeFile(t.Context(), v, path, data(2000)))
			if got, err := readFile(t, v, path); err != nil || !bytes.Equal(got, want) {
				t.Errorf("%s written again: %d bytes, %v", path, len(got), err)
			}
		}
		must(t, v.Unmount())
		must(t, c.MakeUnreadable("flipped", 0)) // while nothing is mounted
		v = mount(t, d, tape.ReadWrite)
		_, err = readFile(t, v, "flipped")
		wantError(t, "reading", err, tape.ErrMedia)
		// Damage to a file from an earlier mount, then its repair.
		must(t, c.MakeUnreadable("fine", 0))
		_, err = readFile(t, v, "fine")
		wantError(t, "reading", err, tape.ErrMedia)
		must(t, c.ClearFaults())
		_, err = readFile(t, v, "fine")
		must(t, err)
		must(t, v.Unmount())
	})
}

// A test can look at a tape without the drive, and sees what the drive would read.
func TestLookAtATapeWithoutADrive(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		blank, err := s.AddTape(TapeOptions{Generation: 5})
		must(t, err)
		_, err = blank.Files()
		wantError(t, "the files of a blank tape", err, tape.ErrNoVolume)

		c, v := insertVolume(t, s, d)
		for path, size := range map[string]int{"a/fine": 2000, "a/empty": 0, "a/flipped": 2000, "a/unreadable": 2000} {
			must(t, writeFile(t.Context(), v, path, data(size)))
		}
		must(t, v.Sync())
		want, err := v.List(t.Context())
		must(t, err)
		must(t, writeFile(t.Context(), v, "late", data(10))) // not synced
		same := func(a, b tape.File) bool {
			a.ModTime, b.ModTime = a.ModTime.UTC(), b.ModTime.UTC() // one may be in the local zone
			return a == b
		}
		if got, err := c.Files(); err != nil || !slices.EqualFunc(got, want, same) {
			t.Errorf("the tape has %+v, %v, and List says %+v", got, err, want)
		}

		must(t, c.Corrupt("a/flipped", 500))
		must(t, c.MakeUnreadable("a/unreadable", 1000))
		for _, f := range want {
			got, err := c.ReadFile(f.Path)
			read, readErr := readFile(t, v, f.Path)
			if (err == nil) != (readErr == nil) || err == nil && !bytes.Equal(got, read) {
				t.Errorf("%s: %d bytes, %v, and the drive reads %d bytes, %v", f.Path, len(got), err, len(read), readErr)
			}
		}
		_, err = c.ReadFile("late")
		wantError(t, "a file that was not synced", err, fs.ErrNotExist)
		must(t, v.Unmount())
	})
}

func TestTapeEndsEarly(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, c.EndAt(5000))
		must(t, writeFile(t.Context(), v, "fits", data(3000)))
		if u, err := v.Usage(); err != nil || u.Free != 997_000 {
			t.Errorf("usage = %+v, %v; want it not to tell", u, err)
		}
		w, err := v.Create(t.Context(), "does not fit", time.Time{})
		must(t, err)
		n, err := w.Write(data(3000))
		wantError(t, "Write", err, tape.ErrNoSpace)
		if n != 2000 {
			t.Errorf("Write = %d, want the 2000 bytes up to the end", n)
		}
		w.Abort()
		if u, err := v.Usage(); err != nil || u.Free != 0 {
			t.Errorf("usage = %+v, %v; want nothing free", u, err)
		}
		must(t, v.Unmount())
		v = mount(t, d, tape.ReadWrite)
		wantError(t, "Create", writeFile(t.Context(), v, "next", nil), tape.ErrNoSpace)
		if got := paths(t, v); got != "fits" {
			t.Errorf("files = %s", got)
		}
		must(t, v.Unmount())
	})
}

// Other than one that ends early, a tape that is smaller than its generation says tells so as soon
// as it is mounted.
func TestSmallerTape(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "first", data(2000)))
		must(t, v.Unmount())
		must(t, c.Shrink(5000))
		v = mount(t, d, tape.ReadWrite)
		u, err := v.Usage()
		if err != nil || u.Capacity != 5000 || u.Free == 0 || u.Free > 3000 {
			t.Errorf("usage = %+v, %v", u, err)
		}
		wantError(t, "Write", writeFile(t.Context(), v, "does not fit", data(int(u.Free)+1)), tape.ErrNoSpace)
		must(t, v.Unmount())
		if got := c.State(); got.Capacity != 5000 || !got.Faulty {
			t.Errorf("State = %+v", got)
		}
		must(t, c.ClearFaults())
		if got := c.State(); got.Capacity != 1_000_000 || got.Faulty {
			t.Errorf("after ClearFaults: %+v", got)
		}
	})
}

// The chip still says what is on a tape that LTFS cannot read, and nothing on it changes.
func TestTapeThatCannotBeMounted(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "first", data(1000)))
		must(t, v.Unmount())
		must(t, c.FailMounts())
		for _, mode := range []tape.MountMode{tape.ReadOnly, tape.ReadWrite} {
			_, err := d.Mount(t.Context(), mode)
			wantError(t, "Mount", err, tape.ErrMedia)
		}
		if st, err := d.Status(t.Context()); err != nil || st.Tape == nil || st.Tape.Volume.Name != "PS5 Vol. 3" || !c.State().Faulty {
			t.Errorf("the drive says %+v, %v", st, err)
		}
		must(t, c.ClearFaults())
		v = mount(t, d, tape.ReadOnly)
		if got := paths(t, v); got != "first" {
			t.Errorf("files = %s", got)
		}
		must(t, v.Unmount())
	})
}

// After the end, a drive that gives no warning leaves LTFS no room for any change.
func TestTapeEndsWithoutWarning(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, c.EndWithoutWarningAt(5000))
		must(t, writeFile(t.Context(), v, "first", data(1000)))
		must(t, writeFile(t.Context(), v, "second", data(1000)))
		must(t, v.Remove("first")) // as long as there is room
		wantError(t, "Write", writeFile(t.Context(), v, "does not fit", data(9000)), tape.ErrNoSpace)
		refuses := func() {
			t.Helper()
			wantError(t, "Remove", v.Remove("second"), tape.ErrNoSpace)
			wantError(t, "Remove of nothing", v.Remove("first"), fs.ErrNotExist)
			wantError(t, "Rename", v.Rename("second", "third"), tape.ErrNoSpace)
			wantError(t, "Create", writeFile(t.Context(), v, "next", nil), tape.ErrNoSpace)
			if got := paths(t, v); got != "second" {
				t.Errorf("files = %s", got)
			}
		}
		refuses()
		must(t, v.Sync())
		refuses()
		must(t, v.Unmount())
		_, err := d.Mount(t.Context(), tape.ReadWrite)
		wantError(t, "Mount", err, tape.ErrNoSpace)
		v = mount(t, d, tape.ReadOnly)
		if got := paths(t, v); got != "second" {
			t.Errorf("files = %s", got)
		}
		must(t, v.Unmount())
		must(t, c.ClearFaults())
		v = mount(t, d, tape.ReadWrite)
		must(t, v.Remove("second"))
		must(t, v.Unmount())
	})
}

// An application that stopped in the middle of a file must be able to go on.
func TestAbortedFileAsTheOnlyChange(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		_, v := insertVolume(t, s, d)
		w, err := v.Create(t.Context(), "a", time.Time{})
		must(t, err)
		_, err = w.Write(make([]byte, 5000))
		must(t, err)
		w.Abort()
		must(t, v.Unmount())
		v = mount(t, d, tape.ReadWrite)
		if u, err := v.Usage(); err != nil || u.Used() < 5000 {
			t.Errorf("Usage = %+v, %v, but the space of an aborted file is not free again", u, err)
		}
		must(t, writeFile(t.Context(), v, "a", []byte("again")))
		must(t, v.Unmount())
	})
}

// Two drives of different generations work at the same time.
func TestTwoDrives(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, lto5 *Drive) {
		lto7 := addDrive(t, s, "HU2", 7)
		c5, v5 := insertVolume(t, s, lto5)
		_, v7 := insertVolume(t, s, lto7)
		if err := lto7.Insert(c5); err == nil {
			t.Error("one tape is in two drives")
		}
		start := time.Now()
		done := make(chan error)
		for _, v := range []tape.Volume{v5, v7} {
			go func() { done <- errors.Join(writeFile(t.Context(), v, "big", data(900_000)), v.Unmount()) }()
		}
		var took []time.Duration
		for range 2 {
			must(t, <-done)
			took = append(took, time.Since(start).Round(time.Minute))
		}
		// 90 % of 1.5 TB at 140 MB/s and of 6 TB at 300 MB/s, not one after the
		// other.
		if took[0] != 162*time.Minute || took[1] != 301*time.Minute {
			t.Errorf("took %v", took)
		}
		for d, want := range map[*Drive]tape.Generation{lto5: 5, lto7: 7} {
			if got := status(t, d).Tape.Generation; got != want || d.Info().Generation != want {
				t.Errorf("drive of %s holds a tape of %s, want %s", d.Info().Generation, got, want)
			}
		}
		// An LTO-7 drive reads LTO-5 tapes.
		must(t, lto5.Eject())
		must(t, lto5.TakeOut())
		must(t, lto7.Eject())
		must(t, lto7.Insert(c5))
		must(t, lto7.Load(t.Context()))
		v := mount(t, lto7, tape.ReadOnly)
		if got, err := readFile(t, v, "big"); err != nil || len(got) != 900_000 {
			t.Errorf("%d bytes, %v", len(got), err)
		}
		must(t, v.Unmount())
	})
}

func TestConcurrentCallsToAVolume(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		_, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "a", data(10)))
		done := make(chan error)
		go func() { done <- v.Sync() }()
		synctest.Wait()
		wantError(t, "Create during Sync", writeFile(t.Context(), v, "b", nil), tape.ErrBusy)
		wantError(t, "Sync during Sync", v.Sync(), tape.ErrBusy)
		wantError(t, "Unmount during Sync", v.Unmount(), tape.ErrBusy)
		if got := paths(t, v); got != "a" {
			t.Errorf("files during Sync = %s", got)
		}
		must(t, <-done)
		must(t, v.Unmount())
	})
}

// The application dies, and another one uses the same drive.
func TestCrashApp(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		_, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "synced", data(10)))
		must(t, v.Sync())
		must(t, writeFile(t.Context(), v, "lost", data(10)))
		d.CrashApp()
		again := mount(t, d, tape.ReadWrite)
		wantError(t, "old volume", v.Sync(), tape.ErrUnmounted)
		wantError(t, "old volume", v.Unmount(), tape.ErrUnmounted)
		if got := paths(t, again); got != "synced" {
			t.Errorf("files = %s", got)
		}
		must(t, again.Unmount())
	})
}

// Everything, with the tape in the drive, comes back from the directory.
func TestOpenAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir)
		must(t, err)
		d := addDrive(t, s, "HU1", 5)
		c, v := insertVolume(t, s, d)
		modTime := time.Date(2025, 12, 1, 10, 0, 0, 123, time.UTC)
		w, err := v.Create(t.Context(), "folder/synced", modTime)
		must(t, err)
		must(t, w.Close())
		must(t, v.Sync())
		must(t, c.MakeUnreadable("later", 0))
		must(t, writeFile(t.Context(), v, "lost", data(10)))
		_, err = s.AddTape(TapeOptions{ID: "blank", Generation: 7, WriteProtected: true})
		must(t, err)

		s, err = Open(dir)
		must(t, err)
		if got := len(s.Tapes()); got != 2 || s.Tape("blank") == nil || s.Tape("none") != nil {
			t.Errorf("%d tapes", got)
		}
		d = addDrive(t, s, "HU1", 5)
		must(t, d.Load(t.Context()))
		if st := status(t, d); st.Tape.Volume != v.Info() || *st.Loads != 2 {
			t.Errorf("status = %+v", st)
		}
		v = mount(t, d, tape.ReadWrite)
		files, err := v.List(t.Context())
		must(t, err)
		if len(files) != 1 || files[0].Path != "folder/synced" || !files[0].ModTime.Equal(modTime) {
			t.Errorf("files = %+v", files)
		}
		must(t, writeFile(t.Context(), v, "later", data(10)))
		_, err = readFile(t, v, "later")
		wantError(t, "fault from before", err, tape.ErrMedia)
		must(t, v.Unmount())
	})
}

func TestFilesDir(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		shown := func() string {
			var all []string
			must(t, fs.WalkDir(os.DirFS(c.FilesDir()), ".", func(path string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					content, readErr := os.ReadFile(filepath.Join(c.FilesDir(), path))
					all, err = append(all, fmt.Sprintf("%s:%d", path, len(content))), readErr
				}
				return err
			}))
			return strings.Join(all, " ")
		}
		must(t, writeFile(t.Context(), v, "_tapeshelf/README.txt", data(10)))
		must(t, writeFile(t.Context(), v, "item/a", data(20)))
		if got := shown(); got != "" {
			t.Errorf("before Sync: %s", got)
		}
		must(t, v.Sync())
		if got := shown(); got != "_tapeshelf/README.txt:10 item/a:20" {
			t.Errorf("after Sync: %s", got)
		}
		must(t, v.Remove("_tapeshelf/README.txt"))
		must(t, writeFile(t.Context(), v, "_tapeshelf/README.txt", data(11)))
		must(t, v.Remove("item/a"))
		must(t, v.Unmount())
		if got := shown(); got != "_tapeshelf/README.txt:11" {
			t.Errorf("after Unmount: %s", got)
		}
	})
}

// Who has the directory sees every sync in it, without asking for it again.
func TestShowFiles(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		s.ShowFiles()
		c, v := insertVolume(t, s, d)
		dir := c.FilesDir()
		want := func(when string, names ...string) {
			t.Helper()
			entries, err := os.ReadDir(dir)
			must(t, err)
			var got []string
			for _, e := range entries {
				got = append(got, e.Name())
			}
			if !slices.Equal(got, names) {
				t.Errorf("%s: the directory has %q, want %q", when, got, names)
			}
		}
		want("with an empty volume")
		must(t, writeFile(t.Context(), v, "a", data(10)))
		must(t, v.Sync())
		want("after a sync", "a")
		must(t, writeFile(t.Context(), v, "b", data(10)))
		must(t, v.Rename("a", "c"))
		want("before the next one", "a")
		must(t, v.Sync())
		want("after a sync with another name", "b", "c")
		must(t, v.Remove("b"))
		must(t, v.Unmount())
		want("after Unmount", "c")
	})
}

// A tape has no data that nobody can read any more, also after a power cut.
func TestNoDataIsLeft(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		want := func(when string, n int) {
			t.Helper()
			entries, err := os.ReadDir(c.path("data"))
			must(t, err)
			if len(entries) != n {
				t.Errorf("%s: there are %d files, want %d", when, len(entries), n)
			}
		}
		must(t, writeFile(t.Context(), v, "a", data(10)))
		must(t, writeFile(t.Context(), v, "b", data(10)))
		must(t, v.Sync())
		must(t, v.Remove("a"))
		must(t, writeFile(t.Context(), v, "short-lived", data(10)))
		must(t, v.Remove("short-lived"))
		must(t, v.Sync())
		want("after a sync", 1)
		must(t, writeFile(t.Context(), v, "lost", data(10)))
		d.PowerOff()
		wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
		d.PowerOn()
		must(t, d.Load(t.Context()))
		v = mount(t, d, tape.ReadWrite)
		must(t, writeFile(t.Context(), v, "later", data(10)))
		must(t, v.Unmount())
		want("after a power cut", 2)
	})
}

// Damage of files on a tape must not show on the files after Erase and Format.
func TestEraseForgetsDamagedFiles(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := insertVolume(t, s, d)
		must(t, writeFile(t.Context(), v, "a", data(10)))
		must(t, c.MakeUnreadable("a", 0))
		must(t, v.Unmount())
		must(t, d.Erase(t.Context(), status(t, d).Tape.Cartridge))
		must(t, d.Format(t.Context(), tape.FormatOptions{Name: "x", Barcode: "T00001L5"}))
		v = mount(t, d, tape.ReadWrite)
		must(t, writeFile(t.Context(), v, "a", data(10)))
		_, err := readFile(t, v, "a")
		must(t, err)
		must(t, v.Unmount())
	})
}

func TestWrongOptions(t *testing.T) {
	s, err := Open(t.TempDir())
	must(t, err)
	_, err = s.AddTape(TapeOptions{ID: "a", Generation: 5})
	must(t, err)
	for _, opts := range []TapeOptions{{ID: "a", Generation: 5}, {ID: "../b", Generation: 5}, {}, {Generation: 12}, {Generation: 5, Capacity: -1}} {
		if _, err := s.AddTape(opts); err == nil {
			t.Errorf("tape %+v is accepted", opts)
		}
	}
	addDrive(t, s, "HU1", 5)
	for _, opts := range []DriveOptions{{Serial: "HU1", Generation: 5}, {Generation: 5}, {Serial: "a/b", Generation: 5}, {Serial: "HU2"}, {Serial: "HU2", Generation: 5, Speed: -1}} {
		if _, err := s.AddDrive(opts); err == nil {
			t.Errorf("drive %+v is accepted", opts)
		}
	}
}

func TestTapeState(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c := insert(t, s, d, TapeOptions{Generation: 5, Content: tape.ContentVolume})
		must(t, c.EndAt(1000))
		got := c.State()
		if got.Volume.UUID == "" {
			t.Error("the volume is missing")
		}
		got.Volume = tape.VolumeInfo{}
		want := TapeState{ID: "tape-1", Generation: 5, Capacity: 1_500_000, Content: tape.ContentVolume, Drive: "HU1", Faulty: true}
		if got != want {
			t.Errorf("State = %+v\nwant %+v", got, want)
		}
		must(t, d.Eject())
		must(t, c.ClearFaults())
		if got := c.State(); !got.Ejected || got.Faulty {
			t.Errorf("after Eject and ClearFaults: %+v", got)
		}
		must(t, d.TakeOut())
		if got := c.State(); got.Drive != "" || got.Ejected {
			t.Errorf("after TakeOut: %+v", got)
		}
		d.PowerOff()
		if d.PoweredOn() {
			t.Error("the drive is on after PowerOff")
		}
	})
}

// Somebody may have chosen a directory with other things in it.
func TestNewTapeLeavesOtherDirectoriesAlone(t *testing.T) {
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "tapes", "tape-1"), 0o755))
	s, err := Open(dir)
	must(t, err)
	c, err := s.AddTape(TapeOptions{Generation: 5})
	must(t, err)
	if c.ID() != "tape-2" {
		t.Errorf("the new tape is %s, want tape-2", c.ID())
	}
	if _, err := s.AddTape(TapeOptions{ID: "tape-1", Generation: 5}); err == nil {
		t.Error("AddTape takes a directory that is something else")
	}
}
