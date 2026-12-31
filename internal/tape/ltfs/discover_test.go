package ltfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// computer has its own /sys and /dev, with drives and disks. In /dev, a regular file with
// the numbers of a device takes the place of the device.
type computer struct {
	t *testing.T
	*finder
	root string
	logs *logBuffer

	mu      sync.Mutex
	devices map[string]*unit // by number
	// opened and sent are what happened since the last look at them.
	opened []string // serial numbers
	sent   []byte   // operation codes
	denied bool     // the container must not open anything
}

type logBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *logBuffer) count(text string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Count(b.String(), text)
}

// unit is something on the SCSI bus.
type unit struct {
	*emulator
	ltfs *fakeLTFS
	kind string // the type in sysfs
	// place is its address. Two units never have the same one at the same time.
	place string
	// silent means that the kernel does not know the serial number.
	silent bool
}

func newUnit(serial, place string) *unit {
	e := newEmulator(newCartridge("TAPE-" + serial))
	e.serial = serial
	return &unit{emulator: e, ltfs: &fakeLTFS{drive: e}, kind: "1", place: place}
}

// other is a device that nothing may ever open.
func other(kind, product, place string) *unit {
	u := newUnit("OTHER", place)
	u.kind, u.product = kind, product
	return u
}

func newComputer(t *testing.T, device string) *computer {
	c := &computer{t: t, root: t.TempDir(), logs: &logBuffer{}, devices: map[string]*unit{}}
	for _, dir := range []string{c.kernelDir("class", "scsi_generic"), filepath.Join(c.root, "dev")} {
		c.must(os.MkdirAll(dir, 0o755))
	}
	if strings.HasPrefix(device, "/dev/") {
		device = filepath.Join(c.root, device)
	}
	c.finder = newFinder(device, filepath.Join(c.root, "state"), slog.New(slog.NewTextHandler(c.logs, nil)))
	c.kernel = kernelView{sys: c.kernelDir(), dev: filepath.Join(c.root, "dev"), number: func(path string) (string, error) {
		number, err := os.ReadFile(path)
		return string(number), err
	}}
	c.open = func(path string, writable bool) (*scsi.Device, error) {
		u := c.at(path)
		c.mu.Lock()
		defer c.mu.Unlock()
		if u == nil {
			return nil, &scsi.Error{Op: "open", Kind: scsi.ErrNoDevice}
		}
		if u.serial == "OTHER" {
			t.Errorf("%s was opened, which is %s", path, u.product)
		}
		if c.denied {
			return nil, &scsi.Error{Op: "open", Kind: scsi.ErrPermission}
		}
		c.opened = append(c.opened, u.serial)
		u.onCommand = func(cdb []byte) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.sent = append(c.sent, cdb[0])
		}
		return u.device(writable)
	}
	c.programs = func(config Config) (programs, error) { return c.at(config.Name).ltfs, nil }
	c.finishLeftover = func(context.Context, string) error { return nil }
	return c
}

func (c *computer) must(err error) {
	c.t.Helper()
	if err != nil {
		c.t.Fatal(err)
	}
}

func (c *computer) kernelDir(path ...string) string {
	return filepath.Join(append([]string{c.root, "sys"}, path...)...)
}

// at returns what is behind a device file, or nil.
func (c *computer) at(path string) *unit {
	number, _ := os.ReadFile(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.devices[string(number)]
}

// plug connects a unit under a name such as "sg1", in place of the one that had it.
func (c *computer) plug(name string, u *unit) {
	c.t.Helper()
	c.unplug(name)
	number := "21:" + strings.TrimPrefix(name, "sg")
	device := c.kernelDir("devices", "pci0000:00", "host"+u.place[:1], u.place)
	generic := filepath.Join(device, "scsi_generic", name)
	c.must(os.MkdirAll(generic, 0o755))
	files := map[string]string{
		filepath.Join(generic, "dev"): number + "\n", filepath.Join(device, "type"): u.kind + "\n",
		filepath.Join(device, "vendor"): "HP      \n", filepath.Join(device, "model"): string(padded(u.product, 16, ' ')) + "\n",
		filepath.Join(device, "rev"): "Z64D\n", filepath.Join(device, "vpd_pg80"): string(serialPage(u.serial)),
		filepath.Join(c.root, "dev", name): number,
	}
	if u.silent {
		delete(files, filepath.Join(device, "vpd_pg80"))
	}
	for path, content := range files {
		c.must(os.WriteFile(path, []byte(content), 0o644))
	}
	c.must(os.Symlink(filepath.Join("..", "..", "..", u.place), filepath.Join(generic, "device")))
	c.must(os.Symlink(generic, c.kernelDir("class", "scsi_generic", name)))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.devices[number] = u
}

// unplug takes away what has this name, if there is anything.
func (c *computer) unplug(name string) {
	c.t.Helper()
	link := c.kernelDir("class", "scsi_generic", name)
	device, err := filepath.EvalSymlinks(filepath.Join(link, "device"))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	c.must(err)
	c.must(errors.Join(os.Remove(link), os.RemoveAll(device), os.Remove(filepath.Join(c.root, "dev", name))))
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.devices, "21:"+strings.TrimPrefix(name, "sg"))
}

