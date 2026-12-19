package ltfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

// kernelView is what Linux tells about SCSI devices without opening one. A NAS has many
// of them, and most are its disks. Opening one of those can already wake it up, so
// nothing is opened that is not a tape drive here.
//
// sysfs belongs to the computer and not to the container, so a container sees every
// device in it, also those that it was not given.
type kernelView struct {
	sys, dev string // "/sys" and "/dev"
	// number returns the numbers of the device behind a file, such as "21:1", without
	// opening it. They say which device it is. The name does not: a container can have
	// the file of one device under the name of another.
	number func(path string) (string, error)
}

var linux = kernelView{sys: "/sys", dev: "/dev", number: deviceNumber}

// tapeDevice is a tape drive in sysfs.
type tapeDevice struct {
	name   string // "sg1"
	number string // "21:1"
	// place is the address in the SCSI system, such as "1:0:0:0".
	place string
	// info has no Device, and no Serial if the kernel does not know it.
	info tape.DriveInfo
}

// errNoSG means that the kernel has no list of SCSI generic devices.
var errNoSG = errors.New("the kernel shows no SCSI generic devices; load its module on the computer itself with `modprobe sg`")

// peripheralTape is the type of a tape drive, "sequential access" in the standard. The
// changer of a tape library has another one, and so do disks.
const peripheralTape = "1"

// absent reports whether an error says that a device is not there, and not that it could
// not be looked for. A file in sysfs can still be opened for a moment when its device is
// gone.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENODEV) || errors.Is(err, errNoSG) || errors.Is(err, errNoTapeDrive)
}

// tapes lists the tape drives, in the order of their names. It leaves out one that
// disappears meanwhile.
func (k kernelView) tapes() ([]tapeDevice, error) {
	dir := filepath.Join(k.sys, "class", "scsi_generic")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoSG
	}
	if err != nil {
		return nil, err
	}
	var found []tapeDevice
	for _, e := range entries {
		d, err := readTape(dir, e.Name())
		if absent(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found = append(found, d)
	}
	// sg10 comes after sg9.
	slices.SortFunc(found, func(a, b tapeDevice) int {
		if len(a.name) != len(b.name) {
			return len(a.name) - len(b.name)
		}
		return strings.Compare(a.name, b.name)
	})
	return found, nil
}

// readTape fails with errNoTapeDrive for any other device.
func readTape(dir, name string) (tapeDevice, error) {
	device := filepath.Join(dir, name, "device")
	if kind, err := attributeFile(filepath.Join(device, "type")); err != nil {
		return tapeDevice{}, err
	} else if kind != peripheralTape {
		return tapeDevice{}, errNoTapeDrive
	}
	place, err := filepath.EvalSymlinks(device)
	if err != nil {
		return tapeDevice{}, err
	}
	d := tapeDevice{name: name, place: filepath.Base(place)}
	// The last three are from the answer to INQUIRY when the kernel found the device.
	for _, f := range []struct {
		value *string
		path  string
	}{
		{&d.number, filepath.Join(dir, name, "dev")},
		{&d.info.Vendor, filepath.Join(device, "vendor")},
		{&d.info.Model, filepath.Join(device, "model")},
		{&d.info.Firmware, filepath.Join(device, "rev")},
	} {
		if *f.value, err = attributeFile(f.path); err != nil {
			return tapeDevice{}, err
		}
	}
	d.info.Generation = generation(scsi.DriveGeneration(d.info.Model))
	page, err := os.ReadFile(filepath.Join(device, "vpd_pg80"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return tapeDevice{}, err
	}
	if err == nil {
		// A page that makes no sense is like none.
		d.info.Serial, _ = scsi.ParseSerial(page)
	}
	return d, nil
}

func attributeFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

// behind returns the tape drive to which a device file leads.
func (k kernelView) behind(path string) (tapeDevice, error) {
	number, err := k.number(path)
	if err != nil {
		return tapeDevice{}, err
	}
	all, err := k.tapes()
	if err != nil {
		return tapeDevice{}, err
	}
	for _, d := range all {
		if d.number == number {
			return d, nil
		}
	}
	return tapeDevice{}, errNoTapeDrive
}

var errNoTapeDrive = errors.New("there is no tape drive behind it")

func deviceNumber(path string) (string, error) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return "", &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR {
		return "", fmt.Errorf("%s: %w", path, errNoTapeDrive)
	}
	number := uint64(st.Rdev)
	return strconv.Itoa(int(unix.Major(number))) + ":" + strconv.Itoa(int(unix.Minor(number))), nil
}
