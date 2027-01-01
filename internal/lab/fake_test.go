package lab

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// The LTFS programs mkltfs and ltfsck are a script that prints the recordings of
// package ltfs. A mount needs the kernel of Linux, so it is a directory here.
// test/image runs the same commands with the real programs.

const recordings = "../tape/ltfs/testdata"

// damagedFile, in the directory of the programs, makes the tape need a repair.
const damagedFile = "damaged"

// Names that must never reach a report.
const (
	cartridgeSerial = "HA1234TEST"
	driveSerial     = "HU0000TEST" // in the recordings of package scsi
	oldName         = "Letters of \"Jan\""
	oldBarcode      = "JAN001L5"
)

// fakeDrive is a tape drive at the level of SCSI commands. Its answers to
// INQUIRY and MODE SENSE are recordings.
type fakeDrive struct {
	mu      sync.Mutex
	answers map[string][]byte // by CDB, as in the recordings
	memory  map[scsi.AttributeID]scsi.Attribute
	flags   uint64 // TapeAlert, flag 1 is the highest bit
	noCount bool   // a drive without log page 34h
	// used is parameter 0203h of log page 17h, by partition: FFFFFFFFh has no end of data. Without it, the
	// drive does not have the page.
	used    []uint32
	second  map[scsi.AttributeID]scsi.Attribute // the memory of partition 1, or nil
	celsius byte                                // FFh if the drive does not say it
	// held is true while LTFS has the drive, so that /dev/sg* is busy.
	held    bool
	door    atomic.Bool // true while a route other than /dev/sg* is open
	written []byte      // the last WRITE ATTRIBUTE

	blocks    func(partition int) [][]byte // of the tape; nil is a file mark
	partition int
	at        uint64
	// failures are for the next commands with an operation code: the sense key and the two bytes
	// of the code.
	failures map[byte][][3]byte
}