// swap gives two units new names at once.
func (c *computer) swap(first string, u *unit, second string, v *unit) {
	c.t.Helper()
	c.unplug(first)
	c.unplug(second)
	c.plug(first, u)
	c.plug(second, v)
}

// look returns the drives by their serial number.
func (c *computer) look() map[string]*Drive {
	c.t.Helper()
	list, err := c.find(c.t.Context())
	c.must(err)
	found := map[string]*Drive{}
	devices := map[string]bool{}
	for _, d := range list {
		i := d.Info()
		if _, no := d.(refused); no {
			continue
		}
		if found[i.Serial] != nil || devices[i.Device] {
			c.t.Errorf("two drives for %+v", i)
		}
		found[i.Serial], devices[i.Device] = d.(*Drive), true
	}
	return found
}

// want checks which drives there are, such as "HU1 sg1".
func (c *computer) want(what string, want ...string) map[string]*Drive {
	c.t.Helper()
	found := c.look()
	var got []string
	for serial, d := range found {
		got = append(got, serial+" "+filepath.Base(d.info.Device))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		c.t.Errorf("%s: found %q, want %q\n%s", what, got, want, c.logs)
	}
	return found
}

// history returns whose device was opened since the last call, and the commands.
func (c *computer) history() (opened []string, sent []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	opened, sent = c.opened, c.sent
	c.opened, c.sent = nil, nil
	return opened, sent
}

func (c *computer) wantStatus(d *Drive, want error) tape.Status {
	c.t.Helper()
	st, err := d.Status(c.t.Context())
	if !errors.Is(err, want) {
		c.t.Errorf("Status of %s = %v, want %v", d.info.Serial, err, want)
	}
	return st
}

// TestOnlyTapeDrivesAreOpened has a computer with everything that a NAS can have. Opening
// one of the others fails the test.
func TestOnlyTapeDrivesAreOpened(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	c.plug("sg0", other("0", "Disk", "0:0:0:0"))
	c.plug("sg1", newUnit("HU1", "1:0:0:0"))
	c.plug("sg2", other("8", "MSL G3 Series", "1:0:0:1"))
	c.plug("sg3", other("13", "Enclosure", "0:0:8:0"))
	c.plug("sg4", other("1", "DAT160", "2:0:0:0"))
	c.plug("sg5", other("1", "Ultrium 4-SCSI", "2:0:1:0"))
	// Even if it calls itself a drive.
	c.plug("sg6", other("0", "Ultrium 5-SCSI", "0:0:1:0"))

	got := c.want("at first", "HU1 sg1")["HU1"]
	want := tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 5-SCSI", Firmware: "Z64D",
		Device: filepath.Join(c.root, "dev", "sg1"), Generation: 5}
	if got.Info() != want {
		t.Errorf("Info = %+v, want %+v", got.Info(), want)
	}
	if opened, sent := c.history(); !slices.Equal(opened, []string{"HU1"}) || !bytes.Equal(sent, []byte{0x12, 0x12}) {
		t.Errorf("opened %q and sent % X, want nothing but INQUIRY", opened, sent)
	}
	for range 100 {
		if again := c.want("again", "HU1 sg1")["HU1"]; again != got {
			t.Fatal("the same drive is another tape.Drive")
		}
	}
	if opened, _ := c.history(); len(opened) != 0 {
		t.Errorf("looking again opened %q", opened)
	}
	if c.wantStatus(got, nil).Tape.Cartridge != "TAPE-HU1" {
		t.Error("the tape in the drive is another one")
	}
	// The two that tapeshelf cannot use are listed, so that the user learns why.
	list, err := c.find(t.Context())
	c.must(err)
	for device, want := range map[string]string{
		"sg4": "This is no LTO drive that tapeshelf knows.",
		"sg5": "This is an LTO-4 drive. tapeshelf keeps everything in LTFS, which needs LTO-5 or newer.",
	} {
		i := slices.IndexFunc(list, func(d tape.Drive) bool { return filepath.Base(d.Info().Device) == device })
		if i < 0 {
			t.Errorf("%s is not listed", device)
			continue
		}
		if why := tape.Refusal(list[i].Info(), nil); !strings.HasPrefix(why, want) || c.logs.count(want) != 1 {
			t.Errorf("%s: %q, and it is in the log %d times, want once", device, why, c.logs.count(want))
		}
		for what, err := range map[string]error{
			"Format": list[i].Format(t.Context(), options), "Erase": list[i].Erase(t.Context(), "X"), "Eject": list[i].Eject(), "Load": list[i].Load(t.Context()),
		} {
			if !errors.Is(err, tape.ErrGeneration) {
				t.Errorf("%s of %s = %v", what, device, err)
			}
		}
	}
	if opened, _ := c.history(); slices.Contains(opened, "OTHER") {
		t.Error("a drive that cannot be used was opened")
	}
}

