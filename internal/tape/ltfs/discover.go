package ltfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// Discover returns a source for drives.Registry. device is a device file, or
// config.AnyDrive for every tape drive of the computer. Each drive gets a folder below
// stateDir with its serial number.
//
// # What is opened
//
// sysfs says which devices are tape drives, of which generation and with which serial
// number. Only a tape drive that tapeshelf can use is opened. The first command is
// INQUIRY, which changes nothing and collects no error that is meant for others. After
// that, every time before a Drive opens its device, sysfs must still have this drive
// there: its name can belong to a disk by now.
//
// # Which Drive has which device
//
// A drive is its serial number. While nobody uses a Drive, it is replaced by another one
// as soon as its drive has another name, and ends when its drive is gone. One that is in
// use stays and keeps its device for itself. It fails with tape.ErrDriveGone if its drive
// is not there any more, so whoever uses it gives it back soon. Until then, another drive
// that has this name now has to wait. So there are never two Drives for one device or for
// one serial number.
//
// # What an earlier tapeshelf has left behind
//
// An LTFS that still runs keeps its device for itself, and nobody knows how long it needs to end. Only its
// own drive waits for that. If sysfs has the serial number, the Drive ends the old LTFS before it does
// anything else, and is busy so long. Otherwise the finder does it, and the drive is left out until then.
func Discover(device, stateDir string, log *slog.Logger) func(context.Context) ([]tape.Drive, error) {
	f := newFinder(device, stateDir, log)
	return f.find
}

type finder struct {
	device   string
	stateDir string
	log      *slog.Logger
	kernel   kernelView

	// These are others in tests.
	open           func(path string, writable bool) (*scsi.Device, error)
	programs       func(Config) (programs, error)
	finishLeftover func(ctx context.Context, stateDir string) error

	mu     sync.Mutex
	tidied bool // leftovers is complete
	// leftovers are the ends of what an earlier tapeshelf has left behind for drives that no Drive
	// looks after, by serial number. An entry goes when it has ended.
	leftovers map[string]*leftover
	drives    map[string]*Drive // by serial number
	// refused are the drives that the last look has left out because of their kind.
	refused []tape.Drive
	probes  map[string]probe  // by path: what INQUIRY has said
	said    map[string]string // by path, or "" for all: what the log has already
}

// leftover is an LTFS that an earlier tapeshelf may have left behind.
type leftover struct {
	ended chan error // gets the result of finishLeftover
	said  string     // the last error in the log
}

// probe is the answer of a device.
type probe struct {
	of     string // attached.identity
	serial string
	err    error
	at     time.Time
}

func newFinder(device, stateDir string, log *slog.Logger) *finder {
	f := &finder{device: device, stateDir: stateDir, log: log, kernel: linux, open: openDevice,
		leftovers: map[string]*leftover{}, drives: map[string]*Drive{}, probes: map[string]probe{}, said: map[string]string{}}
	f.programs = func(c Config) (programs, error) {
		d, err := New(c)
		if err != nil {
			return nil, err
		}
		return d, nil
	}
	f.finishLeftover = func(ctx context.Context, dir string) error {
		// Which device the old LTFS has does not matter for its end.
		d, err := New(Config{Name: "leftover", StateDir: dir, Log: log})
		if err != nil {
			return err
		}
		return d.FinishLeftover(ctx, filepath.Join(dir, mountDir))
	}
	return f
}

// attached is a tape drive with the file through which this process reaches it.
type attached struct {
	tapeDevice
	path string
	// identity is different when another device has taken over the path.
	identity string
}

func attach(d tapeDevice, path string) attached {
	return attached{d, path, d.number + " " + d.place + " " + d.info.Serial}
}

