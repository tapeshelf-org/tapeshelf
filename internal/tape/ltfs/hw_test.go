//go:build hw

package ltfs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// TestEndOfData prints what the real drive says about the end of the data on the tape that is in it. It
// reads only the chip, the beginning of the tape and log pages, and starts no program of LTFS, so it
// changes nothing, also not on a tape that was cut. Run it alone, because the other tests erase the tape:
//
//	TAPESHELF_HW_DEVICE   the SCSI generic device, such as /dev/sg1
func TestEndOfData(t *testing.T) {
	device := os.Getenv("TAPESHELF_HW_DEVICE")
	if device == "" {
		t.Fatal("set TAPESHELF_HW_DEVICE to the tape drive, such as /dev/sg1, with a tape in it")
	}
	info, err := identifyDevice(device)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := scsi.Open(device)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	for range maxNews {
		if err = dev.TestUnitReady(); !news(err) {
			break
		}
		t.Logf("news from the drive: %v", err)
	}
	if err != nil {
		t.Fatalf("the drive has no tape ready: %v", err)
	}
	id, err := identify(t.Context(), dev, info.Generation, slog.New(slog.NewTextHandler(t.Output(), nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the tape is %s %s, its end of data is %s, unmounted properly: %t", id.Generation, id.Content, id.End, id.Unmounted)
	partitions, err := dev.Partitions()
	t.Logf("partitions: %d, %v", partitions, err)
	ends, err := dev.EndOfData()
	t.Logf("the end of the data of each partition: %v, %v", ends, err)
	pages, err := dev.LogPages()
	t.Logf("log pages: % X, %v", pages, err)
	// Also if the drive does not list the page. LTFS asks for it in any case.
	params, err := dev.LogPage(0x17)
	t.Logf("log page 17h: %d parameters, %v", len(params), err)
	for _, p := range params {
		if p.Code == 0 || p.Code>>8 == 2 { // the others can name the cartridge
			t.Logf("parameter %04Xh: % X", p.Code, p.Value)
		}
	}
}

// TestDirectVolume lists the LTFS tape in the drive without LTFS, and reads the beginning of its first and its
// last file. If the tape has its end of data and was unmounted properly, LTFS mounts it read-only after that, and
// both lists must be the same. Nothing is written. Run it alone, because the other tests erase the tape:
//
//	TAPESHELF_HW_DEVICE   the SCSI generic device, such as /dev/sg1
func TestDirectVolume(t *testing.T) {
	device := os.Getenv("TAPESHELF_HW_DEVICE")
	if device == "" {
		t.Fatal("set TAPESHELF_HW_DEVICE to the tape drive, such as /dev/sg1, with an LTFS tape in it")
	}
	info, err := identifyDevice(device)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	d, err := NewDrive(DriveConfig{Info: info, StateDir: t.TempDir(), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	id, err := d.loaded(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the tape is %s %s, its end of data is %s, unmounted properly: %t", id.Generation, id.Content, id.End, id.Unmounted)

	dev, err := scsi.Open(device)
	if err != nil {
		t.Fatal(err)
	}
	v, err := OpenWithoutLTFS(t.Context(), dev, log, func(l Located) {
		t.Logf("LOCATE to block %d of partition %d: %v, %v", l.Block, l.Partition, l.Took, l.Err)
	})
	var direct []tape.File
	if err == nil {
		direct, err = v.List(t.Context())
	}
	if err != nil {
		dev.Close()
		t.Fatal(err)
	}
	t.Logf("%d files", len(direct))
	for _, i := range []int{0, len(direct) - 1} {
		if len(direct) == 0 {
			break
		}
		r, err := v.Open(t.Context(), direct[i].Path, 0, min(direct[i].Size, 100<<20))
		if err != nil {
			t.Error(err)
			continue
		}
		begun := time.Now()
		n, err := io.Copy(io.Discard, r)
		t.Logf("file %d: %d bytes in %v, %v", i+1, n, time.Since(begun), err)
		if err := errors.Join(err, r.Close()); err != nil {
			t.Error(err)
		}
	}
	if err := errors.Join(v.Unmount(), dev.Close()); err != nil {
		t.Fatal(err)
	}

	if id.End == tape.EndMissing || !id.Unmounted && !id.WriteProtected {
		t.Log("LTFS cannot mount this tape without writing to it, so there is nothing to compare with")
		return
	}
	mounted, err := d.Mount(t.Context(), tape.ReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := mounted.Unmount(); err != nil {
			t.Error(err)
		}
	}()
	shown, err := mounted.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(direct, shown, func(a, b tape.File) bool {
		return a.Path == b.Path && a.Size == b.Size && a.ModTime.Equal(b.ModTime) && a.Position == b.Position
	}) {
		t.Errorf("without LTFS, the files are\n%+v\nand LTFS shows\n%+v", direct, shown)
	}
}

// This test runs the real programs with the tape in a real drive, as root on
// Linux. It erases the tape, so a person has to name both:
//
//	TAPESHELF_HW_DEVICE   the SCSI generic device, such as /dev/sg1
//	TAPESHELF_HW_ERASE    the serial of the tape, the first six characters of its
//	                      barcode. The test formats a tape that has no LTFS
//	                      volume, and one that has a volume with this serial. It
//	                      refuses any other tape.
//
// The image tier runs it too. It sets TAPESHELF_HW_BACKEND=file, so that the
// device is a directory, and gets additional checks that damage the "tape".
func TestRealPrograms(t *testing.T) {
	name, serial := os.Getenv("TAPESHELF_HW_DEVICE"), os.Getenv("TAPESHELF_HW_ERASE")
	if name == "" || serial == "" {
		t.Fatal("set TAPESHELF_HW_DEVICE to the tape drive, such as /dev/sg1, and TAPESHELF_HW_ERASE to the serial (the first six characters of the barcode) of the tape in it, which this test erases")
	}
	r := &realTape{serial: serial, dir: filepath.Join(t.TempDir(), "mnt")}
	r.config = Config{Name: name, Backend: os.Getenv("TAPESHELF_HW_BACKEND"), StateDir: filepath.Join(t.TempDir(), "state")}
	r.d = r.device(t)

	if version, err := Version(t.Context()); err != nil {
		t.Fatal(err)
	} else {
		t.Logf("LTFS %s", version)
	}

	found, err := r.d.Check(t.Context())
	switch {
	case found.Serial != "" && found.Serial != serial:
		t.Fatalf("the tape in the drive is %s, not %s; not touching it", found.Serial, serial)
	case found.Serial == serial, errors.Is(err, tape.ErrNoVolume):
	default:
		t.Fatalf("cannot tell which tape is in the drive; not touching it: %+v, %v", found, err)
	}

	// The steps build on each other, so the first failure ends the test.
	for _, step := range []struct {
		name string
		run  func(*testing.T, *realTape)
	}{
		{"format", testFormat},
		{"write", testWrite},
		{"read only", testReadOnly},
		{"stop with an open file", testStop},
		{"leftover", testLeftover},
		{"killed", testKilled},
	} {
		if !t.Run(step.name, func(t *testing.T) { step.run(t, r) }) {
			return
		}
	}
	if r.config.Backend == "file" {
		t.Run("read from the tape", func(t *testing.T) { testReadsTape(t, r) })
		t.Run("write error", func(t *testing.T) { testWriteError(t, r) })
		t.Run("write-protected", func(t *testing.T) { testWriteProtected(t, r) })
		t.Run("damaged", func(t *testing.T) { testDamaged(t, r) })
	}
}

// realTape is the tape under test.
type realTape struct {
	config Config
	d      *Device
	dir    string // the mountpoint
	serial string
}

func (r *realTape) mount(t *testing.T, opts MountOptions) *Mount {
	t.Helper()
	opts.Dir = r.dir
	start := time.Now()
	m, err := r.d.Mount(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("mounted in %s, repaired: %t", since(start), m.Repaired())
	t.Cleanup(func() {
		if err := m.Stop(context.Background()); err != nil && !t.Failed() {
			t.Logf("stop: %v", err)
		}
	})
	return m
}

func (r *realTape) unmount(t *testing.T, m *Mount) {
	t.Helper()
	start := time.Now()
	if err := m.Unmount(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("unmounted in %s", since(start))
}

func since(start time.Time) time.Duration { return time.Since(start).Round(time.Millisecond) }

func syncTape(t *testing.T, m *Mount) Index {
	t.Helper()
	start := time.Now()
	index, err := m.Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("synced in %s: %+v", since(start), index)
	return index
}

func writeFile(t *testing.T, m *Mount, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.Dir(), name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, m *Mount, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(m.Dir(), name))
	if err != nil || string(got) != want {
		t.Fatalf("%q contains %.50q, %v; want %.50q", name, got, err, want)
	}
}

func testFormat(t *testing.T, r *realTape) {
	start := time.Now()
	uuid, err := r.d.Format(t.Context(), FormatOptions{Name: volume, Serial: r.serial, Existing: EraseEverything})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("formatted in %s", since(start))

	if _, err := r.d.Format(t.Context(), FormatOptions{Serial: r.serial, Existing: Blank}); !errors.Is(err, tape.ErrNotBlank) {
		t.Fatalf("Format of a tape with a volume = %v, want ErrNotBlank", err)
	}

	got, err := r.d.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.UUID != uuid || got.Serial != r.serial || len(got.Indexes) != 2 || got.Indexes[0].Generation != 1 {
		t.Fatalf("Check = %+v, want the volume %s with one index on each partition", got, uuid)
	}
	if age := time.Since(got.Indexes[0].Time); age < 0 || age > 24*time.Hour {
		t.Errorf("the index was written at %s", got.Indexes[0].Time)
	}
	if repaired, err := r.d.Repair(t.Context(), RestoreIndex); repaired || err != nil {
		t.Fatalf("Repair of a good volume = %t, %v", repaired, err)
	}
}

func testWrite(t *testing.T, r *realTape) {
	m := r.mount(t, MountOptions{})
	v, err := m.Volume(t.Context())
	if err != nil || v.Name != volume || v.Serial != r.serial || v.Index.Generation != 1 || v.UUID == "" {
		t.Fatalf("Volume = %+v, %v", v, err)
	}
	usage, err := m.Usage(t.Context())
	if err != nil || usage.Free <= 0 || usage.Free > usage.Capacity {
		t.Fatalf("Usage = %+v, %v", usage, err)
	}
	t.Logf("%+v", usage)
	if _, err := r.d.Check(t.Context()); !errors.Is(err, tape.ErrBusy) {
		t.Fatalf("Check of a mounted tape = %v, want ErrBusy", err)
	}

	writeFile(t, m, `a "b" ż.txt`, "one")
	first := syncTape(t, m)
	if first.Generation != 2 || first.Position.Partition != "b" {
		t.Fatalf("the index after the first sync is %+v, want generation 2 on partition b", first)
	}
	if again := syncTape(t, m); again != first {
		t.Fatalf("a sync without changes moved the index from %+v to %+v", first, again)
	}

	f, err := os.Create(filepath.Join(m.Dir(), "open"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := m.Unmount(t.Context()); !errors.Is(err, tape.ErrBusy) {
		t.Fatalf("Unmount with an open file = %v, want ErrBusy", err)
	}
	if _, err := f.WriteString("two"); err != nil {
		t.Fatalf("the tape is not usable after a refused Unmount: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	r.unmount(t, m)
	if entries, err := os.ReadDir(r.dir); err != nil || len(entries) > 0 {
		t.Fatalf("the mountpoint after Unmount has %v, %v", entries, err)
	}
}

func testReadOnly(t *testing.T, r *realTape) {
	m := r.mount(t, MountOptions{ReadOnly: true})
	if m.Repaired() {
		t.Error("the mount repaired a volume that was unmounted properly")
	}
	wantFile(t, m, `a "b" ż.txt`, "one")
	wantFile(t, m, "open", "two")
	if err := os.WriteFile(filepath.Join(m.Dir(), "new"), nil, 0o644); !errors.Is(err, syscall.EROFS) {
		t.Errorf("writing = %v, want EROFS", err)
	}
	if _, err := m.Sync(t.Context()); !errors.Is(err, tape.ErrReadOnly) {
		t.Errorf("Sync = %v, want ErrReadOnly", err)
	}
	r.unmount(t, m)
}

func testStop(t *testing.T, r *realTape) {
	m := r.mount(t, MountOptions{Sync: SyncPeriodically, SyncInterval: 5 * time.Minute})
	f, err := os.Create(filepath.Join(m.Dir(), "stopped"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("three"); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(t.Context()); err != nil {
		t.Fatalf("the second Stop: %v", err)
	}
	m = r.mount(t, MountOptions{ReadOnly: true})
	wantFile(t, m, "stopped", "three")
	r.unmount(t, m)
}

// testLeftover takes a tape over from another Device, as a new tapeshelf does.
func testLeftover(t *testing.T, r *realTape) {
	old := r.mount(t, MountOptions{})
	writeFile(t, old, "leftover", "four")
	next := r.device(t)
	if _, err := next.Mount(t.Context(), MountOptions{Dir: r.dir}); !errors.Is(err, tape.ErrBusy) {
		t.Fatalf("a second Mount = %v, want ErrBusy", err)
	}
	if err := next.FinishLeftover(t.Context(), r.dir); err != nil {
		t.Fatal(err)
	}
	<-old.Done()
	if err := old.Err(); err != nil {
		t.Errorf("the old LTFS ended with %v", err)
	}
	if err := next.FinishLeftover(t.Context(), r.dir); err != nil {
		t.Errorf("FinishLeftover with nothing to do = %v", err)
	}
	m := r.mount(t, MountOptions{ReadOnly: true})
	wantFile(t, m, "leftover", "four")
	r.unmount(t, m)
}

// testKilled shows what a power cut leaves, as far as LTFS is concerned.
func testKilled(t *testing.T, r *realTape) {
	m := r.mount(t, MountOptions{})
	writeFile(t, m, "synced", "five")
	index := syncTape(t, m)
	writeFile(t, m, "lost", strings.Repeat("six", 1_000_000))
	m.p.signal(syscall.SIGKILL)
	<-m.Done()
	if err := m.Err(); !errors.Is(err, ErrExited) {
		t.Errorf("Err = %v, want ErrExited", err)
	}
	if _, err := m.Sync(t.Context()); !errors.Is(err, ErrExited) {
		t.Errorf("Sync = %v, want ErrExited", err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "x"), nil, 0o644); err == nil {
		t.Error("a write to the dead mount succeeded")
	}
	if err := m.Unmount(t.Context()); !errors.Is(err, ErrExited) {
		t.Errorf("Unmount = %v, want ErrExited", err)
	}
	if _, err := os.ReadDir(r.dir); err != nil {
		t.Errorf("the mountpoint is not usable: %v", err)
	}
	if r.config.Backend == "file" {
		changeVolumeReference(t, r.config.Name)
	}

	found, err := r.d.Check(t.Context())
	t.Logf("Check after the kill: %+v, %v", found, err)
	if r.config.Backend == "file" && !errors.Is(err, tape.ErrNeedsRepair) {
		t.Errorf("Check = %v, want ErrNeedsRepair", err)
	}
	if err != nil && (!errors.Is(err, tape.ErrNeedsRepair) || found.Serial != r.serial) {
		t.Fatalf("Check = %+v, %v", found, err)
	}
	if err != nil {
		if _, err := r.d.Mount(t.Context(), MountOptions{Dir: r.dir}); !errors.Is(err, tape.ErrNeedsRepair) {
			t.Errorf("Mount = %v, want ErrNeedsRepair", err)
		}
		start := time.Now()
		if repaired, err := r.d.Repair(t.Context(), RestoreIndex); !repaired || err != nil {
			t.Fatalf("Repair = %t, %v", repaired, err)
		}
		t.Logf("repaired in %s", since(start))
	}
	m = r.mount(t, MountOptions{ReadOnly: true})
	wantFile(t, m, "synced", "five")
	if _, err := os.Stat(filepath.Join(r.dir, "lost")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file written after the sync: %v", err)
	}
	if v, err := m.Volume(t.Context()); err != nil || v.Index.Generation < index.Generation {
		t.Errorf("Volume = %+v, %v; want at least generation %d", v, err, index.Generation)
	}
	r.unmount(t, m)
}

// changeVolumeReference changes the "volume change reference" in the simulated
// cartridge memory (attribute 0x0009), as a real drive does when it writes. The
// directory backend does not, so LTFS would trust the old index without a look
// at the tape.
func changeVolumeReference(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "attr_0_9")
	if err := os.WriteFile(path, []byte{0, 0, 0, 0, 0, 0, 0, 99}, 0o600); err != nil {
		t.Fatal(err)
	}
}

// testReadsTape changes a block behind the back of LTFS and looks for it in the
// file. The page cache of the kernel would hide the change.
func testReadsTape(t *testing.T, r *realTape) {
	m := r.mount(t, MountOptions{})
	writeFile(t, m, "cached", "AAAA")
	syncTape(t, m)
	block, err := m.d.kernel.getxattr(filepath.Join(r.dir, "cached"), "user.ltfs.startblock")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.config.Name, "1_"+block+"_R")
	content, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), "AAAA") {
		t.Fatalf("block %s contains %q, %v", block, content, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(content), "AAAA", "BBBB", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	wantFile(t, m, "cached", "BBBB")
	r.unmount(t, m)
}

func testWriteError(t *testing.T, r *realTape) {
	m := r.mount(t, MountOptions{})
	set := func(name, value string) {
		t.Helper()
		if err := m.d.kernel.setxattr(r.dir, "user.ltfs.vendor.IBM."+name, value); err != nil {
			t.Fatal(err)
		}
	}
	set("forceErrorType", "1")
	set("forceErrorWrite", "3")
	if err := os.WriteFile(filepath.Join(r.dir, "broken"), make([]byte, 8_000_000), 0o644); err == nil {
		t.Error("writing to a broken tape succeeded")
	}
	if _, err := m.Sync(t.Context()); !errors.Is(err, tape.ErrMedia) {
		t.Errorf("Sync = %v, want ErrMedia", err)
	}
	if err := m.Unmount(t.Context()); !errors.Is(err, ErrIndexNotWritten) || !errors.Is(err, tape.ErrMedia) {
		t.Errorf("Unmount = %v, want ErrIndexNotWritten and ErrMedia", err)
	}
	if _, err := r.d.Repair(t.Context(), RestoreIndex); err != nil {
		t.Fatal(err)
	}
}

func testWriteProtected(t *testing.T, r *realTape) {
	replaceInFile(t, filepath.Join(r.config.Name, "filedebug_tc_conf.xml"),
		"<emulate_readonly>false", "<emulate_readonly>true")
	if _, err := r.d.Mount(t.Context(), MountOptions{Dir: r.dir}); !errors.Is(err, tape.ErrWriteProtected) {
		t.Errorf("Mount = %v, want ErrWriteProtected", err)
	}
	if _, err := r.d.Format(t.Context(), FormatOptions{Serial: r.serial, Existing: EraseEverything}); !errors.Is(err, tape.ErrWriteProtected) {
		t.Errorf("Format = %v, want ErrWriteProtected", err)
	}
	m := r.mount(t, MountOptions{ReadOnly: true})
	wantFile(t, m, "synced", "five")
	r.unmount(t, m)
	replaceInFile(t, filepath.Join(r.config.Name, "filedebug_tc_conf.xml"),
		"<emulate_readonly>true", "<emulate_readonly>false")
}

func testDamaged(t *testing.T, r *realTape) {
	if err := os.Remove(filepath.Join(r.config.Name, "0_2_R")); err != nil { // the LTFS label
		t.Fatal(err)
	}
	if _, err := r.d.Mount(t.Context(), MountOptions{Dir: r.dir}); !errors.Is(err, tape.ErrMedia) {
		t.Errorf("Mount = %v, want ErrMedia", err)
	}
	if _, err := r.d.Format(t.Context(), FormatOptions{Serial: r.serial, Existing: EraseEverything}); err != nil {
		t.Fatal(err)
	}
	m := r.mount(t, MountOptions{})
	if v, err := m.Volume(t.Context()); v.Name != "" || v.Serial != r.serial || err != nil {
		t.Errorf("Volume = %+v, %v; want one without a name", v, err)
	}
	r.unmount(t, m)
}

func replaceInFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), old) {
		t.Fatalf("%s: no %q, %v", path, old, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(content), old, replacement, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// device returns a new Device for the tape, as a new process would have.
func (r *realTape) device(t *testing.T) *Device {
	t.Helper()
	config := r.config
	config.Log = slog.New(slog.NewTextHandler(t.Output(), nil))
	d, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
