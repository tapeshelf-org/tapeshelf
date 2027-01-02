package fake

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// unmountedOnce inserts a tape with the files a and b from before a proper unmount, and mounts it again.
func unmountedOnce(t *testing.T, s *Shelf, d *Drive) (*Tape, tape.Volume) {
	t.Helper()
	c, v := insertVolume(t, s, d)
	must(t, writeFile(t.Context(), v, "a", data(10)))
	must(t, writeFile(t.Context(), v, "b", data(20)))
	must(t, v.Unmount())
	return c, mount(t, d, tape.ReadWrite)
}

// wantNoEnd looks at a tape that has lost its end, in a drive that says so.
func wantNoEnd(t *testing.T, d *Drive) {
	t.Helper()
	must(t, d.Load(t.Context()))
	if got := status(t, d).Tape.End; got != tape.EndMissing {
		t.Errorf("the end is %s, want it missing", got)
	}
	wantError(t, "Mount for writing", mountError(d), tape.ErrNoEnd)
	v := mount(t, d, tape.ReadOnly)
	if got := paths(t, v); got != "a b" {
		t.Errorf("files = %q, want those of the last proper unmount", got)
	}
	for name, size := range map[string]int{"a": 10, "b": 20} {
		if got, err := readFile(t, v, name); err != nil || string(got) != string(data(size)) {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}
	must(t, v.Unmount())
}

// Each way to cut the power can take the end, and the tape keeps that when everything starts again.
func TestNoEndAfterEachPowerCut(t *testing.T) {
	for _, tt := range []struct {
		name string
		cut  func(d *Drive)
	}{
		{"at once", nil},
		{"after some bytes", func(d *Drive) { d.PowerOffAfter(15) }},
		{"before the index", func(d *Drive) { d.PowerOffAtSync(1, BeforeIndex) }},
		{"after the index", func(d *Drive) { d.PowerOffAtSync(1, AfterIndex) }},
		{"after the index of a later sync", func(d *Drive) { d.PowerOffAtSync(2, AfterIndex) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
				c, v := unmountedOnce(t, s, d)
				d.LoseEnd()
				if tt.cut != nil {
					tt.cut(d)
				}
				var err error
				for _, step := range []func() error{
					func() error { return v.Remove("a") },
					func() error { return writeFile(t.Context(), v, "a", data(30)) },
					v.Sync,
					func() error { return v.Rename("b", "c") },
					v.Sync,
				} {
					if err = step(); err != nil {
						break
					}
				}
				if tt.cut == nil {
					must(t, err)
					d.PowerOff()
				} else {
					wantError(t, "the session", err, tape.ErrDriveGone)
				}
				wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
				d.PowerOn()
				wantNoEnd(t, d)

				again, err := Open(s.dir)
				must(t, err)
				d = addDrive(t, again, d.info.Serial, d.info.Generation)
				wantNoEnd(t, d)
				if files, err := again.Tape(c.ID()).Files(); err != nil || len(files) != 2 {
					t.Errorf("Files = %+v, %v, want what the next mount shows", files, err)
				}
				must(t, d.Erase(t.Context(), c.meta.Serial))
				if got := status(t, d).Tape; got.End != tape.EndMarked || got.Content != tape.ContentBlank {
					t.Errorf("tape after Erase = %+v, want it blank with its end", got)
				}
				must(t, d.Format(t.Context(), tape.FormatOptions{Name: "Again", Barcode: "T00001L5"}))
			})
		})
	}
}