// find is the drives.Source.
func (f *finder) find(ctx context.Context) ([]tape.Drive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	devices, err := f.devices()
	if err != nil {
		return nil, err
	}
	if err := f.tidy(ctx, devices); err != nil {
		return nil, err
	}
	// Whoever comes back under an old name has to say again who it is.
	maps.DeleteFunc(f.probes, func(path string, p probe) bool {
		return !slices.ContainsFunc(devices, func(a attached) bool { return a.path == path && a.identity == p.of })
	})
	here := f.bySerial(ctx, devices)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for serial := range f.leftovers {
		if a, ok := here[serial]; ok {
			f.leaveOut(a, "a tape is still mounted from before the start", "")
			delete(here, serial)
		}
	}

	// First all that have to go, so that two drives can swap their names.
	claimed := map[string]bool{}
	for serial, d := range f.drives {
		if a, ok := here[serial]; (!ok || a.info != d.info) && d.retire() {
			delete(f.drives, serial)
			continue
		}
		claimed[d.info.Device] = true
	}
	for _, serial := range slices.Sorted(maps.Keys(here)) {
		if a := here[serial]; f.drives[serial] == nil && !claimed[a.path] {
			if err := f.add(ctx, a); err != nil {
				return nil, err
			}
		}
	}

	var list []tape.Drive
	for _, serial := range slices.Sorted(maps.Keys(f.drives)) {
		list = append(list, f.drives[serial])
	}
	return append(list, f.refused...), nil
}

// devices returns the tape drives that tapeshelf may use and can reach, and says in the
// log why it leaves out others.
func (f *finder) devices() ([]attached, error) {
	f.refused = nil
	if f.device != config.AnyDrive {
		d, err := f.kernel.behind(f.device)
		if err != nil && !absent(err) {
			return nil, fmt.Errorf("look for the tape drive: %w", err)
		}
		if err != nil {
			if f.say("", err.Error()) {
				f.log.Warn("the tape drive is not there; looking for it from time to time", "device", f.device, "reason", err)
			}
			return nil, nil
		}
		delete(f.said, "")
		return f.usable([]attached{attach(d, f.device)}), nil
	}
	all, err := f.kernel.tapes()
	if err != nil && !errors.Is(err, errNoSG) {
		return nil, fmt.Errorf("look for tape drives: %w", err)
	}
	// What comes back is news again.
	maps.DeleteFunc(f.said, func(path, _ string) bool {
		return path != "" && !slices.ContainsFunc(all, func(d tapeDevice) bool { return filepath.Join(f.kernel.dev, d.name) == path })
	})
	if len(all) == 0 {
		if f.say("", "none") {
			reason := "the kernel has found none; is the drive switched on and connected?"
			if err != nil {
				reason = err.Error()
			}
			f.log.Warn("there is no tape drive; looking for one from time to time", "reason", reason)
		}
		return nil, nil
	}
	delete(f.said, "")
	var reachable []attached
	for _, d := range all {
		a := attach(d, filepath.Join(f.kernel.dev, d.name))
		number, err := f.kernel.number(a.path)
		if err == nil && number == d.number {
			reachable = append(reachable, a)
			continue
		}
		reason := fmt.Sprintf("%s is another device", a.path)
		if errors.Is(err, fs.ErrNotExist) {
			reason = "this container does not have " + a.path
		} else if err != nil {
			reason = err.Error()
		}
		f.leaveOut(a, reason, "give the container all of /dev as a volume, as compose.yml does, and not single devices")
	}
	return f.usable(reachable), nil
}

// usable leaves out drives that LTFS cannot use, before anything opens them.
func (f *finder) usable(all []attached) []attached {
	return slices.DeleteFunc(all, func(a attached) bool {
		why := tape.Refusal(a.info, nil)
		if why != "" {
			f.leaveOut(a, why, "")
			a.info.Device = a.path
			f.refused = append(f.refused, refused{a.info})
		}
		return why != ""
	})
}