// TestScsiFixtures reads what the kernel shows of the answers in the fixtures.
func TestScsiFixtures(t *testing.T) {
	page := func(name string) []byte {
		x, err := scsi.ReadExchange(filepath.Join("..", "scsi", "testdata", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return x.Data
	}
	for _, tt := range []struct {
		inquiry, serial string
		want            tape.DriveInfo // Generation 0: no tape drive
	}{
		{"inquiry-hp-lto5", "serial-hp-lto5", tape.DriveInfo{Serial: "HU0000TEST", Vendor: "HP", Model: "Ultrium 5-SCSI", Firmware: "Z64D", Generation: 5}},
		{"inquiry-hpe-lto9", "serial-hpe-lto9", tape.DriveInfo{Generation: 9}},
		{"inquiry-disk", "", tape.DriveInfo{}},
	} {
		c := newComputer(t, config.AnyDrive)
		c.plug("sg1", newUnit("X", "1:0:0:0"))
		b := page(tt.inquiry)
		files := map[string]string{"type": string('0' + rune(b[0]&0x1F)), "vendor": string(b[8:16]), "model": string(b[16:32]), "rev": string(b[32:36])}
		if tt.serial != "" {
			files["vpd_pg80"] = string(page(tt.serial))
		}
		for name, content := range files {
			c.must(os.WriteFile(c.kernelDir("class", "scsi_generic", "sg1", "device", name), []byte(content), 0o644))
		}
		found, err := c.kernel.tapes()
		c.must(err)
		if tt.want.Generation == 0 {
			if len(found) != 0 {
				t.Errorf("%s: found %+v", tt.inquiry, found)
			}
			continue
		}
		if len(found) != 1 || found[0].info.Generation != tt.want.Generation || found[0].info.Serial == "" ||
			tt.want.Serial != "" && found[0].info != tt.want {
			t.Errorf("%s: found %+v, want %+v", tt.inquiry, found, tt.want)
		}
	}
}

func TestSwappedNames(t *testing.T) {
	for _, silent := range []bool{false, true} {
		c := newComputer(t, config.AnyDrive)
		one, two := newUnit("HU1", "1:0:0:0"), newUnit("HU2", "1:0:1:0")
		one.silent, two.silent = silent, silent
		c.plug("sg1", one)
		c.plug("sg2", two)
		before := c.want("at first", "HU1 sg1", "HU2 sg2")
		c.swap("sg1", two, "sg2", one)
		// Before anybody has looked: neither speaks for the other.
		for _, d := range before {
			c.wantStatus(d, tape.ErrDriveGone)
			if err := d.Format(t.Context(), options); !errors.Is(err, tape.ErrDriveGone) {
				t.Errorf("Format = %v", err)
			}
		}
		c.want("after the swap", "HU1 sg2", "HU2 sg1")
		c.want("later", "HU1 sg2", "HU2 sg1")
		for serial, d := range c.look() {
			if got := c.wantStatus(d, nil).Tape.Cartridge; got != "TAPE-"+serial {
				t.Errorf("%s has the tape %s", serial, got)
			}
			c.wantStatus(before[serial], tape.ErrDriveGone) // for ever
			if err := before[serial].Eject(); !errors.Is(err, tape.ErrDriveGone) {
				t.Errorf("Eject of the old drive = %v", err)
			}
		}
	}
}

// TestDriveInUseKeepsItsDevice swaps the names while a volume is mounted.
func TestDriveInUseKeepsItsDevice(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	one, two := newUnit("HU1", "1:0:0:0"), newUnit("HU2", "1:0:1:0")
	c.plug("sg1", one)
	c.plug("sg2", two)
	before := c.want("at first", "HU1 sg1", "HU2 sg2")
	d := before["HU1"]
	c.must(d.Format(t.Context(), options))
	v, err := d.Mount(t.Context(), tape.ReadWrite)
	c.must(err)
	c.history()

	if c.want("while a volume is mounted", "HU1 sg1", "HU2 sg2")["HU1"] != d {
		t.Error("the drive in use is another tape.Drive")
	}
	c.swap("sg1", two, "sg2", one)
	// sg1 still belongs to the mounted volume, and sg2 is HU1, which has a Drive already.
	if c.want("swapped", "HU1 sg1")["HU1"] != d {
		t.Error("the drive in use is another tape.Drive")
	}
	if opened, _ := c.history(); len(opened) != 0 {
		t.Errorf("%q was opened while a job has the name", opened)
	}
	v.Unmount()
	if opened, _ := c.history(); len(opened) != 0 {
		t.Errorf("the end of the job has opened %q, which has its name now", opened)
	}
	after := c.want("after the job", "HU1 sg2", "HU2 sg1")
	if after["HU1"] == d {
		t.Error("a tape.Drive has changed its name")
	}
	c.wantStatus(after["HU1"], nil)
	c.wantStatus(after["HU2"], nil)
}

// TestDriveVanishesDuringAJob switches a drive off and on again, and then it has another
// name, and a disk has the old one.
func TestDriveVanishesDuringAJob(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	u := newUnit("HU1", "1:0:0:0")
	c.plug("sg1", u)
	d := c.want("at first", "HU1 sg1")["HU1"]
	c.must(d.Format(t.Context(), options))
	v, err := d.Mount(t.Context(), tape.ReadWrite)
	c.must(err)

	c.unplug("sg1")
	if c.want("gone", "HU1 sg1")["HU1"] != d {
		t.Error("the drive in use is another tape.Drive")
	}
	c.plug("sg1", other("0", "Disk", "0:0:0:0"))
	c.plug("sg4", u)
	if c.want("back", "HU1 sg1")["HU1"] != d {
		t.Error("the drive in use is another tape.Drive")
	}
	v.Unmount()
	if _, err := d.Mount(t.Context(), tape.ReadWrite); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Mount with the old name = %v", err)
	}
	c.wantStatus(c.want("after the job", "HU1 sg4")["HU1"], nil)
}

// TestDiskGetsTheNameOfADrive is about the time between two looks.
func TestDiskGetsTheNameOfADrive(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	c.plug("sg1", newUnit("HU1", "1:0:0:0"))
	d := c.want("at first", "HU1 sg1")["HU1"]
	c.wantStatus(d, nil)
	c.plug("sg1", other("0", "Disk", "0:0:0:0"))
	c.wantStatus(d, tape.ErrDriveGone)
	if err := d.Format(t.Context(), options); !errors.Is(err, tape.ErrDriveGone) {
		t.Errorf("Format = %v", err)
	}
	c.want("later")
}

// TestWhileItIsAsked has a look at the drive that takes its time.
func TestWhileItIsAsked(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	u := newUnit("HU1", "1:0:0:0")
	c.plug("sg1", u)
	d := c.want("at first", "HU1 sg1")["HU1"]
	c.must(d.take(t.Context()))
	c.unplug("sg1")
	c.plug("sg2", u)
	if c.want("while it is asked", "HU1 sg1")["HU1"] != d {
		t.Error("another tape.Drive although the old one is at work")
	}
	d.release()
	c.want("after that", "HU1 sg2")
}

func TestSerialNumbers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer(t, config.AnyDrive)
		// Two with the same number, such as one drive with two cables.
		c.plug("sg1", newUnit("HU1", "1:0:0:0"))
		c.want("one", "HU1 sg1")
		c.plug("sg0", newUnit("HU1", "0:0:0:0"))
		for range 3 {
			c.want("the known one stays", "HU1 sg1")
		}
		if n := c.logs.count("the same serial number"); n != 1 {
			t.Errorf("the log says it %d times, want once", n)
		}
		c.unplug("sg1")
		c.want("the other one is left", "HU1 sg0")
		c.unplug("sg0")
		c.want("none")
		c.plug("sg7", newUnit("HU1", "1:0:0:0"))
		c.plug("sg8", newUnit("HU1", "0:0:0:0"))
		c.want("both at once", "HU1 sg7")
		c.unplug("sg7")
		c.unplug("sg8")

		// One that cannot be told from others, whoever says so.
		for i, serial := range []string{"", " ", "..", "a/b", "a,b"} {
			for _, silent := range []bool{false, true} {
				u := newUnit(serial, "2:0:0:0")
				u.silent = silent
				c.plug("sg1", u)
				for range 2 {
					c.want("the serial number " + serial)
				}
				c.unplug("sg1")
				c.want("unplugged")
			}
			if n := c.logs.count("could not be told from other drives"); n != 2*(i+1) {
				t.Errorf("after the serial number %q, the log has %d warnings, want one for each drive", serial, n)
			}
		}

		// The kernel does not know it, so the drive itself is asked, once.
		u := newUnit("HU9", "3:0:0:0")
		u.silent = true
		c.plug("sg9", u)
		c.history()
		d := c.want("a silent kernel", "HU9 sg9")["HU9"]
		c.want("a silent kernel", "HU9 sg9")
		if opened, sent := c.history(); len(opened) != 1 || !bytes.Equal(sent, []byte{0x12, 0x12}) {
			t.Errorf("opened %q and sent % X", opened, sent)
		}
		c.wantStatus(d, nil)
		// Another drive, at once at the same place. Nothing but the drive can tell.
		next := newUnit("HU10", "3:0:0:0")
		next.silent = true
		c.plug("sg9", next)
		c.history()
		c.wantStatus(d, tape.ErrDriveGone)
		if _, sent := c.history(); !bytes.Equal(sent, []byte{0x12, 0x12}) {
			t.Errorf("the other drive got the commands % X", sent)
		}
		c.want("the other drive", "HU10 sg9")

		// While somebody uses the drive, it is not asked.
		d = c.look()["HU10"]
		c.must(d.Format(t.Context(), options))
		v, err := d.Mount(t.Context(), tape.ReadWrite)
		c.must(err)
		u.place = "3:0:1:0"
		c.plug("sg9", u)
		c.history()
		if c.want("in use", "HU10 sg9")["HU10"] != d {
			t.Error("the drive in use is another tape.Drive")
		}
		if opened, _ := c.history(); len(opened) != 0 {
			t.Errorf("opened %q", opened)
		}
		v.Unmount()
		c.want("after the job", "HU9 sg9")
	})
}

