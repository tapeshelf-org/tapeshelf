package lab

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
)

// What the lab commands call their tapes.
const (
	volumeName   = "tapeshelf lab"
	volumeSerial = "LAB001"
)

// marker is in every directory that a lab command uses in place of a tape.
const marker = ".tapeshelf-lab"

// ltfsDevice is the part of ltfs.Device that the commands use.
type ltfsDevice interface {
	Check(context.Context) (ltfs.CheckResult, error)
	Format(context.Context, ltfs.FormatOptions) (string, error)
	Mount(context.Context, ltfs.MountOptions) (volume, error)
	Repair(context.Context, ltfs.RepairMode) (bool, error)
	FinishLeftover(ctx context.Context, mountpoint string) error
}

type realLTFS struct{ *ltfs.Device }

func newLTFS(c ltfs.Config) (ltfsDevice, error) {
	d, err := ltfs.New(c)
	return realLTFS{d}, err
}

func (d realLTFS) Mount(ctx context.Context, opts ltfs.MountOptions) (volume, error) {
	m, err := d.Device.Mount(ctx, opts)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// volume is a mounted tape, or a directory.
type volume interface {
	Dir() string
	Sync(context.Context) (ltfs.Index, error)
	Usage(context.Context) (tape.Usage, error)
	Volume(context.Context) (ltfs.Volume, error)
	// Stop ends the mount also while files are open.
	Stop(context.Context) error
}

// targetOptions are the options that say what a command writes to.
type targetOptions struct {
	drive, dir, ltfsDir string
	erase               string
	appendTo            bool
	report              string
	limit               size
}

func (o *targetOptions) register(fs *flag.FlagSet, writes bool) {
	fs.StringVar(&o.drive, "drive", "", "`device` of the tape drive, such as /dev/sg1 (default: the only drive)")
	fs.StringVar(&o.dir, "dir", "", "use this `directory` in place of a tape, without LTFS. It must be empty or come from a lab command")
	fs.StringVar(&o.ltfsDir, "ltfs-dir", "", "let the LTFS programs use this `directory` in place of a tape")
	fs.StringVar(&o.report, "report", "", "new `directory` for the report (default: one in /data/lab, named after the time)")
	if writes {
		o.limit = size(defaultLimit)
		fs.Var(&o.limit, "limit", "the most that a directory in place of a tape may hold, as a `size`. The command stops there, and earlier if the disk has less than 5GB free")
		fs.StringVar(&o.erase, "erase", "", "`serial` number of the cartridge that may be erased, as shown by this command or by probe")
		fs.BoolVar(&o.appendTo, "append", false, "write after what is on the tape, if a lab command has formatted it")
	}
}

// target is what a command works on.
type target struct {
	// Kind is "tape", "directory through LTFS" or "directory".
	Kind     string `json:"kind"`
	Drive    *drive `json:"drive,omitempty"`
	Model    string `json:"model,omitempty"`
	Firmware string `json:"firmware,omitempty"`
	Tape     string `json:"tape,omitempty"` // "LTO-5"
	// Before is what the beginning of the tape was before the command.
	Before        string  `json:"beginning_before,omitempty"`
	UUID          string  `json:"volume_uuid,omitempty"`
	FormatSeconds float64 `json:"format_seconds,omitempty"`

	l          *lab
	id         tapeIdentity // only of a tape
	dir        string       // only of a directory
	ltfs       ltfsDevice   // nil for a plain directory
	space      *space       // nil for a tape
	mountpoint string
}

// open finds the target and reads what is on it. It changes nothing.
func (o *targetOptions) open(ctx context.Context, l *lab, r *report) (*target, error) {
	given := 0
	for _, s := range []string{o.drive, o.dir, o.ltfsDir} {
		if s != "" {
			given++
		}
	}
	if given > 1 {
		return nil, errors.New("use only one of --drive, --dir and --ltfs-dir")
	}
	t := &target{l: l, mountpoint: filepath.Join(l.tmp, "mnt")}
	config := ltfs.Config{Log: slog.New(r.messages)}
	switch {
	case o.dir != "":
		t.Kind, t.dir = "directory", o.dir
		if err := ownDir(t.dir); err != nil {
			return nil, err
		}
		return t, t.limitTo(o.limit, r)
	case o.ltfsDir != "":
		path, err := filepath.Abs(o.ltfsDir)
		if err != nil {
			return nil, err
		}
		t.Kind, t.dir = "directory through LTFS", path
		if err := ownDir(t.dir); err != nil {
			return nil, err
		}
		if err := errors.Join(t.limitTo(o.limit, r), os.MkdirAll(t.content(), 0o755)); err != nil {
			return nil, err
		}
		config.Name, config.Backend, config.StateDir = t.content(), "file", filepath.Join(l.tmp, "state-directory")
	default:
		d, err := l.pickDrive(o.drive)
		if err != nil {
			return nil, err
		}
		t.Kind, t.Drive = "tape", &d
		config.Name, config.StateDir = d.SG, filepath.Join(l.tmp, "state-"+filepath.Base(d.SG))
	}
	device, err := l.newLTFS(config)
	if err != nil {
		return nil, err
	}
	t.ltfs = device
	// A command that was killed can have left LTFS running in this container.
	if err := t.ltfs.FinishLeftover(ctx, t.mountpoint); err != nil {
		return nil, fmt.Errorf("an earlier LTFS still uses the drive: %w", err)
	}
	if t.Drive == nil {
		return t, r.messages.shared.secretsKnown()
	}
	t.id, err = l.identifyTape(ctx, *t.Drive, r.say)
	r.redact.add(t.id.Drive.Serial)
	r.redact.addCartridge(t.id.Cartridge)
	if err != nil {
		return nil, err
	}
	if err := r.messages.shared.secretsKnown(); err != nil {
		return nil, err
	}
	t.Model, t.Firmware = t.id.Drive.Vendor+" "+t.id.Drive.Product, t.id.Drive.Firmware
	t.Tape, t.Before = string(t.id.Cartridge.Generation), t.id.Beginning
	fmt.Fprintf(l.out, "Drive: %s, firmware %s, at %s\nTape in the drive:\n%s\n", t.Model, t.Firmware, t.Drive.SG, t.id.describe())
	return t, nil
}

// limitTo keeps the commands from filling the disk with the directory.
func (t *target) limitTo(limit size, r *report) error {
	if limit == 0 {
		limit = size(defaultLimit) // powercut verify, which writes almost nothing
	}
	t.space = &space{dir: t.dir, free: t.l.freeSpace, limit: int64(limit), reserve: freeBesideDirectory, stop: r.stop,
		hint: ". --limit allows more"}
	return t.space.count()
}

// content is where the simulated tape is in a directory.
func (t *target) content() string { return filepath.Join(t.dir, "tape") }

// prepare makes the target ready to be written: it formats the tape, or makes
// sure that it may be appended to. This is the only place that erases anything.
func (t *target) prepare(ctx context.Context, o *targetOptions, r *report) error {
	if o.appendTo && o.erase != "" {
		return errors.New("use either --erase or --append")
	}
	if t.Drive != nil {
		allowed := allowErase(t.id, o.erase)
		if o.appendTo {
			allowed = allowAppend(t.id)
		}
		if allowed != nil {
			return allowed
		}
	} else if o.erase != "" {
		return errors.New("--erase is only for a tape")
	}
	if o.appendTo {
		return nil
	}
	if t.ltfs == nil {
		// The directory belongs to the lab commands: see ownDir.
		return errors.Join(os.RemoveAll(t.content()), os.MkdirAll(t.content(), 0o755), t.space.count())
	}
	r.say("Formatting the tape. Everything on it is erased now. This takes a few minutes.")
	start := time.Now()
	uuid := ""
	again := false
	err := whenFree(ctx, r.say, func() (err error) {
		if again && t.Drive != nil {
			// Somebody could have changed the tape meanwhile.
			id, err := t.l.identifyTape(ctx, *t.Drive, r.say)
			if err != nil {
				return err
			}
			if err := allowErase(id, o.erase); err != nil {
				return err
			}
		}
		again = true
		uuid, err = t.ltfs.Format(ctx, ltfs.FormatOptions{Name: volumeName, Serial: volumeSerial, Existing: ltfs.EraseEverything})
		return err
	})
	if err != nil {
		return fmt.Errorf("format the tape: %w", err)
	}
	t.UUID, t.FormatSeconds = uuid, seconds(start)
	if err := t.space.count(); err != nil {
		return err
	}
	r.say("Formatted in %s.", time.Since(start).Round(time.Second))
	return nil
}

// mount returns the volume. The caller must stop it.
func (t *target) mount(ctx context.Context, r *report, opts ltfs.MountOptions) (volume, error) {
	if t.ltfs == nil {
		return &dirVolume{dir: t.content(), space: t.space}, nil
	}
	opts.Dir = t.mountpoint
	var v volume
	err := whenFree(ctx, r.say, func() (err error) {
		v, err = t.ltfs.Mount(ctx, opts)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("mount the tape: %w", err)
	}
	about, err := v.Volume(ctx)
	if err == nil && about.Name != volumeName {
		err = fmt.Errorf("the volume is called %q, so no lab command has formatted it", about.Name)
	}
	if err != nil {
		return nil, errors.Join(err, stop(v))
	}
	t.UUID = about.UUID
	return v, nil
}

// check runs ltfsck without a repair.
func (t *target) check(ctx context.Context, r *report) (result ltfs.CheckResult, err error) {
	err = whenFree(ctx, r.say, func() error {
		result, err = t.ltfs.Check(ctx)
		return err
	})
	return result, err
}

// stop unmounts a volume, also after the command was interrupted.
func stop(v volume) error {
	if err := v.Stop(context.Background()); err != nil {
		return fmt.Errorf("unmount the tape: %w", err)
	}
	return nil
}

// ownDir makes sure that path is a directory that a lab command may fill: a new
// one, an empty one, or one that a lab command has marked as its own.
func ownDir(path string) error {
	err := os.Mkdir(path, 0o755)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == marker && e.Type().IsRegular() {
			return nil
		}
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty, and no lab command has created it. Nothing was changed", path)
	}
	return os.WriteFile(filepath.Join(path, marker), []byte("tapeshelf lab uses this directory in place of a tape. It can be deleted.\n"), 0o644)
}

// dirVolume is a directory that is used like a mounted tape.
type dirVolume struct {
	dir   string
	space *space
	syncs int
	// durable has the sizes of the files at the last sync. Files only grow here,
	// so those with the same size are skipped.
	durable map[string]int64
}

func (v *dirVolume) Dir() string { return v.dir }

// Sync makes everything in the directory durable.
func (v *dirVolume) Sync(context.Context) (ltfs.Index, error) {
	if v.durable == nil {
		v.durable = map[string]int64{}
	}
	err := filepath.WalkDir(v.dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if size, ok := v.durable[path]; ok && size == info.Size() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		v.durable[path] = info.Size()
		return errors.Join(f.Sync(), f.Close())
	})
	if err != nil {
		return ltfs.Index{}, err
	}
	v.syncs++
	return ltfs.Index{Generation: uint64(v.syncs), Position: tape.Position{Partition: "b"}}, nil
}

func (v *dirVolume) Usage(context.Context) (tape.Usage, error) {
	free, err := v.space.left()
	return tape.Usage{Free: free, Capacity: free}, err
}

func (v *dirVolume) Volume(context.Context) (ltfs.Volume, error) {
	return ltfs.Volume{Name: volumeName, Serial: volumeSerial}, nil
}

func (v *dirVolume) Stop(ctx context.Context) error {
	_, err := v.Sync(ctx)
	return err
}

func seconds(start time.Time) float64 { return round(time.Since(start).Seconds(), 3) }