// A cut in Unmount takes the older index, which LTFS overwrites then, but the new one is on the tape already.
func TestNoEndAfterACutInUnmount(t *testing.T) {
	for _, tt := range []struct {
		name string
		cut  func(d *Drive)
		sync bool // nothing changes between the last sync and Unmount
		want string
	}{
		{"before the index", func(d *Drive) { d.PowerOffAtSync(1, BeforeIndex) }, false, "a b"},
		{"after the index", func(d *Drive) { d.PowerOffAtSync(1, AfterIndex) }, false, "b c"},
		{"later", func(d *Drive) { time.AfterFunc(unmountTime/2, d.PowerOff) }, true, "b c"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
				c, v := unmountedOnce(t, s, d)
				must(t, v.Remove("a"))
				must(t, writeFile(t.Context(), v, "c", data(30)))
				if tt.sync {
					must(t, v.Sync())
				}
				d.LoseEnd()
				tt.cut(d)
				wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
				d.PowerOn()
				must(t, d.Load(t.Context()))
				wantError(t, "Mount for writing", mountError(d), tape.ErrNoEnd)
				v = mount(t, d, tape.ReadOnly)
				if got := paths(t, v); got != tt.want {
					t.Errorf("files = %q, want %q", got, tt.want)
				}
				for _, name := range strings.Fields(tt.want) {
					if _, err := readFile(t, v, name); err != nil {
						t.Errorf("%s: %v", name, err)
					}
				}
				must(t, v.Unmount())
				if names, err := os.ReadDir(c.path("data")); err != nil || len(names) != 2 {
					t.Errorf("%d files of data, %v, want 2", len(names), err)
				}
			})
		})
	}
}

// Without an index that can be trusted, only the label says which tape it is, and only if the end is missing.
func TestLostIndex(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := unmountedOnce(t, s, d)
		uuid := v.Info().UUID
		d.LoseEnd()
		d.PowerOff()
		v.Unmount()
		d.PowerOn()
		must(t, d.Load(t.Context()))
		must(t, c.LoseIndex())
		got := status(t, d).Tape
		if got.Content != tape.ContentUnknown || got.Volume != (tape.VolumeInfo{}) || got.LabelUUID != uuid || got.End != tape.EndMissing || got.Unmounted {
			t.Errorf("the tape is %+v, want only the label %s", got, uuid)
		}
		wantError(t, "Mount for writing", mountError(d), tape.ErrNoEnd)
		for _, mode := range []tape.MountMode{tape.ReadOnly, tape.ReadNoEnd} {
			_, err := d.Mount(t.Context(), mode)
			wantError(t, "Mount for reading", err, tape.ErrMedia)
		}
		must(t, d.HideEnd(true))
		must(t, d.Eject())
		must(t, d.Load(t.Context()))
		if got := status(t, d).Tape; got.Content != tape.ContentUnknown || got.KnownUUID() != "" {
			t.Errorf("a drive that does not say that the end is missing has %+v", got)
		}
		must(t, d.Erase(t.Context(), got.Cartridge))
		if got := status(t, d).Tape; got.Content != tape.ContentBlank || got.KnownUUID() != "" {
			t.Errorf("after the erasure, the tape is %+v", got)
		}
	})
}

// Only a power cut while a volume is mounted for writing takes the end, and only if somebody has asked.
func TestEndStays(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		_, v := unmountedOnce(t, s, d)
		want := func(what string) {
			t.Helper()
			d.PowerOn()
			must(t, d.Load(t.Context()))
			if got := status(t, d).Tape.End; got != tape.EndMarked {
				t.Errorf("%s: the end is %s, want it marked", what, got)
			}
		}
		d.PowerOff()
		v.Unmount()
		want("nobody has asked")
		v = mount(t, d, tape.ReadWrite)
		must(t, v.Unmount())

		d.LoseEnd()
		d.PowerOff()
		want("nothing is mounted")
		v = mount(t, d, tape.ReadOnly)
		d.PowerOff()
		v.Unmount()
		want("mounted for reading")
		v = mount(t, d, tape.ReadWrite)
		d.EndLTFS()
		d.PowerOff()
		v.Unmount()
		want("LTFS has ended before")

		v = mount(t, d, tape.ReadWrite)
		d.PowerOff()
		v.Unmount()
		d.PowerOn()
		wantNoEnd(t, d)
	})
}

// A repair is no proper unmount, and a file that was removed since the last one is still there.
func TestNoEndAfterARepair(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		_, v := unmountedOnce(t, s, d)
		must(t, v.Remove("a"))
		must(t, writeFile(t.Context(), v, "c", data(30)))
		must(t, v.Sync())
		d.CrashApp()
		again, err := Open(s.dir) // the next process
		must(t, err)
		d = addDrive(t, again, d.info.Serial, d.info.Generation)
		must(t, d.Load(t.Context()))
		v = mount(t, d, tape.ReadWrite)
		if got := paths(t, v); got != "b c" {
			t.Errorf("files after the repair = %q", got)
		}
		must(t, writeFile(t.Context(), v, "d", data(30)))
		must(t, v.Sync())
		d.LoseEnd()
		d.PowerOff()
		v.Unmount()
		d.PowerOn()
		wantNoEnd(t, d)
	})
}

