//go:build hw

package ltfs

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/tapetest"
)

// TestRealDrive runs the conformance suite of package tapetest with the real programs of
// LTFS.
//
// With TAPESHELF_HW_BACKEND=file, as in the image tier, each "tape" is a directory that
// the programs write, and an emulated drive reads the same files for the SCSI commands.
//
// Otherwise it erases the tape in a real drive many times, and leaves it blank. A person
// has to name both:
//
//	TAPESHELF_HW_DEVICE     the SCSI generic device, such as /dev/sg1
//	TAPESHELF_HW_CARTRIDGE  the serial number in the chip of the cartridge, as
//	                        "tapeshelf lab probe" shows it. The test refuses any other.
//	TAPESHELF_HW_FILL       set it to write the whole tape once, which takes hours on a
//	                        real one. The vtl tier does, because its tapes are small.
func TestRealDrive(t *testing.T) {
	if os.Getenv("TAPESHELF_HW_BACKEND") == "file" {
		tapetest.Run(t, func(t *testing.T) tapetest.Bench {
			r := newDirRig(t, 220)
			return tapetest.Bench{Drive: r, CutPower: r.cut, FillTape: true}
		})
		t.Run("layout", testLayout)
		t.Run("past the last index", testPastTheLastIndex)
		t.Run("killed while it writes a file", testKilledInFile)
		t.Run("visitor", testVisitor)
		t.Run("a file without data", testSparse)
		t.Run("asked during an unmount", func(t *testing.T) { testAskedDuringUnmount(t, newDirRig(t, 220).Drive) })
		return
	}

	device, serial := os.Getenv("TAPESHELF_HW_DEVICE"), os.Getenv("TAPESHELF_HW_CARTRIDGE")
	if device == "" || serial == "" {
		t.Fatal("set TAPESHELF_HW_DEVICE to the tape drive, such as /dev/sg1, and TAPESHELF_HW_CARTRIDGE to the serial number in the chip of the tape in it, which this test erases")
	}
	info, err := identifyDevice(device)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", info)
	// One Drive for all of them, as in the server.
	d, err := NewDrive(DriveConfig{Info: info, StateDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(t.Output(), nil))})
	if err != nil {
		t.Fatal(err)
	}
	erase := func() bool {
		err := d.Erase(t.Context(), serial)
		if err != nil {
			t.Error(err)
		}
		return err == nil
	}
	if t.Run("suite", func(t *testing.T) { realSuite(t, d, serial) }) && erase() {
		t.Run("asked about itself while mounted", func(t *testing.T) { testHealthThroughLTFS(t, d) })
		if !erase() {
			return
		}
		t.Run("asked during an unmount", func(t *testing.T) { testAskedDuringUnmount(t, d) })
		// TestRealPrograms would refuse the volume of the last test.
		erase()
	}
}

func realSuite(t *testing.T, d *Drive, serial string) {
	tapetest.Run(t, func(t *testing.T) tapetest.Bench {
		if err := d.Load(t.Context()); err != nil {
			t.Fatal(err)
		}
		st, err := d.Status(t.Context())
		if err != nil || st.Tape == nil || st.Tape.Cartridge != serial {
			t.Fatalf("the tape in the drive is not %s; not touching it: %+v, %v", serial, st.Tape, err)
		}
		if st.Tape.Content != tape.ContentBlank {
			if err := d.Erase(t.Context(), serial); err != nil {
				t.Fatal(err)
			}
		}
		return tapetest.Bench{Drive: d, FillTape: os.Getenv("TAPESHELF_HW_FILL") != "", CutPower: func(t *testing.T) {
			// Nobody can switch off a drive from here. For LTFS it is the same when it
			// dies itself, and what it has sent to the drive stays there.
			killLTFS(d)
		}}
	})
}

// killLTFS ends LTFS without a chance to write anything more.
func killLTFS(d *Drive) {
	d.mu.Lock()
	v, _ := d.volume.(*mountedVolume)
	d.mu.Unlock()
	if v != nil {
		v.s.kill()
		<-v.s.Done()
	}
}

// dirRig is a Drive with the real programs and a tape in a directory.
type dirRig struct {
	*Drive
	dir  string
	scsi *emulator
}