// TestKernelAndDriveDisagree: the name went to another drive between sysfs and INQUIRY.
func TestKernelAndDriveDisagree(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	u := newUnit("HU1", "1:0:0:0")
	c.plug("sg1", u)
	u.serial = "HU2"
	c.want("disagree")
	u.serial = "HU1"
	c.want("agree", "HU1 sg1")
}

// TestContainerWithoutTheDevice has what a wrong compose.yml causes. Each is in the log
// once, with what to do.
func TestContainerWithoutTheDevice(t *testing.T) {
	for name, tt := range map[string]struct {
		device        string
		change        func(c *computer)
		reason, fixes string
		repair        func(c *computer)
	}{
		"no device file": {config.AnyDrive, func(c *computer) { c.must(os.Remove(filepath.Join(c.root, "dev", "sg1"))) },
			"this container does not have", "all of /dev as a volume",
			func(c *computer) { c.must(os.WriteFile(filepath.Join(c.root, "dev", "sg1"), []byte("21:1"), 0o644)) }},
		"the file of a disk": {config.AnyDrive, func(c *computer) {
			c.plug("sg0", other("0", "Disk", "0:0:0:0"))
			c.must(os.WriteFile(filepath.Join(c.root, "dev", "sg1"), []byte("21:0"), 0o644))
		}, "is another device", "all of /dev as a volume",
			func(c *computer) { c.must(os.WriteFile(filepath.Join(c.root, "dev", "sg1"), []byte("21:1"), 0o644)) }},
		"no permission": {config.AnyDrive, func(c *computer) { c.denied = true },
			"no permission", "c 21:* rmw", func(c *computer) { c.denied = false }},
		"no drive": {config.AnyDrive, func(c *computer) { c.unplug("sg1") },
			"is the drive switched on", "", func(c *computer) { c.plug("sg1", newUnit("HU1", "1:0:0:0")) }},
		"no module": {config.AnyDrive, func(c *computer) {
			c.must(os.Rename(c.kernelDir("class", "scsi_generic"), c.kernelDir("away")))
		}, "modprobe sg", "", func(c *computer) {
			c.must(os.Rename(c.kernelDir("away"), c.kernelDir("class", "scsi_generic")))
		}},
		"one device that is not there": {"/dev/sg1", func(c *computer) { c.unplug("sg1") },
			"no such file", "", func(c *computer) { c.plug("sg1", newUnit("HU1", "1:0:0:0")) }},
		"one device that is a disk": {"/dev/sg1", func(c *computer) { c.plug("sg1", other("0", "Disk", "0:0:0:0")) },
			"there is no tape drive behind it", "", func(c *computer) { c.plug("sg1", newUnit("HU1", "1:0:0:0")) }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newComputer(t, tt.device)
				c.plug("sg1", newUnit("HU1", "1:0:0:0"))
				tt.change(c)
				for range 100 {
					c.want("with the fault")
					time.Sleep(5 * time.Second)
				}
				if c.logs.count("level=WARN") != 1 || c.logs.count(tt.reason) != 1 || c.logs.count(tt.fixes) == 0 {
					t.Errorf("want one warning with %q and %q, got\n%s", tt.reason, tt.fixes, c.logs)
				}
				tt.repair(c)
				time.Sleep(probeEvery)
				c.wantStatus(c.want("repaired", "HU1 sg1")["HU1"], nil)
			})
		})
	}
}

