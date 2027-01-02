package ltfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/tapetest"
)

// rig is a Drive with a tape, all of it in memory.
type rig struct {
	lines *logBuffer // the log
	*Drive
	t    *testing.T
	scsi *emulator
	ltfs *fakeLTFS
	tape *cartridge
}

func newRig(t *testing.T) *rig {
	c := newCartridge("ABC1234567")
	e := newEmulator(c)
	l := &fakeLTFS{drive: e}
	log := &logBuffer{}
	d := assemble(DriveConfig{
		Info:     tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 5-SCSI", Device: "/dev/sg1", Generation: 5},
		StateDir: "/nowhere",
		Log:      slog.New(slog.NewTextHandler(io.MultiWriter(t.Output(), log), &slog.HandlerOptions{Level: slog.LevelDebug})),
	}, l, e.device)
	return &rig{lines: log, Drive: d, t: t, scsi: e, ltfs: l, tape: c}
}

// cutPower switches the drive off and on again.
func (r *rig) cutPower() {
	r.scsi.set(func() { r.scsi.news = append(r.scsi.news, resetNews) })
	if s := r.ltfs.session; s != nil {
		s.c.mu.Lock()
		s.lost, s.message = syscall.EIO, "LTFS12045E Cannot write block: backend call failed (-21723)."
		s.c.mu.Unlock()
	}
}

func TestConformance(t *testing.T) {
	for _, tt := range []struct {
		name   string
		silent bool // the drive does not have the log page for the end of the data
	}{{"a drive that says whether the end is there", false}, {"a drive that cannot say it", true}} {
		t.Run(tt.name, func(t *testing.T) {
			tapetest.Run(t, func(t *testing.T) tapetest.Bench {
				r := newRig(t)
				r.tape.capacity = 5 << 20
				if tt.silent {
					r.scsi.unknown = 0x17
				}
				return tapetest.Bench{Drive: r, CutPower: func(*testing.T) { r.cutPower() }, FillTape: true, LoseEnd: func(*testing.T) { r.loseEnd() }}
			})
		})
	}
}

// must fails the test for an error that is not expected.
func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) want(what string, got, want error) {
	r.t.Helper()
	if !errors.Is(got, want) {
		r.t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func (r *rig) status() tape.Status {
	r.t.Helper()
	st, err := r.Status(r.t.Context())
	r.must(err)
	return st
}

// loadedTape returns what Status says about the tape.
func (r *rig) loadedTape() tape.Tape {
	r.t.Helper()
	st := r.status()
	if st.Tape == nil {
		r.t.Fatalf("no tape in %+v", st)
	}
	return *st.Tape
}

// wantCalls checks which programs ran since the last call.
func (r *rig) wantCalls(want ...string) {
	r.t.Helper()
	got := slices.DeleteFunc(r.ltfs.called(), func(c string) bool {
		return slices.Contains([]string{"leftover", "volume", "usage", "root", "walk", "end"}, c)
	})
	if !slices.Equal(got, want) {
		r.t.Errorf("LTFS was called for %q, want %q", got, want)
	}
}

var options = tape.FormatOptions{Name: "Retro Games Vol. 1", Barcode: "T00007L5"}

// TestIdentify has everything that can be in a drive, and what each operation makes of
// it. No program of LTFS may start for a tape that is not proved to be right.
func TestIdentify(t *testing.T) {
	const uuid = "83850c7f-3fc3-4e41-9977-049beee964d4"
	index := firstIndex(uuid, "Vol &amp; 1")
	volume := []any{vol1("T00001"), nil, label(uuid, "a"), nil, nil, index, nil}
	data := []any{vol1("T00001"), nil, label(uuid, "b"), nil, nil, index, nil}
	upTo := func(n int) [2][]any { return [2][]any{volume[:n:n], data} }
	replaced := func(at int, with any) [2][]any {
		b := slices.Clone(volume)
		b[at] = with
		return [2][]any{b, data}
	}
	known := tape.VolumeInfo{UUID: uuid, Name: "Vol &amp; 1", Barcode: "T00001L5"}

	for _, tt := range []struct {
		name    string
		blocks  [2][]any
		change  func(*rig)
		content tape.Content
		volume  tape.VolumeInfo
		// The errors of Format, and of a ReadWrite mount.
		format, mount error
	}{
		{name: "blank", content: tape.ContentBlank, mount: tape.ErrNoVolume},
		{name: "blank with two partitions", change: func(r *rig) { r.scsi.partitions = 2 }, content: tape.ContentBlank, mount: tape.ErrNoVolume},
		{name: "data on the second partition alone", blocks: [2][]any{nil, {[]byte("tar")}},
			content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "file mark on the second partition alone", blocks: [2][]any{nil, {nil}},
			content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "second partition unreadable", blocks: [2][]any{nil, {unreadable}},
			content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},
		{name: "tar archive", blocks: [2][]any{{[]byte("Games/a.iso\x00\x00\x00")}, nil},
			content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "file mark first", blocks: [2][]any{{nil, []byte("data")}, nil},
			content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "label of a backup program", blocks: [2][]any{{[]byte("VOL1BACKUP" + strings.Repeat(" ", 70))}, nil},
			content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},

		{name: "volume", blocks: [2][]any{volume, data},
			content: tape.ContentVolume, volume: known, format: tape.ErrNotBlank},
		{name: "volume with the whole barcode in the chip", blocks: [2][]any{volume, data},
			change:  func(r *rig) { r.scsi.override[0x0806] = memoryValue(0x0806, 1, padded("T00001L6", 32, ' ')) },
			content: tape.ContentVolume, volume: tape.VolumeInfo{UUID: uuid, Name: known.Name, Barcode: "T00001L6"}, format: tape.ErrNotBlank},
		{name: "volume with the barcode of another tape in the chip", blocks: [2][]any{volume, data},
			change:  func(r *rig) { r.scsi.override[0x0806] = memoryValue(0x0806, 1, padded("T00002L5", 32, ' ')) },
			content: tape.ContentVolume, volume: known, format: tape.ErrNotBlank},
		{name: "volume without a serial", blocks: replaced(0, vol1("")),
			content: tape.ContentVolume, volume: tape.VolumeInfo{UUID: uuid, Name: known.Name}, format: tape.ErrNotBlank},
		{name: "volume with an encoded name",
			blocks:  replaced(5, bytes.Replace(index, []byte("<name>Vol &amp;amp; 1"), []byte(`<name percentencoded="true">A%3AB`), 1)),
			content: tape.ContentVolume, volume: tape.VolumeInfo{UUID: uuid, Name: "A:B", Barcode: "T00001L5"}, format: tape.ErrNotBlank},

		{name: "format ended after the first label", blocks: upTo(1), content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "format ended after the file mark", blocks: upTo(2), content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "format ended after the labels", blocks: upTo(5), content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "one partition", blocks: [2][]any{volume, nil}, content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "index of another volume", blocks: replaced(5, firstIndex("11111111-3fc3-4e41-9977-049beee964d4", "x")),
			content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "no label of LTFS", blocks: replaced(2, []byte("<other/>")), content: tape.ContentOther, format: tape.ErrNotBlank, mount: tape.ErrNoVolume},
		{name: "label unreadable", blocks: replaced(2, unreadable), content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},
		{name: "index unreadable", blocks: replaced(5, unreadable), content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},

		{name: "first block unreadable", blocks: [2][]any{{unreadable}, nil},
			content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},
		{name: "void tape", blocks: [2][]any{{sense{key: 8, code: 0x1401}}, nil},
			content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},
		{name: "a drive that does not locate", change: func(r *rig) { r.scsi.refuse[0x92] = unsupported },
			content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},
		{name: "a drive that does not tell the partitions", change: func(r *rig) { r.scsi.partitions = -1 },
			content: tape.ContentUnknown, format: tape.ErrNotBlank, mount: tape.ErrMedia},

		{name: "write-protected", change: func(r *rig) { r.tape.tab = true },
			content: tape.ContentBlank, format: tape.ErrWriteProtected, mount: tape.ErrNoVolume},
		{name: "write-protected volume", blocks: [2][]any{volume, data}, change: func(r *rig) { r.tape.tab = true },
			content: tape.ContentVolume, volume: known, format: tape.ErrWriteProtected, mount: tape.ErrWriteProtected},
		{name: "LTO-4", change: func(r *rig) { r.scsi.density = 0x46 },
			content: tape.ContentUnknown, format: tape.ErrGeneration, mount: tape.ErrGeneration},
		{name: "LTO-6", change: func(r *rig) { r.scsi.density = 0x5A },
			content: tape.ContentUnknown, format: tape.ErrGeneration, mount: tape.ErrGeneration},
		{name: "unknown generation", change: func(r *rig) { r.scsi.density = 0 },
			content: tape.ContentUnknown, format: tape.ErrGeneration, mount: tape.ErrGeneration},
		{name: "WORM", change: func(r *rig) { r.scsi.override[0x0408] = memoryValue(0x0408, 0x80, []byte{0x80}) },
			content: tape.ContentBlank, format: tape.ErrGeneration, mount: tape.ErrNoVolume},
		{name: "chip unreadable", change: func(r *rig) { r.scsi.refuse[0x8C] = sense{key: 3, code: 0x1112} },
			content: tape.ContentBlank, format: tape.ErrMedia, mount: tape.ErrNoVolume},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.tape.blocks = tt.blocks
			if tt.volume != (tape.VolumeInfo{}) {
				// What LTFS knows about it.
				r.tape.uuid = uuid
				r.tape.last = &content{files: map[string]*stored{}, folders: map[string]bool{}}
				r.tape.vouch(0, 1)
				r.tape.vouch(1, 1)
			}
			if tt.change != nil {
				tt.change(r)
			}
			if got := r.loadedTape(); got.Content != tt.content || got.Volume != tt.volume {
				t.Errorf("the tape is %+v, want %s with %+v", got, tt.content, tt.volume)
			}
			r.wantCalls()

			v, err := r.Mount(t.Context(), tape.ReadWrite)
			r.want("Mount", err, tt.mount)
			if err == nil {
				r.must(v.Unmount())
				r.ltfs.called()
			}
			r.wantCalls()
			err = r.Format(t.Context(), options)
			r.want("Format", err, tt.format)
			if tt.format != nil {
				r.wantCalls()
			} else {
				r.wantCalls("format")
			}
		})
	}
}