// bySerial finds out which drive is behind each device. If two devices have the same
// serial number, it takes the one that is in use already, or else the first.
func (f *finder) bySerial(ctx context.Context, devices []attached) map[string]attached {
	here := map[string]attached{}
	for _, a := range devices {
		serial, ok := a.info.Serial, true
		if serial == "" {
			serial, ok = f.askSerial(ctx, a)
		}
		if !ok {
			continue
		}
		a.info.Serial, a.info.Device = serial, a.path
		if !serialForPath.MatchString(serial) {
			f.leaveOut(a, fmt.Sprintf("its serial number is %q, so it could not be told from other drives", serial), "")
			continue
		}
		other, twice := here[serial]
		if !twice {
			here[serial] = a
			continue
		}
		if d := f.drives[serial]; d != nil && d.info.Device == a.path {
			a, other = other, a
			here[serial] = other
		}
		f.leaveOut(a, "it has the same serial number as "+other.path, "if it is one drive with two cables, unplug one of them; two such drives cannot be told apart")
	}
	return here
}

// A serial number becomes the name of a folder, and an option of LTFS has its path.
var serialForPath = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// askSerial asks a drive for its serial number if the kernel does not know it. It asks
// once, and again after the drive was gone, because another one may have its name then.
func (f *finder) askSerial(ctx context.Context, a attached) (string, bool) {
	for serial, d := range f.drives {
		if d.info.Device != a.path {
			continue
		}
		if p, asked := f.probes[a.path]; asked && p.of == a.identity && !d.isGone() {
			return serial, true
		}
		if !d.retire() {
			return "", false // somebody uses the device, or the one before it
		}
		delete(f.drives, serial)
		delete(f.probes, a.path)
		break
	}
	p := f.ask(ctx, a)
	if errors.Is(p.err, tape.ErrBusy) {
		f.leaveOut(a, "another program uses it, so its serial number cannot be read", "")
	}
	return p.serial, p.err == nil
}

// ask sends INQUIRY to a drive that no Drive has. It repeats a failure only from time to
// time.
func (f *finder) ask(ctx context.Context, a attached) probe {
	p, asked := f.probes[a.path]
	if asked && p.of == a.identity && (p.err == nil || time.Since(p.at) < probeEvery) {
		return p
	}
	p = probe{of: a.identity, at: time.Now()}
	p.serial, p.err = call(ctx, func() (string, error) { return f.inquire(a.path) })
	if ctx.Err() != nil {
		return p
	}
	f.probes[a.path] = p
	switch {
	case errors.Is(p.err, scsi.ErrPermission):
		f.leaveOut(a, p.err.Error(), `add "c 21:* rmw" to device_cgroup_rules, as in compose.yml`)
	case p.err != nil && !errors.Is(p.err, tape.ErrBusy):
		f.leaveOut(a, p.err.Error(), "")
	}
	return p
}

func (f *finder) inquire(path string) (string, error) {
	dev, err := f.open(path, false)
	if err != nil {
		return "", cmp.Or(deviceError(err), err)
	}
	defer dev.Close()
	id, err := dev.Inquiry()
	if err != nil {
		return "", cmp.Or(deviceError(err), err)
	}
	if !id.Tape {
		return "", fmt.Errorf("%s is no tape drive but %s %s", path, id.Vendor, id.Product)
	}
	return id.Serial, nil
}

// add makes the Drive of a device that nobody has, if the device answers as expected.
func (f *finder) add(ctx context.Context, a attached) error {
	p := f.ask(ctx, a)
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case errors.Is(p.err, tape.ErrBusy):
		// Another program has it. It is there nevertheless, and its Status says so.
	case p.err != nil:
		return nil
	case p.serial != a.info.Serial:
		delete(f.probes, a.path)
		f.leaveOut(a, fmt.Sprintf("the kernel says that its serial number is %q, and the drive says %q", a.info.Serial, p.serial), "")
		return nil
	}
	c := DriveConfig{Info: a.info, StateDir: filepath.Join(f.stateDir, a.info.Serial), Log: f.log}
	programs, err := f.programs(Config{Name: a.path, StateDir: c.StateDir, Log: f.log})
	if err != nil {
		return err
	}
	f.drives[a.info.Serial] = assemble(c, programs, f.opener(a.info))
	delete(f.said, a.path)
	f.log.Info("found a tape drive", "serial", a.info.Serial, "vendor", a.info.Vendor, "model", a.info.Model,
		"firmware", a.info.Firmware, "generation", a.info.Generation, "device", a.path, "address", a.place)
	return nil
}