// TestNamedDevice uses one drive of two, also through a link such as those of udev.
func TestNamedDevice(t *testing.T) {
	c := newComputer(t, "/dev/by-id")
	u := newUnit("HU1", "1:0:0:0")
	c.plug("sg0", newUnit("HU0", "0:0:0:0"))
	c.plug("sg1", u)
	link := filepath.Join(c.root, "dev", "by-id")
	c.must(os.Symlink("sg1", link))
	d := c.want("named", "HU1 by-id")["HU1"]
	c.wantStatus(d, nil)
	// The link follows the drive, so nothing has changed.
	c.unplug("sg1")
	c.plug("sg5", u)
	c.must(errors.Join(os.Remove(link), os.Symlink("sg5", link)))
	if c.want("moved", "HU1 by-id")["HU1"] != d {
		t.Error("the same drive under the same name is another tape.Drive")
	}
	c.wantStatus(d, nil)
	for _, serial := range slices.Collect(maps.Keys(c.drives)) {
		if serial == "HU0" {
			t.Error("the drive that was not named is used")
		}
	}
}

// TestOccupiedDrive is there although another program has the device.
func TestOccupiedDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer(t, config.AnyDrive)
		u := newUnit("HU1", "1:0:0:0")
		u.busy = true
		c.plug("sg1", u)
		d := c.want("occupied", "HU1 sg1")["HU1"]
		c.wantStatus(d, tape.ErrBusy)
		u.set(func() { u.busy = false })
		c.wantStatus(d, nil)

		silent := newUnit("HU2", "2:0:0:0")
		silent.silent, silent.busy = true, true
		c.plug("sg2", silent)
		c.want("occupied, and nobody knows who it is", "HU1 sg1")
		if c.logs.count("another program uses it") != 1 {
			t.Errorf("the log does not say why:\n%s", c.logs)
		}
		silent.set(func() { silent.busy = false })
		time.Sleep(probeEvery)
		c.want("free", "HU1 sg1", "HU2 sg2")
	})
}