func TestGenerationOfTape(t *testing.T) {
	for _, tt := range []struct {
		medium  scsi.Generation
		drive   tape.Generation
		want    tape.Generation
		variant tape.Variant
	}{
		{scsi.LTO5, 5, 5, ""}, {scsi.LTO3, 5, 3, ""}, {"", 5, 0, ""}, {scsi.LTO7, 8, 7, ""}, {scsi.LTO9, 9, 9, ""},
		{scsi.LTO10, 9, 10, ""}, {scsi.LTO10, 10, 10, ""}, {scsi.LTOP10, 10, 10, tape.VariantP},
		{scsi.LTOM8, 8, 8, tape.VariantM8}, {scsi.LTOM8, 7, 0, tape.VariantM8}, {scsi.LTOM8, 9, 0, tape.VariantM8},
	} {
		if got, v := tapeGeneration(tt.medium, tt.drive), variant(tt.medium, scsi.KindData); got != tt.want || v != tt.variant {
			t.Errorf("%s in a drive of %s is %s %q", tt.medium, tt.drive, got, v)
		}
		if v := variant(tt.medium, scsi.KindWORM); v != tape.VariantWORM {
			t.Errorf("%s as WORM is %q", tt.medium, v)
		}
	}
}

// TestFormatReadsAgain changes the tape behind the back of the drive.
func TestFormatReadsAgain(t *testing.T) {
	r := newRig(t)
	if got := r.loadedTape(); got.Content != tape.ContentBlank {
		t.Fatalf("%+v", got)
	}
	// The news about the change went to another program.
	used := newCartridge("USED")
	used.format("Family archive", "T00010")
	r.scsi.set(func() { r.scsi.reel = used })
	r.want("Format", r.Format(t.Context(), options), tape.ErrNotBlank)

	// The same cartridge, which another program has written.
	used = newCartridge("SAME")
	r.scsi.insert(used)
	if got := r.loadedTape(); got.Content != tape.ContentBlank {
		t.Fatalf("%+v", got)
	}
	used.set(func() { used.blocks[0] = []any{[]byte("tar")} })
	r.want("Format", r.Format(t.Context(), options), tape.ErrNotBlank)
	r.want("Erase", r.Erase(t.Context(), "ABC1234567"), tape.ErrWrongTape)
	r.wantCalls()
}

func TestDriveFormat(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	if got, want := r.ltfs.formats, (FormatOptions{Name: options.Name, Serial: "T00007", Existing: Blank, BlockSize: 524288}); len(got) != 1 || got[0] != want {
		t.Errorf("mkltfs got %+v, want %+v", got, want)
	}
	if got := r.loadedTape(); got.Volume.Barcode != "T00007L5" || got.Label != options.Name {
		t.Errorf("%+v", got)
	}

	// Somebody presses the button and puts another tape in.
	r = newRig(t)
	other := newCartridge("OTHER")
	r.ltfs.within = func() { r.scsi.insert(other) }
	r.want("Format", r.Format(t.Context(), options), tape.ErrWrongTape)
	if other.chip[0][0x0803] != nil {
		t.Error("the label went to the other tape")
	}

	// The format fails halfway, and the tape is neither blank nor a volume.
	r = newRig(t)
	failure := errors.New("mkltfs failed")
	r.ltfs.within = func() { r.tape.blocks[0] = []any{vol1("T00007")} }
	r.ltfs.on(func(what string) error {
		if what == "format" {
			r.ltfs.within()
			return failure
		}
		return nil
	})
	r.want("Format", r.Format(t.Context(), options), failure)
	if got := r.loadedTape(); got.Content != tape.ContentOther {
		t.Errorf("after a format that failed the tape is %+v", got)
	}
}

func TestDriveErase(t *testing.T) {
	r := newRig(t)
	for _, wrong := range []string{"", "other"} {
		r.want("Erase", r.Erase(t.Context(), wrong), tape.ErrWrongTape)
	}
	r.wantCalls()
	r.tape.blocks[0] = []any{unreadable} // whatever is on it
	r.must(r.Erase(t.Context(), r.tape.serial))
	r.wantCalls("wipe")

	// A drive that does not call the tape blank afterwards.
	r = newRig(t)
	r.scsi.refuse[0x08] = sense{key: 8, code: 0x1403}
	r.want("Erase", r.Erase(t.Context(), r.tape.serial), tape.ErrMedia)

	// A chip that cannot be read has no serial number to compare.
	r = newRig(t)
	r.scsi.refuse[0x8C] = sense{key: 3, code: 0x1112}
	for _, cartridge := range []string{"", r.tape.serial} {
		r.want("Erase", r.Erase(t.Context(), cartridge), tape.ErrWrongTape)
	}
	r.wantCalls()
}

// TestFormatThatWasCutOff ends mkltfs at some moment. The drive must read the tape again, whatever is on
// it now, and a second Format may only begin on a tape that is still blank.
func TestFormatThatWasCutOff(t *testing.T) {
	for _, tt := range []struct {
		name  string
		does  func(c *cartridge)
		is    tape.Content
		again error
		calls []string
	}{
		{"before it wrote", func(*cartridge) {}, tape.ContentBlank, nil, []string{"format"}},
		{"halfway", func(c *cartridge) { c.blocks[0] = []any{vol1("T00007")} }, tape.ContentOther, tape.ErrNotBlank, nil},
		{"after the last index", func(c *cartridge) { c.format(options.Name, "T00007") }, tape.ContentVolume, tape.ErrNotBlank, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			r.status()
			r.ltfs.on(func(what string) error {
				if what != "format" {
					return nil
				}
				tt.does(r.tape)
				return fmt.Errorf("killed: %w", tape.ErrProgramEnded)
			})
			r.want("Format", r.Format(t.Context(), options), tape.ErrDriveGone)
			r.ltfs.on(nil)
			r.wantCalls("format")
			if got := r.loadedTape(); got.Content != tt.is || got.Cartridge != r.tape.serial {
				t.Errorf("the tape is %+v, want the content %s", got, tt.is)
			}
			r.want("the second Format", r.Format(t.Context(), options), tt.again)
			r.wantCalls(tt.calls...)
		})
	}
}