func newDirRig(t *testing.T, megabytes int) *dirRig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tape")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+"\n<filedebug_cartridge_config><emulate_readonly>false</emulate_readonly><capacity_mb>%d</capacity_mb></filedebug_cartridge_config>\n", megabytes)
	if err := os.WriteFile(filepath.Join(dir, "filedebug_tc_conf.xml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEmulator(dirReel{t, dir})
	e.override[0x0401] = memoryValue(0x0401, 0x81, padded("ABC1234567", 32, ' '))
	e.override[0x0408] = memoryValue(0x0408, 0x80, []byte{0})
	c := DriveConfig{Info: tape.DriveInfo{Serial: "HU1", Device: dir, Generation: 5},
		StateDir: filepath.Join(t.TempDir(), "state"), Log: slog.New(slog.NewTextHandler(t.Output(), nil))}
	d, err := newDrive(c, "file")
	if err != nil {
		t.Fatal(err)
	}
	r := &dirRig{Drive: d, dir: dir, scsi: e}
	d.open = func(writable bool) (*scsi.Device, error) {
		// A real device would be busy.
		if mounts, err := os.ReadFile("/proc/self/mounts"); err != nil || strings.Contains(string(mounts), " "+d.mountpoint+" ") {
			t.Errorf("the device is opened while the tape is mounted (%v)", err)
		}
		return e.device(writable)
	}
	t.Cleanup(func() {
		if t.Failed() { // a volume may still be mounted
			d.mu.Lock()
			v, _ := d.volume.(*mountedVolume)
			d.mu.Unlock()
			if v != nil {
				v.s.kill()
				<-v.s.Done()
				syscall.Unmount(d.mountpoint, 2) // MNT_DETACH
			}
		}
	})
	return r
}

// cut does what a power cut does as far as LTFS is concerned.
func (r *dirRig) cut(t *testing.T) {
	r.mu.Lock()
	v, _ := r.volume.(*mountedVolume)
	r.mu.Unlock()
	if v != nil {
		v.s.kill()
		<-v.s.Done()
		r.written()
	}
	r.scsi.set(func() { r.scsi.news = append(r.scsi.news, resetNews) })
}

// written changes the volume change reference, as a drive does when it writes. The
// directory backend does not, so LTFS would trust the old index.
func (r *dirRig) written() {
	r.scsi.reel.setAttribute(0, 0x0009, memoryValue(0x0009, 0x80, []byte{0, 0, 0, 99}))
}

// dirReel reads the files that the directory backend of LTFS keeps: <partition>_<block>_R
// is a record, _F a file mark, _E the end of the data, and attr_<partition>_<ID> a value
// of the cartridge memory.
type dirReel struct {
	t   *testing.T
	dir string
}

func (r dirReel) block(partition, number int) ([]byte, sense) {
	name := filepath.Join(r.dir, fmt.Sprintf("%d_%d_", partition, number))
	b, err := os.ReadFile(name + "R")
	if err == nil {
		return b, sense{}
	}
	if _, err := os.Stat(name + "F"); err == nil {
		return nil, filemark
	}
	if _, err := os.Stat(name + "E"); err == nil || number == 0 {
		return nil, endOfData
	}
	r.t.Errorf("no block %d on partition %d", number, partition)
	return nil, unreadable
}

func (r dirReel) attributes(partition int) map[uint16][]byte {
	values := map[uint16][]byte{}
	names, _ := filepath.Glob(filepath.Join(r.dir, fmt.Sprintf("attr_%d_*", partition)))
	for _, name := range names {
		var p int
		var id uint16
		if _, err := fmt.Sscanf(filepath.Base(name), "attr_%d_%x", &p, &id); err != nil {
			r.t.Errorf("%s: %v", name, err)
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			r.t.Error(err)
		}
		values[id] = b
	}
	return values
}

func (r dirReel) setAttribute(partition int, id uint16, value []byte) {
	if err := os.WriteFile(filepath.Join(r.dir, fmt.Sprintf("attr_%d_%x", partition, id)), value, 0o600); err != nil {
		r.t.Error(err)
	}
}

func (r dirReel) protected() bool { return false }

func (r dirReel) endless(int) bool { return false }

// testLayout compares what the fake in the gating suite puts on a tape with what mkltfs
// writes.
func testLayout(t *testing.T) {
	real, fake := newDirRig(t, 220), newRig(t)
	opts := tape.FormatOptions{Name: `Retro "Games" <Żółw> & more: 1%`, Barcode: "T00007L5"}
	if err := errors.Join(real.Format(t.Context(), opts), fake.Format(t.Context(), opts)); err != nil {
		t.Fatal(err)
	}
	st, err := real.Status(t.Context())
	if err != nil || st.Tape == nil || st.Tape.Volume.Name != opts.Name || st.Tape.Volume.Barcode != opts.Barcode {
		t.Errorf("the tape is %+v, %v", st.Tape, err)
	}
	for partition := range 2 {
		for number := range 8 {
			got, gotSense := fake.tape.block(partition, number)
			want, wantSense := real.scsi.reel.block(partition, number)
			same := gotSense == wantSense
			if number == 0 {
				same = bytes.Equal(got, want)
			}
			if !same {
				t.Errorf("partition %d, block %d: the fake has %.80q %+v, mkltfs %.80q %+v", partition, number, got, gotSense, want, wantSense)
			}
		}
		made, written := fake.tape.attributes(partition), real.scsi.reel.attributes(partition)
		for _, id := range []uint16{0x0803, 0x0805, 0x0806, 0x080C} {
			if len(made[id]) != len(written[id]) {
				t.Errorf("partition %d, attribute %04Xh: the fake has % X, mkltfs % X", partition, id, made[id], written[id])
			}
		}
	}
}

// testPastTheLastIndex fills the tape and goes on changing it, until LTFS writes no index
// on the data partition any more.
func testPastTheLastIndex(t *testing.T) {
	r := newDirRig(t, 220)
	if err := r.Format(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	// The directory backend counts blocks, so each file is one.
	chunk := strings.Repeat("x", 520_000)
	written := 0
	for ; written < 1000; written++ {
		if err := writeTo(t.Context(), v, fmt.Sprintf("folder/%03d", written), chunk); errors.Is(err, tape.ErrNoSpace) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d files fit", written)
	// Each index takes some of the rest, until LTFS refuses every change.
	name, refused := "folder/000", false
	for i := 0; !refused; i++ {
		if i == 50 {
			t.Fatal("LTFS still writes an index")
		}
		next := fmt.Sprintf("folder/renamed %d", i)
		if err := v.Rename(name, next); err == nil {
			name = next
		} else if refused = errors.Is(err, tape.ErrNoSpace); !refused {
			t.Fatal(err)
		}
		if err := v.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("refused after %s", name)
	check := func(v tape.Volume) {
		t.Helper()
		files, err := v.List(t.Context())
		if err != nil || len(files) != written {
			t.Errorf("%d files, %v; want %d", len(files), err, written)
		}
		if f, err := v.Stat(name); err != nil || f.Size != int64(len(chunk)) {
			t.Errorf("%+v, %v", f, err)
		}
	}
	check(v)
	if err := writeTo(t.Context(), v, "new", ""); !errors.Is(err, tape.ErrNoSpace) {
		t.Errorf("Create = %v", err)
	}
	if err := v.Unmount(); err != nil {
		t.Fatal(err)
	}
	if v, err := r.Mount(t.Context(), tape.ReadWrite); !errors.Is(err, tape.ErrNoSpace) {
		t.Errorf("Mount to write = %v, %v, want ErrNoSpace", v, err)
	}
	if v, err = r.Mount(t.Context(), tape.ReadOnly); err != nil {
		t.Fatal(err)
	}
	check(v)
	if err := v.Unmount(); err != nil {
		t.Fatal(err)
	}
}

// testKilledInFile kills LTFS alone, as when it crashes.
func testKilledInFile(t *testing.T) {
	r := newDirRig(t, 220)
	if err := r.Format(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(writeTo(t.Context(), v, "kept", "x"), v.Sync()); err != nil {
		t.Fatal(err)
	}
	w, err := v.Create(t.Context(), "lost", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	mount := v.(*mountedVolume).s
	mount.kill()
	<-mount.Done()
	r.written()
	if _, err := w.Write(make([]byte, 3<<20)); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Write = %v, want ErrDriveGone", err)
	}
	if err := v.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Unmount = %v, want ErrDriveGone", err)
	}
	if entries, err := os.ReadDir(r.mountpoint); err != nil || len(entries) != 0 {
		t.Errorf("the mountpoint has %v, %v", entries, err)
	}
	if _, err := r.Mount(t.Context(), tape.ReadOnly); !errors.Is(err, tape.ErrNeedsRepair) {
		t.Errorf("Mount read-only = %v, want ErrNeedsRepair", err)
	}
	if v, err = r.Mount(t.Context(), tape.ReadWrite); err != nil {
		t.Fatal(err)
	}
	files, err := v.List(t.Context())
	if err != nil || len(files) != 1 || files[0].Path != "kept" {
		t.Errorf("after the repair: %+v, %v", files, err)
	}
	if err := v.Unmount(); err != nil {
		t.Fatal(err)
	}
}

// testSparse has a file of another program with a size and nothing on the tape. The volume can be used
// nevertheless.
func testSparse(t *testing.T) {
	r := newDirRig(t, 220)
	if err := r.Format(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(r.mountpoint, "sparse")
	if err := errors.Join(os.WriteFile(name, nil, 0o644), os.Truncate(name, 100_000), v.Unmount()); err != nil {
		t.Fatal(err)
	}
	if v, err = r.Mount(t.Context(), tape.ReadOnly); err != nil {
		t.Fatal(err)
	}
	if f, err := v.Stat("sparse"); err != nil || f.Size != 100_000 || f.Position != (tape.Position{}) {
		t.Errorf("%+v, %v", f, err)
	}
	if err := v.Unmount(); err != nil {
		t.Error(err)
	}
}

// testVisitor has a file open in another program while the tape is unmounted.
func testVisitor(t *testing.T) {
	r := newDirRig(t, 220)
	if err := r.Format(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	v, err := r.Mount(t.Context(), tape.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTo(t.Context(), v, "a", "x"); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(r.mountpoint, "a"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := v.Unmount(); err != nil {
		t.Fatal(err)
	}
	if v, err = r.Mount(t.Context(), tape.ReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Stat("a"); errors.Is(err, fs.ErrNotExist) {
		t.Error("the file is lost")
	}
	if err := v.Unmount(); err != nil {
		t.Fatal(err)
	}
}

// testHealthThroughLTFS reads the log pages of the drive through the attributes of LTFS while a file
// is written. The tape in the drive is blank.
func testHealthThroughLTFS(t *testing.T, d *Drive) {
	if err := d.Format(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	mounted, err := d.Mount(t.Context(), tape.ReadWrite)
	if err != nil {
		t.Fatal(err)
	}
	defer mounted.Unmount()
	before, err := d.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(healthEvery)
	written := make(chan error, 1)
	go func() { written <- writeTo(t.Context(), mounted, "a", strings.Repeat("x", 5<<20)) }()
	begun := time.Now()
	after, err := d.Status(t.Context())
	t.Logf("the drive answered after %v: %+v, before the mount %+v", time.Since(begun), after.Temperature, before.Temperature)
	if err := errors.Join(err, <-written); err != nil {
		t.Fatal(err)
	}
	v := mounted.(*mountedVolume)
	v.mu.Lock()
	silent, looking := v.silent, v.looking
	v.mu.Unlock()
	if silent || looking != nil {
		t.Errorf("LTFS has not answered: failed %t, still open %t", silent, looking != nil)
	}
	t.Logf("log pages % x", v.pages)
	if before.Temperature != nil && (after.Temperature == nil || !after.Temperature.ReadAt.After(before.Temperature.ReadAt)) {
		t.Errorf("the temperature is still %+v", after.Temperature)
	}
}

// testAskedDuringUnmount asks for the free space all the time while the tape is unmounted, as the agent
// for a drive in another computer does every few seconds. The tape in the drive is blank.
func testAskedDuringUnmount(t *testing.T, d *Drive) {
	log, before := &lockedBuffer{}, d.log
	d.log = slog.New(slog.NewTextHandler(io.MultiWriter(log, t.Output()), nil))
	defer func() { d.log = before }()
	if err := d.Format(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	for _, synced := range []bool{true, false} {
		v, err := d.Mount(t.Context(), tape.ReadWrite)
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("synced %t", synced)
		if err := writeTo(t.Context(), v, name, strings.Repeat("x", 5<<20)); err != nil {
			t.Fatal(err)
		}
		if synced {
			if err := v.Sync(); err != nil {
				t.Fatal(err)
			}
		}
		asked := make(chan int)
		go func() {
			n := 0
			for ; ; n++ {
				if _, err := v.Usage(); err != nil {
					if !errors.Is(err, tape.ErrUnmounted) {
						t.Errorf("%s: Usage = %v", name, err)
					}
					break
				}
				time.Sleep(time.Millisecond)
			}
			asked <- n
		}()
		if err := v.Unmount(); err != nil {
			t.Errorf("%s: Unmount = %v", name, err)
		}
		t.Logf("%s: %d questions were answered", name, <-asked)
	}
	for _, wrong := range []string{lossInLog, "the tape cannot be unmounted"} {
		if strings.Contains(log.String(), wrong) {
			t.Errorf("the log says: %s", wrong)
		}
	}
}

// identifyDevice asks the device who it is. Do not call it while LTFS may be using the
// device.
func identifyDevice(device string) (tape.DriveInfo, error) {
	dev, err := scsi.Open(device)
	if err != nil {
		return tape.DriveInfo{}, cmp.Or(deviceError(err), err)
	}
	defer dev.Close()
	id, err := dev.Inquiry()
	if err != nil {
		return tape.DriveInfo{}, cmp.Or(deviceError(err), err)
	}
	if !id.Tape {
		return tape.DriveInfo{}, fmt.Errorf("%s is no tape drive but %s %s", device, id.Vendor, id.Product)
	}
	return tape.DriveInfo{Serial: id.Serial, Vendor: id.Vendor, Model: id.Product, Firmware: id.Firmware,
		Device: device, Generation: generation(id.Generation)}, nil
}