func newFakeDrive(t *testing.T) *fakeDrive {
	d := &fakeDrive{celsius: 52, answers: map[string][]byte{}, memory: map[scsi.AttributeID]scsi.Attribute{}}
	for _, name := range []string{"inquiry-hp-lto5", "serial-hp-lto5", "mode-hp-lto5", "mam-ltfs-lto5"} {
		x, err := scsi.ReadExchange("../tape/scsi/testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		d.answers[string(x.CDB[:3])] = x.Data
	}
	recorded, err := scsi.New(d).Attributes(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range recorded {
		d.memory[a.ID] = a
	}
	delete(d.answers, string([]byte{0x8C, 0, 0}))
	d.remember(scsi.AttrMediumSerial, cartridgeSerial, 32)
	d.remember(scsi.AttrUserLabel, oldName, 160)
	d.remember(scsi.AttrBarcode, oldBarcode, 32)
	return d
}

func (d *fakeDrive) remember(id scsi.AttributeID, text string, length int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a := d.memory[id]
	a.ID, a.Value = id, append([]byte(text), bytes.Repeat([]byte{' '}, length-len(text))...)
	if a.Format == scsi.FormatBinary {
		a.Format = scsi.FormatASCII
	}
	d.memory[id] = a
}

func (d *fakeDrive) Do(r scsi.Request) (scsi.Response, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b, ok := d.answers[string(r.CDB[:min(3, len(r.CDB))])]; ok {
		return scsi.Response{Data: b}, nil
	}
	answer := func(key, asc, ascq byte) (scsi.Response, error) {
		return scsi.Response{Status: 2, Sense: []byte{0x70, 0, key, 0, 0, 0, 0, 10, 0, 0, 0, 0, asc, ascq, 0, 0, 0, 0}}, nil
	}
	if op := r.CDB[0]; len(d.failures[op]) > 0 {
		s := d.failures[op][0]
		d.failures[op] = d.failures[op][1:]
		return answer(s[0], s[1], s[2])
	}
	switch r.CDB[0] {
	case 0x5A: // MODE SENSE
		if r.CDB[2] == 0x11 {
			b := make([]byte, 16, 28)
			b[7], b[8] = 8, 0x58
			return scsi.Response{Data: append(b, 0x11, 10, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0)}, nil
		}
	case 0x92: // LOCATE
		d.partition, d.at = int(r.CDB[3]), binary.BigEndian.Uint64(r.CDB[4:])
		return scsi.Response{}, nil
	case 0x08: // READ
		blocks := d.blocks(d.partition)
		if d.at >= uint64(len(blocks)) {
			return answer(8, 0, 5)
		}
		d.at++
		if b := blocks[d.at-1]; b != nil {
			return scsi.Response{Data: b[:min(len(b), r.In)]}, nil
		}
		return answer(0x80, 0, 1)
	case 0x00: // TEST UNIT READY
		return scsi.Response{}, nil
	case 0x4D:
		if b := d.page(r.CDB[2] & 0x3F); b != nil {
			return scsi.Response{Data: b}, nil
		}
	case 0x8C:
		if r.CDB[7] == 0 {
			return scsi.Response{Data: attributes(d.memory)}, nil
		}
		if d.second != nil {
			return scsi.Response{Data: attributes(d.second)}, nil
		}
	case 0x8D:
		d.written = r.Out
		id := scsi.AttributeID(binary.BigEndian.Uint16(r.Out[4:]))
		d.memory[id] = scsi.Attribute{ID: id, Format: scsi.Format(r.Out[6]), Value: r.Out[9:]}
		return scsi.Response{}, nil
	}
	return answer(5, 0x24, 0) // ILLEGAL REQUEST, invalid field in CDB
}

func (d *fakeDrive) Close() error { return nil }

// inUse is the error of a device that another program has open.
var inUse = &scsi.Error{Op: "open", Kind: scsi.ErrBusy, Err: syscall.EBUSY}

// onceOpen is a device that can be open only once at a time, as /dev/nst* is.
type onceOpen struct{ *fakeDrive }

func (d *onceOpen) Close() error {
	d.door.Store(false)
	return nil
}

func attributes(memory map[scsi.AttributeID]scsi.Attribute) []byte {
	b := make([]byte, 4)
	for _, id := range slices.Sorted(func(yield func(scsi.AttributeID) bool) {
		for id := range memory {
			if !yield(id) {
				return
			}
		}
	}) {
		a := memory[id]
		b = binary.BigEndian.AppendUint16(b, uint16(id))
		b = append(b, byte(a.Format))
		b = binary.BigEndian.AppendUint16(b, uint16(len(a.Value)))
		b = append(b, a.Value...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)-4))
	return b
}

func (d *fakeDrive) page(page byte) []byte {
	b := []byte{page, 0, 0, 0}
	param := func(code uint16, value ...byte) {
		b = binary.BigEndian.AppendUint16(b, code)
		b = append(append(b, 0x40, byte(len(value))), value...)
	}
	switch page {
	case 0x00:
		b = append(b, 0x00, 0x0C, 0x0D, 0x12, 0x2E)
		if !d.noCount {
			b = append(b, 0x34)
		}
		if d.used != nil {
			b = append(b, 0x17)
		}
	case 0x0C:
		param(0, 0, 0, 0, 0, 0x77, 0x35, 0x94, 0x00) // 2 GB
	case 0x0D:
		param(0, 0, d.celsius)
		param(1, 0, 0xFF)
	case 0x12:
		param(0, binary.BigEndian.AppendUint64(nil, d.flags)...)
	case 0x17:
		if d.used == nil {
			return nil
		}
		var value []byte
		for p, n := range d.used {
			value = binary.BigEndian.AppendUint32(append(value, 7, 0, 0, byte(p)), n)
		}
		param(0, 1)
		param(0x40, []byte(cartridgeSerial)...)
		param(0x0203, value...)
	case 0x2E:
		for i := range 64 {
			param(uint16(i+1), byte(d.flags>>(63-i)&1))
		}
		d.flags = 0
	case 0x34:
		if d.noCount {
			return nil
		}
		param(0, 0, 7)
		param(1, 2, 0x58)
	default:
		return nil
	}
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)-4))
	return b
}

// attribute answers like LTFS for a mounted tape.
func (d *fakeDrive) attribute(_, name string) ([]byte, error) {
	var number byte
	cdb := make([]byte, 16)
	switch {
	case name == attributeAlerts:
		return []byte("0x0"), nil
	case name == attributeCompression:
		return []byte("true"), nil
	case name == attributeBlockSize:
		return []byte("524288"), nil
	case scan(name, "user.ltfs.vendor.IBM.logPage.%02X.00", &number):
		cdb[0], cdb[2] = 0x4D, number
	case scan(name, "user.ltfs.vendor.IBM.mediaMAM.%02d", &number):
		cdb[0], cdb[7] = 0x8C, number
	default:
		return nil, syscall.ENODATA
	}
	r, err := d.Do(scsi.Request{CDB: cdb})
	if err == nil && r.Status != 0 {
		err = syscall.EIO
	}
	return r.Data, err
}

func scan(s, format string, v *byte) bool {
	n, _ := fmt.Sscanf(s, format, v)
	return n == 1
}

// fakeNode is /dev/nst*.
type fakeNode struct {
	blocks *[][]byte
	at     int
}