// TestHangingDrive does not hold up the end of the program, nor is it asked all the time.
func TestHangingDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer(t, config.AnyDrive)
		c.plug("sg1", newUnit("HU1", "1:0:0:0"))
		var asked atomic.Int32
		c.open = func(string, bool) (*scsi.Device, error) {
			asked.Add(1)
			time.Sleep(time.Minute)
			return nil, &scsi.Error{Op: "open", Kind: scsi.ErrTimeout}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := c.find(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("find = %v", err)
		}
		time.Sleep(time.Hour)
		asked.Store(0)
		for begun := time.Now(); time.Since(begun) < 10*time.Minute; time.Sleep(5 * time.Second) {
			c.want("a drive that hangs")
		}
		if n := asked.Load(); n > 10 {
			t.Errorf("asked %d times in ten minutes", n)
		}
	})
}

// TestLeftoverOfOneDrive has an LTFS that does not end, and another drive that must not wait for it.
func TestLeftoverOfOneDrive(t *testing.T) {
	for _, silent := range []bool{false, true} {
		t.Run(fmt.Sprint("silent ", silent), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newComputer(t, config.AnyDrive)
				stuck := newUnit("HU1", "1:0:0:0")
				stuck.silent = silent
				c.plug("sg1", stuck)
				c.plug("sg2", newUnit("HU2", "2:0:0:0"))
				for _, name := range []string{"HU1", "HU2"} {
					c.must(os.MkdirAll(filepath.Join(c.stateDir, name), 0o755))
				}
				stuck.set(func() { stuck.busy = true }) // the old LTFS has the device
				ended := make(chan struct{})
				var byFinder atomic.Int32
				c.finishLeftover = func(_ context.Context, dir string) error {
					if filepath.Base(dir) != "HU1" {
						t.Errorf("the finder ends what is left of %s, which has a Drive", dir)
					}
					byFinder.Add(1)
					<-ended
					return nil
				}
				stuck.ltfs.on(func(what string) error {
					if what == "leftover" {
						<-ended
					}
					return nil
				})

				begun := time.Now()
				var found map[string]*Drive
				if silent {
					found = c.want("while the old LTFS runs", "HU2 sg2")
				} else {
					found = c.want("while the old LTFS runs", "HU1 sg1", "HU2 sg2")
				}
				if took := time.Since(begun); took > leftoverWait {
					t.Errorf("the first look took %v", took)
				}
				if _, err := found["HU2"].Status(t.Context()); err != nil {
					t.Errorf("the other drive: %v", err)
				}
				if !silent {
					// It waits for its own LTFS, and for nothing else.
					ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
					defer cancel()
					if _, err := found["HU1"].Status(ctx); !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("the drive with the old LTFS: %v", err)
					}
				}
				stuck.set(func() { stuck.busy = false })
				close(ended)
				time.Sleep(probeEvery)
				synctest.Wait()
				found = c.want("after its end", "HU1 sg1", "HU2 sg2")
				if _, err := found["HU1"].Status(t.Context()); err != nil {
					t.Errorf("after its end: %v", err)
				}
				if n := byFinder.Load(); n != 0 && !silent || n != 1 && silent {
					t.Errorf("the finder has ended the old LTFS %d times", n)
				}
			})
		})
	}
}