// Another program, such as tapeshelf lab, has the drive for a moment. It can keep both ways to it
// busy: the one of a Drive and the one of LTFS.
func TestAnotherProgramHasTheDrive(t *testing.T) {
	t.Parallel()
	formatted := func(r *rig) { r.must(r.Format(r.t.Context(), options)) }
	mount := func(r *rig) error {
		v, err := r.Mount(r.t.Context(), tape.ReadWrite)
		if err == nil {
			err = v.Unmount()
		}
		return err
	}
	for name, tt := range map[string]struct {
		before func(*rig)
		do     func(*rig) error
		what   string // the program that is kept from the drive
	}{
		"format": {func(*rig) {}, func(r *rig) error { return r.Format(r.t.Context(), options) }, "format"},
		"erase":  {formatted, func(r *rig) error { return r.Erase(r.t.Context(), r.tape.serial) }, "wipe"},
		"mount":  {formatted, mount, "mount"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				busy := func(r *rig, is bool) { r.scsi.set(func() { r.scsi.busy = is }) }
				r := newRig(t)
				tt.before(r)
				busy(r, true)
				time.AfterFunc(5*time.Second, func() { busy(r, false) })
				begun := time.Now()
				r.must(tt.do(r))
				if took := time.Since(begun); took < 5*time.Second || took > 6*time.Second {
					t.Errorf("it took %v", took)
				}

				// It comes back right before LTFS, and each time again.
				r = newRig(t)
				tt.before(r)
				r.ltfs.called()
				tries := 0
				r.ltfs.on(func(what string) error {
					if what != tt.what {
						return nil
					}
					if tries++; tries < 4 {
						return tape.ErrInUse
					}
					return nil
				})
				r.must(tt.do(r))
				if tries != 4 {
					t.Errorf("LTFS was started %d times", tries)
				}

				// It stays.
				r = newRig(t)
				tt.before(r)
				r.status()
				r.ltfs.called()
				busy(r, true)
				begun = time.Now()
				err := tt.do(r)
				r.want(name, err, tape.ErrInUse)
				if took := time.Since(begun); errors.Is(err, tape.ErrDriveGone) || took < 10*time.Second || took > time.Minute {
					t.Errorf("%v after %v", err, took)
				}
				r.wantCalls()
				// Nobody waits for the state, because it is asked for again soon.
				begun = time.Now()
				_, err = r.Status(t.Context())
				if r.want("Status", err, tape.ErrInUse); time.Since(begun) != 0 {
					t.Errorf("Status took %v", time.Since(begun))
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				r.want("Load with a deadline", r.Load(ctx), tape.ErrInUse)
				if took := time.Since(begun); took > 2*time.Second {
					t.Errorf("Load took %v although its context had ended", took)
				}
			})
		})
	}
}

// What the other program does with the tape is seen before the next attempt.
func TestAnotherProgramChangesTheTape(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		during := func(r *rig, change func()) {
			r.ltfs.called()
			r.ltfs.on(func(what string) error {
				if what == "leftover" {
					return nil
				}
				change()
				return tape.ErrInUse
			})
		}
		r := newRig(t)
		during(r, func() { r.tape.blocks[0] = []any{[]byte("holiday.tar")} })
		r.want("Format", r.Format(t.Context(), options), tape.ErrNotBlank)
		r.wantCalls("format")

		// A tape that cannot be read any more is not blank either.
		r = newRig(t)
		during(r, func() { r.tape.blocks[0] = []any{unreadable} })
		r.want("Format", r.Format(t.Context(), options), tape.ErrNotBlank)
		r.wantCalls("format")

		r = newRig(t)
		other := newCartridge("OTHER")
		other.format("Family archive", "T00010")
		during(r, func() { r.scsi.insert(other) })
		r.want("Erase", r.Erase(t.Context(), r.tape.serial), tape.ErrWrongTape)
		r.wantCalls("wipe")

		r = newRig(t)
		r.must(r.Format(t.Context(), options))
		during(r, func() { r.scsi.set(func() { r.scsi.reel = newCartridge("OTHER") }) })
		_, err := r.Mount(t.Context(), tape.ReadWrite)
		r.want("Mount", err, tape.ErrNoVolume)
		r.wantCalls("mount")
	})
}

// A job never gets into the look at an inserted tape: the programs of LTFS begin when the Drive
// has closed the device. The registry gives the drive to a job while the look still goes on,
// because a command cannot be cancelled. fakeLTFS fails if the device is open.
func TestJobDuringTheLookAtATape(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		reading, looks := make(chan struct{}), 0
		r.scsi.onCommand = func(cdb []byte) {
			if cdb[0] == 0x08 { // READ
				if looks++; looks == 1 {
					close(reading)
					time.Sleep(time.Minute)
				}
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		asked := make(chan error)
		go func() {
			_, err := r.Status(ctx)
			asked <- err
		}()
		<-reading
		cancel()
		r.want("Status", <-asked, context.Canceled)
		begun := time.Now()
		r.must(r.Format(t.Context(), options))
		if took := time.Since(begun); took < time.Minute {
			t.Errorf("the format began %v after the look", took)
		}
		r.wantCalls("format")
	})
}

// TestEraseThatWasCutOff ends mkltfs, and somebody changes the tape before the next try.
func TestEraseThatWasCutOff(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.ltfs.called()
	r.ltfs.on(func(string) error {
		r.tape.set(func() { r.tape.blocks[0] = []any{unreadable} })
		return fmt.Errorf("killed: %w", tape.ErrProgramEnded)
	})
	r.want("Erase", r.Erase(t.Context(), r.tape.serial), tape.ErrProgramEnded)
	r.ltfs.on(nil)
	if got := r.loadedTape(); got.Content == tape.ContentVolume || got.Content == tape.ContentBlank {
		t.Errorf("the tape is %+v", got)
	}
	r.wantCalls("wipe")
	other := newCartridge("OTHER")
	other.format("Family archive", "T00010")
	r.scsi.set(func() { r.scsi.reel = other })
	r.want("Erase with another tape", r.Erase(t.Context(), r.tape.serial), tape.ErrWrongTape)
	r.wantCalls()
}

func TestLabelOfTheChip(t *testing.T) {
	r := newRig(t)
	// The chip refuses the label. The volume is good anyway.
	r.scsi.refuse[0x8D] = unsupported
	r.must(r.Format(t.Context(), options))
	delete(r.scsi.refuse, 0x8D)

	for _, tt := range []struct{ text, want string }{
		{"PS5 Vol. 3", "PS5 Vol. 3"},
		{" two\nlines ", "two lines"},
		{"", "two lines"}, // nothing to write
		{strings.Repeat("a", 159) + " b", strings.Repeat("a", 159)},
	} {
		v, err := r.Mount(t.Context(), tape.ReadWrite)
		r.must(err)
		r.must(v.SetLabel(tt.text))
		r.must(v.Unmount())
		if got := r.loadedTape().Label; got != tt.want {
			t.Errorf("SetLabel(%q) made %q", tt.text, got)
		}
	}
}

func TestWriteChip(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.want("another cartridge", r.WriteChip(t.Context(), "other", "text"), tape.ErrWrongTape)
	r.tape.tab = true
	r.must(r.WriteChip(t.Context(), r.tape.serial, "replaced by T012"))
	if got := r.loadedTape().Label; got != "replaced by T012" {
		t.Errorf("the chip says %q", got)
	}
	r.scsi.refuse[0x8D] = sense{key: 7, code: 0x2700}
	r.want("a drive that refuses it", r.WriteChip(t.Context(), r.tape.serial, "text"), tape.ErrWriteProtected)
	r.scsi.refuse[0x8D] = unsupported
	if err := r.WriteChip(t.Context(), r.tape.serial, "text"); err == nil {
		t.Error("a drive that cannot write the chip gave no error")
	}
}

