package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// drive is a tape drive with all the device files that lead to it. The names come
// from the kernel, so a user cannot point one of them at a disk.
type drive struct {
	SG  string `json:"sg"`            // /dev/sg1
	NST string `json:"nst,omitempty"` // /dev/nst0
	BSG string `json:"bsg,omitempty"` // /dev/bsg/1:0:0:0
	// BSGNumber is the major and minor number of BSG, for device_cgroup_rules.
	BSGNumber string `json:"bsg_number,omitempty"`
	// Timeout is how long Linux waits for a command of the st driver.
	Timeout string `json:"timeout_seconds,omitempty"`
}

// findDrives lists the devices that the kernel calls tape drives (SCSI type 1).
// Disks have type 0, and tape libraries type 8.
func (l *lab) findDrives() ([]drive, error) {
	types, err := filepath.Glob(filepath.Join(l.sys, "class/scsi_generic/sg*/device/type"))
	if err != nil {
		return nil, err
	}
	var found []drive
	for _, file := range types {
		if content, err := os.ReadFile(file); err != nil || strings.TrimSpace(string(content)) != "1" {
			continue
		}
		device := filepath.Dir(file)
		d := drive{SG: filepath.Join(l.dev, filepath.Base(filepath.Dir(device)))}
		// nst0 has siblings such as nst0a, which only differ in the density.
		if nodes, _ := filepath.Glob(filepath.Join(device, "scsi_tape/nst*[0-9]")); len(nodes) > 0 {
			d.NST = filepath.Join(l.dev, filepath.Base(nodes[0]))
		}
		if nodes, _ := filepath.Glob(filepath.Join(device, "bsg/*")); len(nodes) > 0 {
			d.BSG = filepath.Join(l.dev, "bsg", filepath.Base(nodes[0]))
			number, _ := os.ReadFile(filepath.Join(nodes[0], "dev"))
			d.BSGNumber = strings.TrimSpace(string(number))
		}
		timeout, _ := os.ReadFile(filepath.Join(device, "timeout"))
		d.Timeout = strings.TrimSpace(string(timeout))
		found = append(found, d)
	}
	return found, nil
}

// pickDrive returns the drive with this /dev/sg* name, or the only one.
func (l *lab) pickDrive(name string) (drive, error) {
	all, err := l.findDrives()
	if err != nil {
		return drive{}, err
	}
	if name == "" {
		switch len(all) {
		case 1:
			return all[0], nil
		case 0:
			return drive{}, errors.New("no tape drive found. Switch the drive on, and load the kernel module on the NAS with `modprobe sg`. To try the command without a drive, use --dir")
		}
		return drive{}, fmt.Errorf("there are %d tape drives; choose one with --drive, such as --drive %s", len(all), all[0].SG)
	}
	for _, d := range all {
		if d.SG == name {
			return d, nil
		}
	}
	return drive{}, fmt.Errorf("%s is not a tape drive; `tapeshelf lab probe` lists them", name)
}

// tapeIdentity says which tape is in the drive and what is on it. Serial and the
// names are private: they go to the terminal and not into a report.
type tapeIdentity struct {
	Drive     scsi.Identity
	Medium    scsi.Medium
	Cartridge scsi.Cartridge
	// Beginning is what the first block on the tape looks like.
	Beginning string
}

// readyWithin is how long a drive may take to load a tape, also after it was
// switched on with a tape inside.
const readyWithin = 10 * time.Minute