// The data of a removed file is kept only until the next proper unmount.
func TestDataOfARemovedFileGoes(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, d *Drive) {
		c, v := unmountedOnce(t, s, d)
		left := func() int {
			t.Helper()
			names, err := os.ReadDir(c.path("data"))
			must(t, err)
			return len(names)
		}
		must(t, v.Remove("a"))
		must(t, v.Sync())
		if got := left(); got != 2 {
			t.Errorf("%d files after the sync, want 2", got)
		}
		must(t, v.Unmount())
		if got := left(); got != 1 {
			t.Errorf("%d files after the unmount, want 1", got)
		}
	})
}

// LTFS mounts nothing without the end, so Mount finds out what the drive does not say, once for each time
// that the tape is loaded.
func TestNoEndInADriveThatCannotSayIt(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, telling *Drive) {
		d, err := s.AddDrive(DriveOptions{Serial: "SILENT", Generation: 5, EndUnknown: true})
		must(t, err)
		c, v := unmountedOnce(t, s, d)
		d.LoseEnd()
		d.PowerOff()
		wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
		d.PowerOn()
		for _, mode := range []tape.MountMode{tape.ReadOnly, tape.ReadWrite} {
			must(t, d.Load(t.Context()))
			must(t, d.Eject())
			must(t, d.TakeOut())
			must(t, c.SetWriteProtected(mode == tape.ReadOnly)) // otherwise that mount wants a repair first
			must(t, d.Insert(c))
			must(t, d.Load(t.Context()))
			if got := status(t, d).Tape.End; got != tape.EndUnknown {
				t.Errorf("the end is %s before the first mount, want it unknown", got)
			}
			_, err := d.Mount(t.Context(), mode)
			wantError(t, "Mount", err, tape.ErrNoEnd)
			wantNoEnd(t, d)
		}
		must(t, d.Eject())
		must(t, d.TakeOut())

		// Another drive can say it. The tab changes nothing.
		must(t, c.SetWriteProtected(true))
		must(t, telling.Insert(c))
		wantNoEnd(t, telling)
		must(t, telling.Eject())
		must(t, telling.TakeOut())
		must(t, c.SetWriteProtected(false))

		must(t, d.Insert(c))
		must(t, d.Load(t.Context()))
		must(t, d.Erase(t.Context(), c.meta.Serial))
		must(t, d.Format(t.Context(), tape.FormatOptions{Name: "Again", Barcode: "T00001L5"}))
		must(t, mount(t, d, tape.ReadWrite).Unmount())
	})
}

// ReadNoEnd takes the word of its caller, also for a tape that would need a repair, and reads what the last
// unmount has left.
func TestReadNoEnd(t *testing.T) {
	bubble(t, func(t *testing.T, s *Shelf, _ *Drive) {
		d, err := s.AddDrive(DriveOptions{Serial: "SILENT", Generation: 5, EndUnknown: true})
		must(t, err)
		_, v := unmountedOnce(t, s, d)
		must(t, writeFile(t.Context(), v, "later", data(30)))
		must(t, v.Sync())
		d.PowerOff()
		wantError(t, "Unmount", v.Unmount(), tape.ErrDriveGone)
		d.PowerOn()
		must(t, d.Load(t.Context()))
		_, err = d.Mount(t.Context(), tape.ReadOnly)
		wantError(t, "Mount without knowing it", err, tape.ErrNeedsRepair)
		v = mount(t, d, tape.ReadNoEnd)
		wantError(t, "Remove", v.Remove("a"), tape.ErrReadOnly)
		must(t, v.Unmount())
		wantNoEnd(t, d)
		_, err = d.Mount(t.Context(), tape.ReadWrite)
		wantError(t, "Mount for writing", err, tape.ErrNoEnd)
	})
}