// TestLostWrites has a drive that says after the unmount that data did not reach the
// tape.
func TestLostWrites(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	r.must(err)
	r.ltfs.on(func(what string) error {
		if what == "end" {
			r.scsi.set(func() { r.scsi.news = append(r.scsi.news, lostWrite) })
		}
		return nil
	})
	r.want("Unmount", v.Unmount(), tape.ErrMedia)

	// The same news before anything was written is old.
	r.ltfs.on(nil)
	r.scsi.set(func() { r.scsi.news = append(r.scsi.news, lostWrite) })
	if got := r.loadedTape(); got.Content != tape.ContentVolume {
		t.Errorf("%+v", got)
	}
}

func TestDriveRepair(t *testing.T) {
	dirty := func(t *testing.T) *rig {
		r := newRig(t)
		r.must(r.Format(t.Context(), options))
		r.tape.mu.Lock()
		r.tape.write() // after the last index
		r.tape.mu.Unlock()
		r.known = nil
		r.ltfs.called()
		return r
	}

	r := dirty(t)
	_, err := r.Mount(t.Context(), tape.ReadOnly)
	r.want("ReadOnly", err, tape.ErrNeedsRepair)
	r.wantCalls() // LTFS itself could have written to the tape
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	r.must(err)
	r.wantCalls("mount", "repair", "mount")
	if r.ltfs.last.Sync != SyncManually || r.ltfs.last.ReadOnly {
		t.Errorf("mounted with %+v", r.ltfs.last)
	}
	r.must(v.Unmount())

	// A tape that nobody can write needs no such care.
	r = dirty(t)
	r.tape.tab = true
	_, err = r.Mount(t.Context(), tape.ReadOnly)
	r.want("ReadOnly with the tab", err, tape.ErrNeedsRepair) // from LTFS
	r.wantCalls("mount")

	// No second attempt.
	r = dirty(t)
	r.ltfs.on(func(what string) error {
		if what == "mount" {
			return tape.ErrNeedsRepair
		}
		return nil
	})
	_, err = r.Mount(t.Context(), tape.ReadWrite)
	r.want("Mount", err, tape.ErrNeedsRepair)
	r.wantCalls("mount", "repair", "mount")
}

// without returns a rig with a volume that was unmounted properly and has lost its end of data on a partition.
func without(t *testing.T, partition int) *rig {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.tape.set(func() { r.tape.noEnd[partition] = true })
	r.scsi.insert(r.tape)
	r.ltfs.called()
	return r
}

const noEndInLog = "as after a power cut during a write"

// Only an erasure may start a program of LTFS for a tape without an end of data.
func TestNoEndOfData(t *testing.T) {
	for partition, name := range []string{"index partition", "data partition"} {
		for _, tab := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, write-protected %t", name, tab), func(t *testing.T) {
				r := without(t, partition)
				r.tape.tab = tab
				r.scsi.onCommand = func(cdb []byte) { r.scsi.stayAtLabel(t, cdb) }
				r.ltfs.on(func(what string) error {
					t.Errorf("LTFS was started for %q", what)
					return nil
				})
				if got := r.loadedTape(); got.End != tape.EndMissing || got.Content != tape.ContentVolume || got.Volume.Name != options.Name {
					t.Errorf("the tape is %+v", got)
				}
				for _, dirty := range []bool{false, true} {
					if dirty { // as after a write
						r.tape.set(r.tape.write)
						r.scsi.insert(r.tape)
					}
					v, err := r.Mount(t.Context(), tape.ReadOnly)
					if partition == 0 && dirty { // otherwise the chip proves that the index of the data partition is as new
						r.want("Mount for reading", err, tape.ErrMedia)
						for _, part := range []string{"the tape has no end of data, and no index that can be trusted", "the tape was written after the last note in the chip"} {
							if err == nil || !strings.Contains(err.Error(), part) {
								t.Errorf("the error does not say %q: %v", part, err)
							}
						}
					} else {
						r.must(err)
						r.must(v.Unmount())
					}
					_, writing := r.Mount(t.Context(), tape.ReadWrite)
					for what, err := range map[string]error{
						"Mount for writing": writing,
						"Format":            r.Format(t.Context(), options),
						"WriteChip":         r.WriteChip(t.Context(), r.tape.serial, "wrong"),
					} {
						r.want(what, err, tape.ErrNoEnd)
						if errors.Is(err, tape.ErrNeedsRepair) {
							t.Errorf("%s asks for a repair: %v", what, err)
						}
					}
					r.want("WriteChip of another cartridge", r.WriteChip(t.Context(), "other", "wrong"), tape.ErrWrongTape)
				}
				if got := r.loadedTape(); got.End != tape.EndMissing || got.Label != options.Name {
					t.Errorf("the tape is %+v afterwards", got)
				}
				if n := r.lines.count(noEndInLog); n != 2 { // it was inserted twice
					t.Errorf("the log says %d times that the end is missing, want once for each load", n)
				}

				r.tape.tab = false
				r.scsi.onCommand = nil
				r.ltfs.on(nil)
				r.ltfs.called()
				r.want("Erase another cartridge", r.Erase(t.Context(), "other"), tape.ErrWrongTape)
				r.wantCalls()
				r.must(r.Erase(t.Context(), r.tape.serial))
				r.wantCalls("wipe")
				if got := r.loadedTape(); got.End != tape.EndMarked || got.Content != tape.ContentBlank {
					t.Errorf("the tape is %+v after Erase", got)
				}
				r.must(r.Format(t.Context(), options))
			})
		}
	}
}

// LTFS can know better than the drive has told. It is not asked for a repair then either.
func TestLTFSFindsNoEnd(t *testing.T) {
	for _, tt := range []struct {
		name   string
		silent bool // the drive does not have the log page
		end    tape.End
	}{
		{"the drive has called it marked", false, tape.EndMarked},
		{"the drive cannot tell", true, tape.EndUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			if tt.silent {
				r.scsi.unknown = 0x17
			}
			r.must(r.Format(t.Context(), options))
			r.ltfs.called()
			r.ltfs.on(func(what string) error {
				if what == "mount" {
					return &Error{Program: "ltfs", Err: tape.ErrNoEnd}
				}
				return nil
			})
			for load := range 2 { // what LTFS has found counts for one load of the tape
				if got := r.loadedTape().End; got != tt.end {
					t.Errorf("the end is %s before the mount, want %s", got, tt.end)
				}
				_, err := r.Mount(t.Context(), tape.ReadWrite)
				r.want("the first Mount", err, tape.ErrNoEnd)
				r.wantCalls("mount")
				if got := r.loadedTape().End; got != tape.EndMissing {
					t.Errorf("the end is %s after the mount, want it missing", got)
				}
				_, err = r.Mount(t.Context(), tape.ReadWrite)
				r.want("Mount for writing", err, tape.ErrNoEnd)
				r.want("Format", r.Format(t.Context(), options), tape.ErrNoEnd)
				r.want("WriteChip", r.WriteChip(t.Context(), r.tape.serial, "wrong"), tape.ErrNoEnd)
				v, err := r.Mount(t.Context(), tape.ReadOnly)
				r.must(err)
				r.must(v.Unmount())
				if got := r.loadedTape().End; got != tape.EndMissing {
					t.Errorf("the end is %s after reading, want it missing", got)
				}
				r.wantCalls()
				if disagree, missing := r.lines.count("LTFS and the drive disagree"), r.lines.count(noEndInLog); disagree != load+1 || missing != load+1 {
					t.Errorf("the log says %d times that they disagree and %d times that the end is missing, want %d of each", disagree, missing, load+1)
				}
				if load == 0 {
					r.scsi.insert(r.tape)
				}
			}

			r.want("Erase another cartridge", r.Erase(t.Context(), "other"), tape.ErrWrongTape)
			if got := r.loadedTape().End; got != tape.EndMissing {
				t.Errorf("the end is %s after an erasure that was refused, want it missing", got)
			}
			r.must(r.Erase(t.Context(), r.tape.serial))
			if got := r.loadedTape(); got.End != tt.end || got.Content != tape.ContentBlank {
				t.Errorf("the tape is %+v after Erase", got)
			}
			r.ltfs.on(nil)
			r.must(r.Format(t.Context(), options))
			r.must(r.mountTape(tape.ReadWrite).Unmount())
		})
	}
}