// waitReady waits until the tape can be used. The first commands after an insert
// or a restart only report that.
func waitReady(ctx context.Context, d *scsi.Device, say func(string, ...any)) error {
	said := false
	for start := time.Now(); ; {
		err := d.TestUnitReady()
		switch {
		case err == nil:
			return nil
		case errors.Is(err, scsi.ErrNoMedium):
			return errors.New("there is no tape in the drive. Insert one and run the command again")
		case errors.Is(err, scsi.ErrCleaningCartridge):
			return errors.New("the cartridge in the drive is a cleaning cartridge. Insert a data tape")
		case errors.Is(err, scsi.ErrUnitAttention): // news, such as a new tape; the next answer counts
		case !errors.Is(err, scsi.ErrBecomingReady) && !errors.Is(err, scsi.ErrBusy) && !errors.Is(err, scsi.ErrNotLoaded) && !errors.Is(err, scsi.ErrMoving):
			return fmt.Errorf("the drive is not ready: %w", err)
		case time.Since(start) > readyWithin:
			return fmt.Errorf("the tape is still not ready after %s: %w", readyWithin, err)
		}
		if !said && !errors.Is(err, scsi.ErrUnitAttention) {
			say("Waiting for the drive to start and to load the tape.")
			said = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// whenFree calls f again for some seconds while it fails because another program uses the
// drive. On a computer with a drive that is mostly the drive agent, or tapeshelf itself, which
// looks at each tape that is inserted.
func whenFree(ctx context.Context, say func(string, ...any), f func() error) error {
	var patience scsi.Patience
	said := false
	for {
		err := f()
		if !scsi.InUse(err) && !errors.Is(err, tape.ErrInUse) {
			return err
		}
		if !said {
			say("Another program uses the drive, for example tapeshelf itself, which looks at a new tape. Trying again for some seconds.")
			said = true
		}
		if !patience.Again(ctx) {
			return err
		}
	}
}

// openFree opens a device file as soon as no other program uses the drive.
func openFree(ctx context.Context, say func(string, ...any), open func(string) (*scsi.Device, error), path string) (dev *scsi.Device, err error) {
	err = whenFree(ctx, say, func() (err error) {
		dev, err = open(path)
		return err
	})
	return dev, err
}

// identifyTape reads who the tape in the drive is and what is on it, without
// changing it. It leaves the device closed, because LTFS needs it.
func (l *lab) identifyTape(ctx context.Context, d drive, say func(string, ...any)) (id tapeIdentity, err error) {
	dev, err := openFree(ctx, say, l.openSCSI, d.SG)
	if err != nil {
		return id, err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	if id.Drive, err = dev.Inquiry(); err != nil {
		return id, err
	}
	if !id.Drive.Tape {
		return id, fmt.Errorf("%s says that it is not a tape drive", d.SG)
	}
	if err := waitReady(ctx, dev, say); err != nil {
		return id, err
	}
	if id.Medium, err = dev.Medium(); err != nil {
		return id, err
	}
	if id.Cartridge, err = dev.Cartridge(0); err != nil {
		return id, err
	}
	id.Beginning = readBeginning(ctx, dev, say)
	return id, nil
}

// largestBlock is how much one command for /dev/nst* can carry on every computer. Many
// host adapters take 128 pieces of 4 KiB, and Linux refuses more with "device or resource
// busy". LTFS writes blocks of this size.
const largestBlock = 512 << 10

// blankTape is the beginning of a tape on which nothing was written.
const blankTape = "nothing, because the tape is blank"

// beginningLength is how much of the first block is read.
const beginningLength = 64 << 10

// readBeginning looks at the first block of the tape. The cartridge memory knows LTFS tapes, but
// a tape written by tar looks like a new one there. It sends its own commands, because /dev/nst*
// has the same input/output error for a blank tape, a tape that still moves and a bad one. Only
// the sense data of the drive tells them apart.
func readBeginning(ctx context.Context, dev *scsi.Device, say func(string, ...any)) string {
	what, err := lookAtBeginning(dev)
	if err != nil && waitReady(ctx, dev, say) == nil {
		// The first commands after an insertion can fail for reasons that pass.
		first := err
		what, err = lookAtBeginning(dev)
		if what == blankTape && errors.Is(first, scsi.ErrMedium) {
			err = first // only something that was written can be unreadable
		}
	}
	if err != nil {
		return fmt.Sprintf("not read, so there may be data on it: %v", err)
	}
	return what
}

// lookAtBeginning calls a tape blank only if the drive finds the end of the data at the beginning
// of every partition.
func lookAtBeginning(dev *scsi.Device) (string, error) {
	partitions, err := dev.Partitions()
	if err != nil {
		return "", err
	}
	for p := range partitions {
		if err := dev.Locate(uint8(p), 0); err != nil {
			return "", err
		}
		switch b, err := dev.ReadBlock(beginningLength); {
		case errors.Is(err, scsi.ErrEndOfData):
		case err != nil && !errors.Is(err, scsi.ErrFilemark):
			return "", err
		case p > 0:
			return fmt.Sprintf("nothing, but there is data in partition %d", p), nil
		default:
			return describeBeginning(b), nil
		}
	}
	return blankTape, nil
}

// describeBeginning says what the first block of a tape is, without its content. A file mark has
// none.
func describeBeginning(b []byte) string {
	switch {
	case len(b) == 0:
		return "a file mark, so there may be data after it"
	case bytes.HasPrefix(b, []byte("VOL1")) && bytes.Contains(b[:min(len(b), 80)], []byte("LTFS")):
		return "the label of an LTFS volume"
	case bytes.HasPrefix(b, []byte("VOL1")):
		return "the label of a backup program"
	case len(b) >= 262 && bytes.Equal(b[257:262], []byte("ustar")):
		return "a tar archive"
	case len(b) >= beginningLength:
		return "data of an unknown kind, in a block of 64 KiB or more"
	}
	return fmt.Sprintf("data of an unknown kind, in a block of %d bytes", len(b))
}

// describe tells a person what is on the tape.
func (id tapeIdentity) describe() string {
	c := id.Cartridge
	var b strings.Builder
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "  %-22s %s\n", name, value)
		}
	}
	line("cartridge serial", c.Serial)
	line("type", strings.TrimSpace(fmt.Sprintf("%s %s", c.Generation, c.Kind)))
	line("name of the volume", c.VolumeName)
	line("bar code", c.Barcode)
	line("written by", c.Application)
	line("beginning of the tape", id.Beginning)
	if c.CapacityMiB.Known && c.RemainingMiB.Known {
		line("free", fmt.Sprintf("%s of %s in the first partition", formatSize(int64(c.RemainingMiB.N)<<20/1e8*1e8), formatSize(int64(c.CapacityMiB.N)<<20/1e8*1e8)))
	}
	if c.WrittenMiB.Known {
		line("written in its life", formatSize(int64(c.WrittenMiB.N)<<20/1e8*1e8))
	}
	if c.LoadCount.Known {
		line("loaded", fmt.Sprintf("%d times", c.LoadCount.N))
	}
	if id.Medium.WriteProtected {
		line("write protection", "on")
	}
	return b.String()
}

// noPartitions has the generations that LTFS cannot format, because it needs
// partitions.
var noPartitions = map[scsi.Generation]bool{scsi.LTO1: true, scsi.LTO2: true, scsi.LTO3: true, scsi.LTO4: true}

// usable reports why a command must not write to this tape at all, or nil.
func (id tapeIdentity) usable() error {
	switch c := id.Cartridge; {
	case c.Kind != scsi.KindData:
		return fmt.Errorf("this is not a data tape (%q)", c.Kind)
	case id.Medium.WriteProtected:
		return errors.New("the tape is write-protected. If it may be erased, move the red tab on the cartridge")
	case noPartitions[c.Generation]:
		return fmt.Errorf("LTFS needs LTO-5 or newer, and this tape is %s", c.Generation)
	case c.Serial == "":
		return errors.New("the cartridge memory has no serial number, so the tape cannot be named. Use another tape")
	}
	return nil
}

// allowErase is the only way to the formatting of a tape. serial is what the user
// gave with --erase.
func allowErase(id tapeIdentity, serial string) error {
	if err := id.usable(); err != nil {
		return err
	}
	switch serial {
	case id.Cartridge.Serial:
		return nil
	case "":
		return fmt.Errorf("this command erases the tape. Nothing was changed. If everything on the tape shown above may go, run the command again with --erase %s", id.Cartridge.Serial)
	}
	return fmt.Errorf("the tape in the drive has the serial number %s, not %s. Nothing was changed", id.Cartridge.Serial, serial)
}

// allowAppend lets a command write to a tape without erasing it, if a lab command
// has formatted it.
func allowAppend(id tapeIdentity) error {
	if err := id.usable(); err != nil {
		return err
	}
	if id.Cartridge.VolumeName != volumeName {
		return fmt.Errorf("--append is only for a tape that a lab command has formatted, and the name of this one is not %q. Nothing was changed", volumeName)
	}
	return nil
}