// TestLeftoverOfADriveThatIsNotThere is tried again until it has ended, and never after that: an LTFS
// in that folder is one of this process then.
func TestLeftoverOfADriveThatIsNotThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer(t, config.AnyDrive)
		c.plug("sg1", newUnit("HU1", "1:0:0:0"))
		for _, name := range []string{"HU1", "HU0"} {
			c.must(os.MkdirAll(filepath.Join(c.stateDir, name), 0o755))
		}
		var mu sync.Mutex
		var finished []string
		c.finishLeftover = func(_ context.Context, dir string) error {
			mu.Lock()
			defer mu.Unlock()
			finished = append(finished, filepath.Base(dir))
			if len(finished) == 1 {
				return tape.ErrBusy
			}
			return ErrIndexNotWritten
		}
		c.want("at once", "HU1 sg1")
		synctest.Wait()
		c.plug("sg0", newUnit("HU0", "2:0:0:0"))
		c.want("when it has ended", "HU0 sg0", "HU1 sg1")
		c.unplug("sg0")
		c.unplug("sg1")
		c.want("without them")
		synctest.Wait()
		if want := []string{"HU0", "HU0"}; !slices.Equal(finished, want) {
			t.Errorf("finished %q, want %q", finished, want)
		}
	})
}

// TestUnreadableKernel: an error says nothing about the drives.
func TestUnreadableKernel(t *testing.T) {
	c := newComputer(t, config.AnyDrive)
	c.plug("sg1", newUnit("HU1", "1:0:0:0"))
	c.want("at first", "HU1 sg1")
	class := c.kernelDir("class", "scsi_generic")
	c.must(os.Rename(class, class+"-away"))
	c.must(os.WriteFile(class, nil, 0o644))
	if found, err := c.find(t.Context()); err == nil {
		t.Errorf("find = %v without an error", found)
	}
}