// The drive is asked for the end once for each tape, after the labels were read, and never while LTFS
// has the tape.
func TestWhenTheEndIsAsked(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	asked, moved := 0, false
	r.scsi.onCommand = func(cdb []byte) {
		switch {
		case cdb[0] == 0x92:
			moved = true
		case cdb[0] == 0x4D && cdb[2]&0x3F == 0x17:
			if asked++; !moved {
				t.Error("the drive was asked before the tape has moved")
			}
		}
	}
	r.scsi.insert(r.tape)
	r.ltfs.on(func(what string) error {
		if what == "mount" && asked != 1 {
			t.Errorf("LTFS was started after %d questions for the end", asked)
		}
		return nil
	})
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	r.must(err)
	r.status()
	r.must(v.Unmount())
	r.status()
	if asked != 1 {
		t.Errorf("the drive was asked %d times", asked)
	}
}

// What the drive answers when it does not know how much is on a tape must not make a new tape unusable.
func TestBlankTapeOfUnknownCapacity(t *testing.T) {
	r := newRig(t)
	r.tape.noEnd[0] = true
	if got := r.loadedTape(); got.End != tape.EndUnknown || got.Content != tape.ContentBlank {
		t.Errorf("the tape is %+v", got)
	}
	// If it still says so about the new volume, LTFS would not mount that.
	r.want("Format", r.Format(t.Context(), options), tape.ErrNoEnd)
	r.wantCalls("format")
	r.must(r.Erase(t.Context(), r.tape.serial))
	r.must(r.Format(t.Context(), options))

	// A tape that leaves a doubt keeps the answer.
	r = without(t, 1)
	r.tape.blocks[0][2] = unreadable
	if got := r.loadedTape(); got.End != tape.EndMissing || got.Content != tape.ContentUnknown {
		t.Errorf("the tape is %+v", got)
	}
}

// TestEndThatCannotBeAsked has errors of the command.
func TestEndThatCannotBeAsked(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.scsi.refuse[0x4D] = unsupported
	r.scsi.insert(r.tape)
	if got := r.loadedTape().End; got != tape.EndUnknown {
		t.Errorf("the end is %s", got)
	}
	delete(r.scsi.refuse, 0x4D)
	r.scsi.insert(r.tape)
	r.scsi.onCommand = func(cdb []byte) {
		if cdb[0] == 0x4D && cdb[2]&0x3F == 0x17 {
			r.scsi.set(func() { r.scsi.gone = true })
		}
	}
	_, err := r.Status(t.Context())
	r.want("Status of a drive that vanishes", err, tape.ErrDriveGone)
}

// TestUnmountedProperly compares the decision with the one of ltfs_mount.
func TestUnmountedProperly(t *testing.T) {
	const uuid = "83850c7f-3fc3-4e41-9977-049beee964d4"
	attributes := func(change, vouched uint32, generation uint64, uuid string) scsi.Attributes {
		c := &cartridge{uuid: uuid, changes: vouched, chip: [2]map[uint16][]byte{{}, {}}}
		c.vouch(0, generation)
		return scsi.Attributes{
			{ID: scsi.AttrVolumeChange, Value: []byte{byte(change >> 24), byte(change >> 16), byte(change >> 8), byte(change)}},
			{ID: scsi.AttrCoherency, Value: c.chip[0][0x080C][5:]},
		}
	}
	good := attributes(9, 9, 4, uuid)
	for _, tt := range []struct {
		name          string
		first, second scsi.Attributes
		index         int
		want          bool
	}{
		{"unmounted", good, good, 0, true},
		{"written after the last index", attributes(10, 9, 4, uuid), attributes(10, 9, 4, uuid), 0, false},
		{"one partition is older", good, attributes(9, 8, 4, uuid), 0, false},
		{"the index partition has an older index", good, attributes(9, 9, 5, uuid), 0, false},
		{"the index partition has a newer index", good, attributes(9, 9, 3, uuid), 0, true},
		{"the index partition is the second", good, attributes(9, 9, 5, uuid), 1, true},
		{"another volume", good, attributes(9, 9, 4, strings.Replace(uuid, "8", "9", 1)), 0, false},
		{"nothing in the chip", nil, nil, 0, false},
		{"no note for the second partition", good, nil, 0, false},
		{"a drive that does not count", attributes(0, 0, 4, uuid), attributes(0, 0, 4, uuid), 0, false},
		{"a drive that has lost count", attributes(1<<32-1, 1<<32-1, 4, uuid), attributes(1<<32-1, 1<<32-1, 4, uuid), 0, false},
	} {
		if got := unmounted(uuid, tt.first, tt.second, tt.index); got != tt.want {
			t.Errorf("%s: %t", tt.name, got)
		}
	}
}

func TestMountChecksTheVolume(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.ltfs.on(func(what string) error {
		if what == "mount" {
			r.tape.mu.Lock()
			defer r.tape.mu.Unlock()
			r.tape.uuid = "11111111-3fc3-4e41-9977-049beee964d4"
		}
		return nil
	})
	_, err := r.Mount(t.Context(), tape.ReadWrite)
	r.want("Mount", err, tape.ErrWrongTape)
	r.wantCalls("format", "mount", "unmount")
	if r.scsi.busy {
		t.Error("the tape is still mounted")
	}
}

// TestMountThatWasCutOff ends LTFS after it has written to a tape that was unmounted properly. The next
// look must read the tape again, or a mount for reading would count on what was before.
func TestMountThatWasCutOff(t *testing.T) {
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	r.status()
	r.ltfs.on(func(what string) error {
		r.tape.set(r.tape.write)
		return fmt.Errorf("killed: %w", tape.ErrDriveGone)
	})
	_, err := r.Mount(t.Context(), tape.ReadWrite)
	r.want("Mount", err, tape.ErrDriveGone)
	r.ltfs.on(nil)
	_, err = r.Mount(t.Context(), tape.ReadOnly)
	r.want("Mount for reading", err, tape.ErrNeedsRepair)
	r.wantCalls("format", "mount") // LTFS would write to the tape, so it must not even start
}

// TestNoCommandsWhileMounted is the rule that nothing may disturb LTFS. The registry asks
// for the status after every mount.
func TestNoCommandsWhileMounted(t *testing.T) {
	r := newRig(t)
	during := func(what string) func() {
		return func() {
			before := r.scsi.opened
			if st, err := r.Status(t.Context()); err != nil || st.State != tape.StateLoaded {
				t.Errorf("Status while %s = %+v, %v", what, st, err)
			}
			if r.scsi.opened != before {
				t.Errorf("Status opened the device while %s", what)
			}
			r.want("Eject while "+what, r.Eject(), tape.ErrBusy)
			r.want("Load while "+what, r.Load(t.Context()), tape.ErrBusy)
		}
	}
	r.ltfs.within = during("formatting")
	r.must(r.Format(t.Context(), options))
	r.ltfs.on(func(what string) error {
		if what == "mount" || what == "unmount" {
			during(what)()
		}
		return nil
	})
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	r.must(err)
	during("mounted")()
	st := r.status()
	st.Tape.Label = "changed" // the caller may do that
	if r.status().Tape.Label == "changed" {
		t.Error("Status returns its own memory")
	}
	r.must(v.Unmount())
	if st := r.status(); st.State != tape.StateLoaded || r.scsi.open != 0 {
		t.Errorf("after Unmount: %+v, %d open", st, r.scsi.open)
	}
}