// opener returns the function with which a Drive opens its device, each time only after it
// has made sure that the drive is still there.
func (f *finder) opener(info tape.DriveInfo) func(writable bool) (*scsi.Device, error) {
	gone := func(why any) error { return fmt.Errorf("%w: %s: %v", tape.ErrDriveGone, info.Device, why) }
	return func(writable bool) (*scsi.Device, error) {
		d, err := f.kernel.behind(info.Device)
		if absent(err) {
			return nil, gone(err)
		}
		if err != nil {
			return nil, fmt.Errorf("make sure that %s is still the drive: %w", info.Device, err)
		}
		if d.info.Serial != "" && d.info.Serial != info.Serial {
			return nil, gone("another tape drive has this name now")
		}
		dev, err := f.open(info.Device, writable)
		if err != nil || d.info.Serial != "" {
			return dev, err
		}
		// Only the drive itself can tell.
		id, err := dev.Inquiry()
		if err == nil && (!id.Tape || id.Serial != info.Serial) {
			err = gone("another device has this name now")
		}
		if err != nil {
			dev.Close()
			return nil, err
		}
		return dev, nil
	}
}

// say remembers a text for a path and reports whether it is news. The finder runs every
// few seconds, and the log needs each text once.
func (f *finder) say(path, text string) bool {
	if f.said[path] == text {
		return false
	}
	f.said[path] = text
	return true
}

func (f *finder) leaveOut(a attached, reason, advice string) {
	if !f.say(a.path, a.identity+reason) {
		return
	}
	args := []any{"device", a.path, "vendor", a.info.Vendor, "model", a.info.Model, "address", a.place, "reason", reason}
	if advice != "" {
		args = append(args, "advice", advice)
	}
	f.log.Warn("a tape drive is not used", args...)
}

// tidy ends what an earlier tapeshelf left behind for drives that are not attached, or whose serial number
// the kernel does not know. Every other Drive does it by itself; see Drive.tidy. What is left is decided
// once, at the first look: later, an LTFS in one of the folders can be one of this process.
func (f *finder) tidy(ctx context.Context, devices []attached) error {
	if !f.tidied {
		entries, err := os.ReadDir(f.stateDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, e := range entries {
			if e.IsDir() && !slices.ContainsFunc(devices, func(a attached) bool { return a.info.Serial == e.Name() }) {
				l := &leftover{ended: make(chan error, 1)}
				f.leftovers[e.Name()] = l
				f.finish(ctx, e.Name(), l)
			}
		}
		f.tidied = true
		// Nearly always, nothing is left, and that is quick.
		wait := time.After(leftoverWait)
	waiting:
		for _, l := range f.leftovers {
			select {
			case err := <-l.ended:
				l.ended <- err // for below
			case <-wait:
				break waiting
			}
		}
	}
	for serial, l := range f.leftovers {
		var err error
		select {
		case err = <-l.ended:
		default:
			continue
		}
		if err != nil && !errors.Is(err, ErrIndexNotWritten) {
			if l.said != err.Error() {
				l.said = err.Error()
				f.log.Warn("a tape is still mounted from before the start; trying again", "drive", serial, "err", err)
			}
			f.finish(ctx, serial, l)
			continue
		}
		if err != nil {
			f.log.Error("the last index of an earlier mount is not on the tape", "drive", serial, "err", err)
		}
		delete(f.leftovers, serial)
	}
	return ctx.Err()
}

// finish calls finishLeftover for the drive with a serial number, without waiting for it.
func (f *finder) finish(ctx context.Context, serial string, l *leftover) {
	go func() { l.ended <- f.finishLeftover(ctx, filepath.Join(f.stateDir, serial)) }()
}