// TestDiscover uses the real /sys, where a developer has no tape drive. Then it opens
// nothing.
func TestDiscover(t *testing.T) {
	dir := t.TempDir()
	for _, device := range []string{filepath.Join(dir, "sg1"), "/dev/null"} {
		found, err := Discover(device, filepath.Join(dir, "state"), slog.New(slog.DiscardHandler))(t.Context())
		if len(found) != 0 || err != nil {
			t.Errorf("%s: %v, %v", device, found, err)
		}
	}
}

// TestRegistryWithRealDrives is the whole way from sysfs to what the user sees.
func TestRegistryWithRealDrives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer(t, config.AnyDrive)
		old := newUnit("HU1", "1:0:0:0")
		c.plug("sg1", old)
		ctx, cancel := context.WithCancel(t.Context())
		registry, err := drives.Open(ctx, slog.New(slog.NewTextHandler(c.logs, nil)), storetest.New(t), events.New(), c.find)
		c.must(err)
		done := make(chan struct{})
		go func() { registry.Run(ctx); close(done) }()
		defer func() { cancel(); <-done }()
		want := func(what string, want ...string) {
			t.Helper()
			time.Sleep(time.Minute)
			synctest.Wait()
			var got []string
			for _, d := range registry.List() {
				got = append(got, d.Serial+" "+filepath.Base(d.Device)+" "+string(d.State))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: %q, want %q", what, got, want)
			}
		}
		want("the first drive", "HU1 sg1 idle")

		// A quiet hour: one question in ten seconds, each with one command, and the details
		// every five minutes.
		c.history()
		time.Sleep(time.Hour)
		synctest.Wait()
		opened, sent := c.history()
		if len(opened) < 355 || len(opened) > 365 || len(sent) > len(opened)+6*13 {
			t.Errorf("in an hour, the drive was opened %d times and got %d commands", len(opened), len(sent))
		}

		added := newUnit("CZ2", "1:0:1:0")
		c.plug("sg2", added)
		want("a second one is plugged in", "HU1 sg1 idle", "CZ2 sg2 new")
		c.unplug("sg1")
		want("the first one is unplugged", "HU1 sg1 gone", "CZ2 sg2 new")
		c.plug("sg3", old)
		want("it comes back", "HU1 sg3 idle", "CZ2 sg2 new")
		c.swap("sg2", old, "sg3", added)
		want("they swap their names", "HU1 sg2 idle", "CZ2 sg3 new")

		old.set(func() { old.gone = true })
		want("switched off, but still in sysfs", "HU1 sg2 gone", "CZ2 sg3 new")
		old.set(func() { old.gone = false })
		want("switched on", "HU1 sg2 idle", "CZ2 sg3 new")

		// Cleaning: the request, the cartridge, the date.
		old.set(func() { old.alerts = []int{20} })
		time.Sleep(refreshEvery)
		want("asks for cleaning", "HU1 sg2 needs_cleaning", "CZ2 sg3 new")
		if d, err := registry.Get("HU1"); err != nil || !d.WantsCleaning() || !d.CleanedAt.IsZero() {
			t.Errorf("%+v, %v", d, err)
		}
		old.set(func() { old.state = cleaning })
		want("is being cleaned", "HU1 sg2 busy", "CZ2 sg3 new")
		old.set(func() { old.state, old.reel, old.alerts = sense{}, nil, nil; old.cleanings++ })
		want("clean", "HU1 sg2 idle", "CZ2 sg3 new")
		if d, err := registry.Get("HU1"); err != nil || d.WantsCleaning() || time.Since(d.CleanedAt) > 2*time.Minute {
			t.Errorf("%+v, %v", d, err)
		}
	})
}