// TestStatusThatWaited has a Status that began before Mount and gets its turn after it.
func TestStatusThatWaited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.must(r.Format(t.Context(), options))
		r.must(r.take(t.Context())) // another look at the drive
		answered := make(chan error, 1)
		go func() {
			_, err := r.Status(t.Context())
			answered <- err
		}()
		synctest.Wait()
		r.mu.Lock()
		r.user = "mounting"
		r.mu.Unlock()
		before := r.scsi.opened
		r.release()
		if err := <-answered; err != nil || r.scsi.opened != before {
			t.Errorf("Status = %v and opened the device %d times", err, r.scsi.opened-before)
		}
	})
}

// TestStatusGivesTheDriveBack holds up a Status while it gives the drive back. An answer before
// that would let the finder take the drive for one in use.
func TestStatusGivesTheDriveBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		open := r.open
		r.open = func(writable bool) (*scsi.Device, error) {
			r.hands <- struct{}{} // there is no room for those of Status now
			return open(writable)
		}
		answered := make(chan error, 1)
		go func() {
			_, err := r.Status(t.Context())
			answered <- err
		}()
		synctest.Wait()
		if len(answered) != 0 {
			t.Error("Status has answered before it gave the drive back")
		}
		<-r.hands
		r.must(<-answered)
		if !r.retire() {
			t.Error("the drive counts as in use after Status")
		}
	})
}

func TestStates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		next := func() { time.Sleep(2 * time.Second) } // until the registry asks again
		state := func(s sense, want tape.State) {
			t.Helper()
			next()
			r.scsi.set(func() { r.scsi.state = s })
			if st := r.status(); st.State != want || (st.Tape != nil) != (want == tape.StateLoaded) {
				t.Errorf("%+v: %+v, want %s", s, st, want)
			}
		}
		state(sense{}, tape.StateLoaded)
		state(loading, tape.StateMoving)
		state(starting, tape.StateMoving)
		state(sense{key: 2, code: 0x0400}, tape.StateMoving)
		state(notLoaded, tape.StateNoTape)
		state(noTape, tape.StateNoTape)

		// A cleaning cartridge, and the drive that asks for one.
		r.scsi.set(func() { r.scsi.alerts = []int{6, 20} })
		state(sense{}, tape.StateLoaded)
		if st := r.status(); !st.NeedsCleaning() || len(st.Alerts) != 2 || *st.PowerOnHours != 100 || *st.Loads != 7 {
			t.Errorf("%+v", st)
		}
		state(noTape, tape.StateNoTape)
		r.scsi.set(func() { r.scsi.alerts = nil }) // the drive forgets them at once
		r.scsi.insert(newCartridge("NEXT"))
		if st := r.status(); !slices.Equal(st.Alerts, []tape.Alert{20}) {
			t.Errorf("with the next tape: alerts %v, want only the request for cleaning", st.Alerts)
		}
		state(cleaning, tape.StateCleaning)
		if st := r.status(); !st.NeedsCleaning() {
			t.Error("the request is gone before the end of the cleaning")
		}
		r.scsi.set(func() { r.scsi.reel = nil })
		state(sense{}, tape.StateNoTape)
		if st := r.status(); st.NeedsCleaning() {
			t.Errorf("after the cleaning: %+v", st)
		}

		// A drive in trouble.
		r.scsi.set(func() { r.scsi.state = sense{key: 4, code: 0x4400} })
		if _, err := r.Status(t.Context()); err == nil || errors.Is(err, tape.ErrDriveGone) || errors.Is(err, tape.ErrBusy) {
			t.Errorf("a hardware error: %v", err)
		}
		r.scsi.set(func() { r.scsi.busy = true })
		_, err := r.Status(t.Context())
		r.want("another program has the device", err, tape.ErrBusy)
		r.scsi.set(func() { r.scsi.busy, r.scsi.gone = false, true })
		_, err = r.Status(t.Context())
		r.want("switched off", err, tape.ErrDriveGone)
		r.want("Format", r.Format(t.Context(), options), tape.ErrDriveGone)
		r.scsi.set(func() {
			r.scsi.gone, r.scsi.state = false, sense{}
			r.scsi.news = []sense{resetNews, mediumChange}
		})
		r.scsi.insert(newCartridge("LAST"))
		if got := r.loadedTape(); got.Cartridge != "LAST" {
			t.Errorf("switched on again: %+v", got)
		}
		// News without an end.
		r.scsi.set(func() {
			r.scsi.onCommand = func([]byte) { r.scsi.set(func() { r.scsi.news = []sense{resetNews} }) }
		})
		if st := r.status(); st.State != tape.StateMoving {
			t.Errorf("a drive that is never at rest: %+v", st)
		}
	})
}

// After a power cut, a drive needs about two minutes to start, and sets TapeAlert flag 50 until
// then. Load waits for it, but not forever, and the flag does not stay, not even without a tape.
func TestDriveThatStarts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		tape   bool
		lasts  time.Duration
		linger time.Duration // how long the flag stays after the start
	}{
		{"with a tape", true, 2 * time.Minute, 0},
		{"with a tape, and the flag goes later", true, 2 * time.Minute, 10 * time.Second},
		{"without a tape", false, 2 * time.Minute, 0},
		{"it never ends", true, 24 * time.Hour, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t)
				if !tt.tape {
					r.scsi.insert(nil)
				}
				r.scsi.set(func() { r.scsi.state, r.scsi.alerts = starting, []int{50} })
				ended := time.AfterFunc(tt.lasts, func() { r.scsi.set(func() { r.scsi.state = sense{} }) })
				defer ended.Stop()
				quiet := time.AfterFunc(tt.lasts+tt.linger, func() { r.scsi.set(func() { r.scsi.alerts = nil }) })
				defer quiet.Stop()
				if st := r.status(); st.State != tape.StateMoving || !slices.Equal(st.Alerts, []tape.Alert{tape.AlertLostStatistics}) {
					t.Errorf("while it starts: %+v", st)
				}
				begun := time.Now()
				err := r.Load(t.Context())
				took := time.Since(begun)
				switch {
				case tt.lasts > loadLimit:
					if err == nil || took < loadLimit || took > loadLimit+time.Minute {
						t.Errorf("Load = %v after %v, want an error after %v", err, took, loadLimit)
					}
					return
				case tt.tape:
					r.must(err)
				default:
					r.want("Load", err, tape.ErrNoTape)
				}
				if took < tt.lasts || took > tt.lasts+time.Minute {
					t.Errorf("Load took %v, want about %v", took, tt.lasts)
				}
				time.Sleep(refreshEvery)
				if st := r.status(); len(st.Alerts) != 0 || !st.AlertsKnown {
					t.Errorf("after the start: %+v, want no alerts", st)
				}
			})
		})
	}
}

// Something else moves the tape, such as a program that was killed while it looked at it. The
// drive answers with the sense key NO SENSE then, which is no error by itself.
func TestTapeThatIsStillMoving(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		move := func(lasts time.Duration) {
			r.scsi.set(func() { r.scsi.state = locating })
			time.AfterFunc(lasts, func() { r.scsi.set(func() { r.scsi.state = sense{} }) })
		}
		move(20 * time.Second)
		if st := r.status(); st.State != tape.StateMoving || st.Tape != nil || !st.Calibrating.IsZero() {
			t.Errorf("the state is %+v", st)
		}
		begun := time.Now()
		r.must(r.Format(t.Context(), options))
		if took := time.Since(begun); took < 20*time.Second || took > 25*time.Second {
			t.Errorf("the format took %v", took)
		}
		r.wantCalls("format")
		move(20 * time.Second)
		r.must(r.Eject())

		// It never ends. That is no blank tape and no drive that is gone.
		r = newRig(t)
		move(24 * time.Hour)
		begun = time.Now()
		r.want("Format", r.Format(t.Context(), options), tape.ErrBusy)
		r.want("Eject", r.Eject(), tape.ErrBusy)
		if took := time.Since(begun); took < 2*settleLimit || took > 3*settleLimit {
			t.Errorf("both took %v", took)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		r.want("Format with a deadline", r.Format(ctx, options), context.DeadlineExceeded)
		r.wantCalls()
	})
}