func (n *fakeNode) write(p []byte) error {
	*n.blocks = append((*n.blocks)[:n.at], bytes.Clone(p[:min(len(p), 64)]))
	n.at++
	return nil
}
func (n *fakeNode) writeMark() error { return n.write(nil) }
func (n *fakeNode) rewind() error    { n.at = 0; return nil }
func (n *fakeNode) close() error     { return nil }

// fakeLab runs the commands in directories of the test.
type fakeLab struct {
	*lab
	t        *testing.T
	out      *bytes.Buffer
	programs string
	content  string // of the tape, while it is not mounted too
	drive    *fakeDrive
	blocks   [][]byte // of the tape, on its first partition
	second   [][]byte // and on the other one
	opened   []string // the device files that were opened
	busy     int      // how often another program still has the drive when it is opened
	inFormat func() error
	later    time.Duration // how long after the beginning of the fake clock the next commands run
	unmount  time.Duration // how long an unmount takes
}

// elsewhere says whether another program has the drive now.
func (f *fakeLab) elsewhere() bool {
	f.busy--
	return f.busy >= 0
}

func newFakeLab(t *testing.T) *fakeLab {
	t.Helper()
	root := t.TempDir()
	limitDisk(t, root)
	f := &fakeLab{t: t, out: &bytes.Buffer{}, programs: t.TempDir(), content: filepath.Join(root, "content"), drive: newFakeDrive(t)}
	f.drive.blocks = func(partition int) [][]byte {
		if partition == 0 {
			return f.blocks
		}
		return f.second
	}
	testdata, err := filepath.Abs(recordings)
	if err != nil {
		t.Fatal(err)
	}
	program, err := filepath.Abs("testdata/ltfs-program.sh")
	if err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{"mkltfs": program, "ltfsck": program, "testdata": testdata} {
		if err := os.Symlink(to, filepath.Join(f.programs, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", f.programs)
	if err := os.Mkdir(f.content, 0o755); err != nil {
		t.Fatal(err)
	}
	f.lab = &lab{
		out: f.out, version: "test", reports: filepath.Join(root, "data/lab"), tmp: filepath.Join(root, "tmp"),
		sys: filepath.Join(root, "sys"), dev: "/dev", proc: filepath.Join(root, "proc"),
		openSCSI: func(path string) (*scsi.Device, error) {
			f.opened = append(f.opened, path)
			if f.drive.held || f.elsewhere() {
				return nil, inUse
			}
			return scsi.New(f.drive), nil
		},
		openWritable: func(path string) (*scsi.Device, error) {
			f.opened = append(f.opened, path)
			if f.drive.held || f.elsewhere() {
				return nil, inUse
			}
			return scsi.NewWritable(f.drive), nil
		},
		openTape: func(path string) (tapeNode, error) {
			f.opened = append(f.opened, path)
			return &fakeNode{&f.blocks, 0}, nil
		},
		openRoute: func(route, path string) (*scsi.Device, error) {
			f.opened = append(f.opened, path)
			if route == routeNST {
				return nil, syscall.EPERM
			}
			if !f.drive.door.CompareAndSwap(false, true) {
				return nil, syscall.EBUSY
			}
			return scsi.New(&onceOpen{f.drive}), nil
		},
		newLTFS: func(c ltfs.Config) (ltfsDevice, error) {
			d, err := ltfs.New(c)
			if c.Backend == "file" {
				f.content = c.Name
			}
			return &fakeLTFS{d, f}, err
		},
		ltfsVersion:  func(context.Context) (string, error) { return "2.4.9.0", nil },
		freeSpace:    func(string) (int64, error) { return 100 * gb, nil },
		filesystem:   func(string) string { return "ext4" },
		getAttribute: f.drive.attribute,
		setAttribute: func(_, name, value string) error {
			if name != attributeBarcode {
				return syscall.ENODATA
			}
			f.drive.remember(scsi.AttrBarcode, value, 32)
			return nil
		},
	}
	return f
}

// limitDisk ends the test binary when a command fills the disk. With the fake clock
// no time passes while data is written, so a command without --rate would write
// until the disk is full and never come to its end.
func limitDisk(t *testing.T, dir string) {
	const most = 500e6
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
			}
			var used int64
			// Files can disappear meanwhile, which does not matter.
			_ = filepath.WalkDir(dir, func(_ string, e os.DirEntry, err error) error {
				if err == nil && e.Type().IsRegular() {
					if info, err := e.Info(); err == nil {
						used += info.Size()
					}
				}
				return nil
			})
			if used > most {
				_ = os.RemoveAll(dir)
				panic(fmt.Sprintf("%s wrote more than %s to the disk", t.Name(), formatSize(most)))
			}
		}
	}()
}