// A LOCATE that the drive has not carried out leaves the tape where it is. If that is behind the
// data, the drive finds nothing there, and that must not make a full tape blank.
func TestLocateThatDidNotHappen(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.tape.blocks[0] = []any{[]byte("holiday.tar")}
		r.scsi.set(func() {
			r.scsi.refuse[0x92] = locating
			r.scsi.position = 1000
		})
		if st := r.status(); st.State != tape.StateMoving || st.Tape != nil {
			t.Errorf("the state is %+v with %+v", st, st.Tape)
		}
		r.want("Format", r.Format(t.Context(), options), tape.ErrBusy)
		r.wantCalls()
		r.scsi.set(func() { delete(r.scsi.refuse, 0x92) })
		if got := r.loadedTape().Content; got != tape.ContentOther {
			t.Errorf("the content is %s", got)
		}
		r.want("Format", r.Format(t.Context(), options), tape.ErrNotBlank)
	})
}

// The first look at a tape fails, and the second one does not.
func TestSecondLookAtATape(t *testing.T) {
	t.Parallel()
	aborted := sense{key: 0xB, code: 0x4700}
	for _, tt := range []struct {
		name   string
		data   []any
		first  sense
		fails  int // how many times
		want   tape.Content
		format error
	}{
		{"blank", nil, aborted, 1, tape.ContentBlank, nil},
		{"data", []any{[]byte("holiday.tar")}, aborted, 1, tape.ContentOther, tape.ErrNotBlank},
		{"it fails again", nil, aborted, 2, tape.ContentUnknown, nil},
		{"it always fails", nil, aborted, 1000, tape.ContentUnknown, tape.ErrNotBlank},
		// Something was there, whatever the drive says later.
		{"unreadable once", nil, unreadable, 1, tape.ContentUnknown, tape.ErrNotBlank},
		{"no data where some was expected", nil, sense{key: 8, code: 0x1401}, 1, tape.ContentUnknown, tape.ErrNotBlank},
		{"data that was unreadable once", []any{[]byte("holiday.tar")}, unreadable, 1, tape.ContentOther, tape.ErrNotBlank},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.tape.blocks[0] = tt.data
			reads := 0
			r.scsi.onCommand = func(cdb []byte) {
				if cdb[0] != 0x08 {
					return
				}
				reads++
				r.scsi.set(func() {
					if delete(r.scsi.refuse, 0x08); reads <= tt.fails {
						r.scsi.refuse[0x08] = tt.first
					}
				})
			}
			if got := r.loadedTape().Content; got != tt.want {
				t.Errorf("the tape is %s, want %s", got, tt.want)
			}
			r.want("Format", r.Format(t.Context(), options), tt.format)
			if tt.format == nil {
				r.wantCalls("format")
				return
			}
			r.wantCalls()
			if tt.fails == 1 {
				r.must(r.Erase(t.Context(), r.tape.serial))
				if got := r.loadedTape().Content; got != tape.ContentBlank {
					t.Errorf("after the erasure, the tape is %s", got)
				}
			}
		})
	}
}

// TestUnknownHealth: what the drive does not say is not 0, and not "no alerts".
func TestUnknownHealth(t *testing.T) {
	for page, unknown := range map[byte]func(tape.Status) bool{
		0x14: func(st tape.Status) bool { return st.PowerOnHours == nil && st.Loads == nil },
		0x12: func(st tape.Status) bool { return !st.AlertsKnown },
		0x03: func(st tape.Status) bool { return st.CorrectedReads == nil },
		0x0D: func(st tape.Status) bool { return st.Temperature == nil },
	} {
		synctest.Test(t, func(t *testing.T) {
			r := newRig(t)
			if st := r.status(); unknown(st) {
				t.Errorf("page %02Xh: %+v", page, st)
			}
			r = newRig(t)
			r.scsi.unknown = page
			if st := r.status(); !unknown(st) || st.State != tape.StateLoaded {
				t.Errorf("without page %02Xh: %+v", page, st)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.scsi.noHours = true
		if st := r.status(); st.PowerOnHours != nil || st.Loads == nil {
			t.Errorf("a page without the hours: %+v", st)
		}
	})
}

// TestCorrectedReads: the drive counts for each tape, and the total goes on.
func TestCorrectedReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		want := func(when string, n int64) {
			t.Helper()
			if st := r.status(); st.CorrectedReads == nil || *st.CorrectedReads != n {
				t.Errorf("%s: %v, want %d", when, st.CorrectedReads, n)
			}
		}
		r.scsi.set(func() { r.scsi.corrected = 40 })
		want("what nobody has watched", 0)
		r.scsi.set(func() { r.scsi.corrected = 45 })
		time.Sleep(refreshEvery)
		want("on the same tape", 5)
		r.scsi.set(func() { r.scsi.corrected = 47 })
		if err := r.Eject(); err != nil {
			t.Fatal(err)
		}
		want("read right before the tape comes out", 7)
		r.scsi.insert(newCartridge("NEXT"))
		r.scsi.set(func() { r.scsi.corrected = 50 })
		want("on a tape with more errors than the last one", 57)
		r.scsi.insert(newCartridge("LAST")) // by hand, so nobody saw the end
		r.scsi.set(func() { r.scsi.corrected = 3 })
		want("on a tape with fewer", 60)
	})
}

// TestCleaned is about the date of a cleaning. The drive knows better than anybody whether
// a cartridge has cleaned it.
func TestCleaned(t *testing.T) {
	for name, tt := range map[string]struct {
		before func(*emulator)
		after  func(*emulator) // what the drive says when the cartridge is out
		clean  bool            // and the request is gone
	}{
		"counted":                       {nil, func(e *emulator) { e.cleanings++; e.alerts = nil }, true},
		"used up":                       {nil, func(e *emulator) { e.alerts = []int{20, 22} }, false},
		"a drive that does not count":   {func(e *emulator) { e.unknown = 0x14 }, func(e *emulator) { e.alerts = nil }, true},
		"used up, and it doesn't count": {func(e *emulator) { e.unknown = 0x14 }, func(e *emulator) { e.alerts = []int{20, 22} }, false},
		"wrong cartridge, not counted":  {func(e *emulator) { e.unknown = 0x14 }, func(e *emulator) { e.alerts = []int{20, 23} }, false},
	} {
		// The drive says that it is cleaning, or only the chip in the cartridge does.
		for _, chip := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, chip %v", name, chip), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := newRig(t)
					r.scsi.set(func() {
						r.scsi.alerts = []int{20}
						if tt.before != nil {
							tt.before(r.scsi)
						}
					})
					r.loadedTape()
					r.scsi.set(func() {
						if r.scsi.reel = newCartridge("CLEANER"); chip {
							r.scsi.news = append(r.scsi.news, mediumChange)
							r.scsi.override[0x0408] = memoryValue(0x0408, 0x80, []byte{0x01})
						} else {
							r.scsi.state = cleaning
						}
					})
					for range 3 {
						time.Sleep(pollEvery)
						if st := r.status(); st.State != tape.StateCleaning || !st.NeedsCleaning() || !st.CleanedAt.IsZero() {
							t.Fatalf("during the cleaning: %+v", st)
						}
					}
					r.scsi.set(func() { r.scsi.state = loading }) // the cartridge comes out
					if st := r.status(); st.State != tape.StateMoving || !st.CleanedAt.IsZero() {
						t.Errorf("before the end: %+v", st)
					}
					r.scsi.set(func() {
						r.scsi.state, r.scsi.reel = sense{}, nil
						delete(r.scsi.override, 0x0408)
						tt.after(r.scsi)
					})
					st := r.status()
					if st.CleanedAt.Equal(time.Now()) != tt.clean || st.CleanedAt.IsZero() == tt.clean || st.NeedsCleaning() == tt.clean {
						t.Errorf("after the cleaning: %+v", st)
					}
				})
			})
		}
	}

	// A cleaning while another program had the drive.
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.scsi.alerts = []int{21}
		r.status()
		r.scsi.set(func() { r.scsi.cleanings++; r.scsi.alerts = nil })
		time.Sleep(refreshEvery)
		if st := r.status(); st.CleanedAt.IsZero() || st.NeedsCleaning() {
			t.Errorf("%+v", st)
		}
		// A cartridge that does not work, and then a good one: its flag goes, too.
		for _, count := range []uint32{0, 1} {
			r.scsi.set(func() { r.scsi.state, r.scsi.alerts = cleaning, nil })
			r.status()
			r.scsi.set(func() {
				r.scsi.state, r.scsi.reel = sense{}, nil
				r.scsi.cleanings += count
				if count == 0 {
					r.scsi.alerts = []int{22}
				}
			})
			if st := r.status(); slices.Contains(st.Alerts, tape.AlertCleaningExpired) != (count == 0) {
				t.Errorf("after %d cleanings: alerts %v", count, st.Alerts)
			}
		}
	})
}

// TestSilentChange is for a tape whose change was reported to another program.
func TestSilentChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.loadedTape()
		other := newCartridge("OTHER")
		other.format("Family archive", "T00010")
		r.scsi.set(func() { r.scsi.reel = other })
		time.Sleep(refreshEvery)
		if got := r.loadedTape(); got.Cartridge != "OTHER" || got.Volume.Name != "Family archive" {
			t.Errorf("%+v", got)
		}
	})
}

// TestQuietPolls keeps the question small that the registry asks all the time.
func TestQuietPolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.loadedTape()
		commands := 0
		r.scsi.set(func() { r.scsi.onCommand = func([]byte) { commands++ } })
		for range 10 {
			time.Sleep(2 * time.Second)
			r.loadedTape()
		}
		if commands != 10 {
			t.Errorf("%d commands for 10 polls", commands)
		}
	})
}

func TestStatusCanBeCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.scsi.onCommand = func(cdb []byte) {
			if cdb[0] == 0x92 {
				time.Sleep(time.Minute) // the tape moves
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := r.Status(ctx)
		r.want("Status", err, context.DeadlineExceeded)
		// The next one waits for the command.
		if got := r.loadedTape(); got.Content != tape.ContentBlank {
			t.Errorf("%+v", got)
		}
	})
}

func TestDriveLeftover(t *testing.T) {
	r := newRig(t)
	busy := true
	r.ltfs.on(func(what string) error {
		if what == "leftover" && busy {
			return tape.ErrBusy
		}
		return nil
	})
	// Somebody still uses files on the tape of the earlier tapeshelf.
	for range 2 {
		_, err := r.Status(t.Context())
		r.want("Status", err, tape.ErrBusy)
		r.want("Format", r.Format(t.Context(), options), tape.ErrBusy)
	}
	if r.scsi.opened != 0 {
		t.Error("the device was opened before the old LTFS had ended")
	}
	busy = false
	r.loadedTape()
	r.loadedTape()
	if calls := r.ltfs.called(); !slices.Equal(calls, []string{"leftover", "leftover", "leftover", "leftover", "leftover"}) {
		t.Errorf("calls: %q, want none after the first success", calls)
	}

	r = newRig(t)
	r.ltfs.on(func(string) error { return ErrIndexNotWritten })
	r.loadedTape() // the old LTFS is gone, so the drive is free
	r.loadedTape()
	if calls := r.ltfs.called(); len(calls) != 1 {
		t.Errorf("calls: %q", calls)
	}
}

func TestLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.scsi.set(func() { r.scsi.state = loading })
		go func() {
			time.Sleep(time.Minute)
			r.scsi.set(func() { r.scsi.state = sense{} })
		}()
		r.must(r.Load(t.Context()))

		// A drive that accepts the command and needs a moment to find the tape.
		r.scsi.set(func() {
			r.scsi.state = noTape
			r.scsi.refuse[0x1B] = sense{}
		})
		go func() {
			time.Sleep(5 * time.Second)
			r.scsi.set(func() { r.scsi.state = sense{} })
		}()
		r.must(r.Load(t.Context()))
		r.scsi.set(func() { r.scsi.state = noTape }) // it found none
		begun := time.Now()
		r.want("Load", r.Load(t.Context()), tape.ErrNoTape)
		if took := time.Since(begun); took > time.Minute {
			t.Errorf("that took %v", took)
		}

		// The drive does not pull the cleaning cartridge in again.
		r.scsi.set(func() { r.scsi.state = cleaning; delete(r.scsi.refuse, 0x1B) })
		go func() {
			time.Sleep(3 * time.Minute)
			r.scsi.set(func() { r.scsi.state = noTape })
		}()
		r.want("Load", r.Load(t.Context()), tape.ErrNoTape)

		r.scsi.set(func() { r.scsi.state = loading })
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		r.want("Load", r.Load(ctx), context.DeadlineExceeded)
		begun = time.Now()
		if err := r.Load(t.Context()); err == nil || time.Since(begun) > loadLimit+time.Minute {
			t.Errorf("a tape that never becomes ready: %v after %v", err, time.Since(begun))
		}
		r.scsi.insert(nil)
		r.want("Load", r.Load(t.Context()), tape.ErrNoTape)
	})
}

func TestEject(t *testing.T) {
	r := newRig(t)
	var commands []byte
	r.scsi.onCommand = func(cdb []byte) { commands = append(commands, cdb[0]) }
	r.must(r.Eject())
	if i := bytes.IndexByte(commands, 0x1E); i < 0 || bytes.IndexByte(commands, 0x1B) < i {
		t.Errorf("commands % X, want the button unlocked before the tape is ejected", commands)
	}
	r.scsi.set(func() { r.scsi.state = loading })
	r.want("Eject while a tape is loaded", r.Eject(), tape.ErrBusy)
	r.scsi.set(func() { r.scsi.state = cleaning })
	r.want("Eject while the drive is cleaned", r.Eject(), tape.ErrBusy)

	r = newRig(t)
	r.scsi.refuse[0x1B] = sense{key: 4, code: 0x5300}
	if err := r.Eject(); err == nil {
		t.Error("a drive that does not eject the tape")
	}
}

// Whoever knows that the end is missing gets the files of a tape that was not unmounted properly, whatever the
// drive says about it. LTFS, which would want a repair, is not asked.
func TestReadNoEnd(t *testing.T) {
	for _, silent := range []bool{false, true} {
		r := newRig(t)
		if silent {
			r.scsi.unknown = 0x17
		}
		r.must(r.Format(t.Context(), options))
		r.tape.set(r.tape.write) // after the last index
		r.scsi.insert(r.tape)
		r.ltfs.called()
		_, err := r.Mount(t.Context(), tape.ReadOnly)
		r.want("Mount without knowing it", err, tape.ErrNeedsRepair)
		if got := r.loadedTape().End; got == tape.EndMissing {
			t.Error("the end is missing before anybody has said so")
		}
		for range 2 {
			v, err := r.Mount(t.Context(), tape.ReadNoEnd)
			r.must(err)
			r.wantPaths(v)
			r.want("SetLabel", v.SetLabel("new"), tape.ErrReadOnly)
			r.must(v.Unmount())
		}
		if got := r.loadedTape().End; got != tape.EndMissing {
			t.Errorf("the end is %s afterwards, want it missing", got)
		}
		_, err = r.Mount(t.Context(), tape.ReadWrite)
		r.want("Mount for writing", err, tape.ErrNoEnd)
		r.want("Format", r.Format(t.Context(), options), tape.ErrNoEnd)
		r.wantCalls()
	}
	r := newRig(t)
	_, err := r.Mount(t.Context(), tape.ReadNoEnd)
	r.want("Mount of a blank tape", err, tape.ErrNoVolume)
	if got := r.loadedTape().End; got == tape.EndMissing {
		t.Error("the end of a blank tape is missing")
	}
}