// connect gives the machine a disk at sg0 and a tape drive at sg1.
func (f *fakeLab) connect() {
	for name, content := range map[string]string{
		"sg0/device/type":                "0\n",
		"sg1/device/type":                "1\n",
		"sg1/device/timeout":             "900\n",
		"sg1/device/scsi_tape/nst0/dev":  "9:128\n",
		"sg1/device/scsi_tape/nst0a/dev": "9:224\n",
		"sg1/device/scsi_tape/st0/dev":   "9:0\n",
		"sg1/device/bsg/1:0:0:0/dev":     "250:3\n",
	} {
		path := filepath.Join(f.sys, "class/scsi_generic", name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o644)); err != nil {
			f.t.Fatal(err)
		}
	}
}

// do runs a command with the fake clock, and returns its error and its report
// directory.
func (f *fakeLab) do(args ...string) (dir string, err error) {
	f.t.Helper()
	before, _ := filepath.Glob(filepath.Join(f.reports, "*"))
	synctest.Test(f.t, func(t *testing.T) {
		time.Sleep(f.later)
		err = f.run(t.Context(), args)
	})
	after, _ := filepath.Glob(filepath.Join(f.reports, "*"))
	for _, d := range after {
		if !slices.Contains(before, d) {
			return d, err
		}
	}
	return "", err
}

// must is do for a command that has to succeed.
func (f *fakeLab) must(args ...string) string {
	f.t.Helper()
	dir, err := f.do(args...)
	if err != nil {
		f.t.Fatalf("lab %s: %v\n%s", strings.Join(args, " "), err, f.out)
	}
	return dir
}

// fakeLTFS has real wrappers for mkltfs and ltfsck, and a directory for the
// mounted tape.
type fakeLTFS struct {
	*ltfs.Device
	f *fakeLab
}

func (d *fakeLTFS) Format(ctx context.Context, opts ltfs.FormatOptions) (string, error) {
	if d.f.inFormat != nil {
		if err := d.f.inFormat(); err != nil {
			return "", err
		}
	}
	uuid, err := d.Device.Format(ctx, opts)
	if err == nil {
		d.f.drive.remember(scsi.AttrUserLabel, opts.Name, 160)
		d.f.blocks = [][]byte{[]byte("VOL1LAB001LLTFS")}
		err = errors.Join(os.RemoveAll(d.f.content), os.MkdirAll(d.f.content, 0o755))
	}
	return uuid, err
}

func (d *fakeLTFS) Mount(_ context.Context, opts ltfs.MountOptions) (volume, error) {
	if _, err := os.Stat(filepath.Join(d.f.programs, damagedFile)); err == nil {
		return nil, tape.ErrNeedsRepair
	}
	if slices.Contains(d.f.drive.used, noEnd) {
		return nil, tape.ErrNoEnd
	}
	d.f.drive.held = true
	return &fakeVolume{dirVolume{dir: d.f.content, space: &space{dir: d.f.content, free: d.f.freeSpace, limit: 1000 * gb}}, d.f}, nil
}

func (d *fakeLTFS) FinishLeftover(context.Context, string) error { return nil }

type fakeVolume struct {
	dirVolume
	f *fakeLab
}

// Volume has the UUID of the recordings.
func (v *fakeVolume) Volume(context.Context) (ltfs.Volume, error) {
	return ltfs.Volume{UUID: "77a0f881-f00b-436b-82d4-18502f3cff95", Name: volumeName, Serial: volumeSerial}, nil
}

func (v *fakeVolume) Stop(ctx context.Context) error {
	time.Sleep(v.f.unmount)
	v.f.drive.held = false
	return v.dirVolume.Stop(ctx)
}

func readFile(t *testing.T, elem ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(elem...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// readReport reads report.json into results.
func readReport(t *testing.T, dir string, results any) reportFile {
	t.Helper()
	r := reportFile{Results: results}
	if err := json.Unmarshal([]byte(readFile(t, dir, "report.json")), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// noSecrets fails if a file of a report has a serial number or a name.
func noSecrets(t *testing.T, dir string) {
	t.Helper()
	files := 0
	err := filepath.WalkDir(dir, func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		files++
		content := readFile(t, path)
		for _, secret := range []string{cartridgeSerial, driveSerial, "Letters of", oldBarcode,
			fmt.Sprintf("% x", cartridgeSerial), fmt.Sprintf("% x", driveSerial), fmt.Sprintf("% x", "Letters")} {
			if strings.Contains(content, secret) {
				t.Errorf("%s contains %q", path, secret)
			}
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Errorf("%d files in the report, %v", files, err)
	}
}
