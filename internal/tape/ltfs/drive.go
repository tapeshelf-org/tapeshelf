package ltfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// DriveConfig says which drive a Drive is.
type DriveConfig struct {
	// Info.Device is the SCSI generic device.
	Info tape.DriveInfo
	// StateDir is a directory that belongs to this drive alone, as an absolute path.
	// It must be the same after a restart of tapeshelf, because it tells about an LTFS
	// that was left behind. The tape is mounted in a directory below it.
	StateDir string
	Log      *slog.Logger
}

// mountDir is the mountpoint below DriveConfig.StateDir.
const mountDir = "mnt"

// Drive is a real tape drive, whose volumes are LTFS. It implements tape.Drive.
//
// # Who uses the device
//
// LTFS and package scsi cannot use the drive at the same time, so one of them at a time
// has the hands. During an operation, and as long as a volume is mounted, Status answers
// from memory. Only what askDrive in health.go reads is newer then: it comes through LTFS.
//
// # What is proved before a tape is changed
//
// Format and Erase read the chip and the beginning of the tape right before, whatever
// was known. Format goes on only with a tape that is blank on every partition, because
// mkltfs itself looks only for LTFS volumes. Erase goes on only with the cartridge that
// it was given. A tape that leaves a doubt is tape.ContentUnknown, and only Erase
// changes one.
//
// Nothing but Erase changes a tape without an end of data, and no other operation starts a
// program of LTFS for one. identify asks the drive for the end before the first of them can run. A drive
// may not know it. Then LTFS finds out at the first mount, and the Drive remembers that. Mount reads
// such a tape without LTFS: see directVolume.
type Drive struct {
	info       tape.DriveInfo
	mountpoint string
	log        *slog.Logger
	programs   programs
	open       func(writable bool) (*scsi.Device, error)

	// hands holds one value. Who takes it out may use the device. It is not a mutex,
	// because the holder waits for the drive.
	hands chan struct{}

	// The next fields belong to the holder of hands.
	tidied    bool      // nothing is left of an earlier tapeshelf
	known     *identity // the tape in the drive, or nil if it must be read
	refreshed time.Time // when the counters and the chip were read
	cleanings scsi.Count
	// corrected is the counter of read errors at the last look. It is unknown before the
	// first one, so nothing that was counted before counts as news.
	corrected scsi.Count
	cleaning  bool // a cleaning cartridge was at work at the last look
	// moving is since when every look has found that the tape is not ready, or zero.
	moving time.Time
	// positioning is true if the tape was moved by something else at the last look, such as an
	// earlier tapeshelf that was ended in the middle of a command.
	positioning bool
	// damaged is true after the drive has found the beginning of the tape unreadable. The tape
	// does not count as blank then until it leaves the drive or is erased.
	damaged bool
	// endless is true after the log has said that the tape has no end of data, until the tape
	// leaves the drive or has an end again.
	endless bool
	// foundEndless is the cartridge on which LTFS has found no end of data, or that somebody has mounted with
	// tape.ReadNoEnd, whatever the drive says, or
	// nil. It counts until the tape leaves the drive or is erased.
	foundEndless *string

	mu     sync.Mutex
	user   string      // the operation that runs, or ""
	volume driveVolume // the mounted one, or nil
	last   tape.Status
	gone   error // why the last look found no drive, or nil
	// retired is true when the device belongs to nobody or to another Drive by now.
	retired bool
}

var _ tape.Drive = (*Drive)(nil)

// driveVolume is what a Drive needs of its mounted volume.
type driveVolume interface {
	tape.Volume
	// askDrive lets the volume ask the drive what Status shows, if it can.
	askDrive(context.Context)
	// lost returns why not even reading works any more, or nil.
	lost() error
}

// programs is what a Drive needs of a Device.
type programs interface {
	Format(context.Context, FormatOptions) (uuid string, err error)
	Wipe(context.Context) error
	Repair(context.Context, RepairMode) (bool, error)
	FinishLeftover(ctx context.Context, mountpoint string) error
	mount(context.Context, MountOptions) (session, error)
}

// session is what a Drive needs of a Mount.
type session interface {
	Volume(context.Context) (Volume, error)
	Usage(context.Context) (tape.Usage, error)
	Sync(context.Context) (Index, error)
	Unmount(context.Context) error
	Stop(context.Context) error
	Done() <-chan struct{} // closed when LTFS has ended
	Repaired() bool
	mark() int
	callFailed(mark int, err error) error
	kill()
	// files opens the mounted files. The tree must be closed before Unmount.
	files() (tree, error)
	// logs carries LOG SENSE to the drive.
	logs() scsi.Transport
}

func (d *Device) mount(ctx context.Context, opts MountOptions) (session, error) {
	m, err := d.Mount(ctx, opts)
	if err != nil {
		return nil, err // not m, which would be an interface that is not nil
	}
	return m, nil
}

// NewDrive returns the drive. It does not touch the device: the first call that does
// also ends what an earlier run of tapeshelf has left behind.
func NewDrive(c DriveConfig) (*Drive, error) { return newDrive(c, "") }

// newDrive can also use another plug-in of LTFS than the one for real drives.
func newDrive(c DriveConfig, backend string) (*Drive, error) {
	d, err := New(Config{Name: c.Info.Device, Backend: backend, StateDir: c.StateDir, Log: c.Log})
	if err != nil {
		return nil, err
	}
	return assemble(c, d, func(writable bool) (*scsi.Device, error) { return openDevice(c.Info.Device, writable) }), nil
}

func openDevice(path string, writable bool) (*scsi.Device, error) {
	if writable {
		return scsi.OpenWritable(path)
	}
	return scsi.Open(path)
}

func assemble(c DriveConfig, p programs, open func(bool) (*scsi.Device, error)) *Drive {
	d := &Drive{info: c.Info, mountpoint: filepath.Join(c.StateDir, mountDir), log: c.Log.With("drive", c.Info.Serial),
		programs: p, open: open, hands: make(chan struct{}, 1), last: tape.Status{State: tape.StateMoving}}
	d.hands <- struct{}{}
	return d
}

func (d *Drive) Info() tape.DriveInfo { return d.info }

// PollEvery implements drives.Calm.
func (d *Drive) PollEvery() time.Duration { return pollEvery }

// errRetired is for a Drive that Discover has replaced.
var errRetired = fmt.Errorf("the drive is not attached under this name any more: %w", tape.ErrDriveGone)

// retire ends the Drive, so that another one can have its device. It does nothing and
// returns false while somebody uses the drive or looks at it.
func (d *Drive) retire() bool {
	select {
	case <-d.hands:
		defer d.release()
	default:
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.user != "" || d.volume != nil {
		return false
	}
	d.retired = true
	return true
}

// isGone reports whether the last look found no drive and nothing uses it now.
func (d *Drive) isGone() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.gone != nil && d.user == "" && d.volume == nil
}

// Status implements tape.Drive. It opens the device only while no operation runs and no
// volume is mounted.
func (d *Drive) Status(ctx context.Context) (tape.Status, error) {
	if err := ctx.Err(); err != nil {
		return tape.Status{}, err
	}
	d.mu.Lock()
	volume := d.volume
	d.mu.Unlock()
	if volume != nil {
		volume.askDrive(ctx)
	}
	if st, err, ok := d.remembered(); ok {
		return st, err
	}
	if err := d.take(ctx); err != nil {
		return tape.Status{}, err
	}
	// Somebody may have mounted a volume while this waited.
	if st, err, ok := d.remembered(); ok {
		d.release()
		return st, err
	}
	return call(ctx, func() (tape.Status, error) {
		// Before the answer: who has it can count on the drive being free, such as the finder.
		defer d.release()
		return d.look(ctx)
	})
}

// remembered returns the answer of Status while the device must not be opened.
func (d *Drive) remembered() (tape.Status, error, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.retired {
		return tape.Status{}, errRetired, true
	}
	if d.user == "" && d.volume == nil {
		return tape.Status{}, nil, false
	}
	if d.volume != nil {
		if err := d.volume.lost(); errors.Is(err, tape.ErrDriveGone) {
			return tape.Status{}, err, true
		}
	}
	if d.gone != nil {
		return tape.Status{}, d.gone, true
	}
	st := d.last
	st.Alerts = slices.Clone(st.Alerts)
	if st.Tape != nil {
		st.Tape = new(*st.Tape)
	}
	return st, nil, true
}

func (d *Drive) take(ctx context.Context) error {
	select {
	case <-d.hands:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Drive) release() { d.hands <- struct{}{} }

// begin reserves the drive for an operation and takes the hands. end gives both back.
func (d *Drive) begin(ctx context.Context, what string) (end func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.retired {
		d.mu.Unlock()
		return nil, errRetired
	}
	busy := d.user
	if d.volume != nil {
		busy = "a mounted volume"
	}
	if busy == "" {
		d.user = what
	}
	d.mu.Unlock()
	if busy != "" {
		return nil, fmt.Errorf("the drive is used by %s: %w", busy, tape.ErrBusy)
	}
	free := func() {
		d.mu.Lock()
		d.user = ""
		d.mu.Unlock()
	}
	if err := d.take(ctx); err != nil {
		free()
		return nil, err
	}
	return func() { d.release(); free() }, nil
}

// tidy ends an LTFS that an earlier tapeshelf left behind, once.
func (d *Drive) tidy(ctx context.Context) error {
	if d.tidied {
		return nil
	}
	err := d.programs.FinishLeftover(ctx, d.mountpoint)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !errors.Is(err, ErrIndexNotWritten) {
		return fmt.Errorf("a tape is still mounted from before the start: %w", err)
	}
	if err != nil {
		// The old LTFS is gone. What it could not write is lost, and the mount will find
		// that out.
		d.log.Error("the last index of an earlier mount is not on the tape", "err", err)
	}
	d.tidied = true
	return nil
}

// with opens the device for f. The caller has the hands. An operation waits a while for
// another program that uses the drive. Status does not, because somebody asks again soon.
func (d *Drive) with(ctx context.Context, writable bool, f func(*scsi.Device) error) error {
	dev, err := d.opened(ctx, writable)
	if err != nil {
		return err
	}
	defer dev.Close()
	return f(dev)
}

// opened opens the device, which the caller has to close.
func (d *Drive) opened(ctx context.Context, writable bool) (*scsi.Device, error) {
	d.mu.Lock()
	waits := d.user != ""
	d.mu.Unlock()
	var patience scsi.Patience
	for {
		dev, err := d.open(writable)
		if waits && scsi.InUse(err) && patience.Again(ctx) {
			continue
		}
		if err != nil {
			return nil, cmp.Or(deviceError(err), err)
		}
		return dev, nil
	}
}

// whenFree calls f again while another program keeps the programs of LTFS from the drive. f has
// to look at the tape each time, because the other program can have changed it.
func (d *Drive) whenFree(ctx context.Context, f func() error) error {
	var patience scsi.Patience
	for {
		err := f()
		if !errors.Is(err, tape.ErrInUse) || !patience.Again(ctx) {
			return err
		}
		d.log.Info("another program uses the drive; trying again", "err", err)
	}
}

// look asks the drive what is in it. The caller has the hands.
func (d *Drive) look(ctx context.Context) (tape.Status, error) {
	if err := d.tidy(ctx); err != nil {
		return tape.Status{}, err
	}
	var st tape.Status
	err := d.with(ctx, false, func(dev *scsi.Device) (err error) {
		st, err = d.ask(ctx, dev)
		return err
	})
	d.note(st, err)
	return st, err
}

// note keeps an answer for remembered.
func (d *Drive) note(st tape.Status, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil {
		d.last, d.gone = st, nil
	} else if errors.Is(err, tape.ErrDriveGone) {
		d.gone = err
	}
	if err != nil {
		// Nobody has watched the drive.
		d.known, d.moving = nil, time.Time{}
	}
}

// maxNews is how often a command is repeated because the drive has news. Each of them
// is reported once.
const maxNews = 5

// ask is look with an open device.
func (d *Drive) ask(ctx context.Context, dev *scsi.Device) (st tape.Status, err error) {
	d.positioning = false
	for range maxNews {
		st, err = d.askOnce(ctx, dev)
		if errors.Is(err, scsi.ErrMoving) {
			// Whatever moves it can also have changed it. This is no calibration.
			d.known, d.moving, d.positioning = nil, time.Time{}, true
			return d.status(tape.StateMoving), nil
		}
		if !news(err) {
			return st, err
		}
		d.log.Info("the drive has news", "news", err)
		// The tape may be another one, or the same after a reset, which begins everything
		// again.
		d.known, d.moving = nil, time.Time{}
		if errors.Is(err, scsi.ErrMediumChanged) {
			d.forgetTape()
		}
	}
	// It goes on resetting, or somebody changes tapes all the time.
	d.log.Warn("the drive does not come to rest", "news", err)
	return d.status(tape.StateMoving), nil
}

// forgetTape forgets what was found out about a tape that has left the drive.
func (d *Drive) forgetTape() { d.damaged, d.endless, d.foundEndless = false, false, nil }

func news(err error) bool {
	return errors.Is(err, scsi.ErrUnitAttention) || errors.Is(err, scsi.ErrDeferred) || errors.Is(err, scsi.ErrMediumChanged)
}

// status returns a Status with what is known of before.
func (d *Drive) status(state tape.State) tape.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.last
	st.State, st.Tape, st.Calibrating = state, nil, time.Time{}
	return st
}

func (d *Drive) askOnce(ctx context.Context, dev *scsi.Device) (tape.Status, error) {
	state, err := readiness(dev)
	incompatible := errors.Is(err, scsi.ErrIncompatible)
	if incompatible {
		// The cartridge is there and can be ejected, but the drive does nothing with it.
		state, err = tape.StateLoaded, nil
	}
	if err != nil {
		return tape.Status{}, err
	}
	switch {
	case state != tape.StateMoving:
		d.moving = time.Time{}
	case d.moving.IsZero():
		d.moving = time.Now()
	}
	if state != tape.StateLoaded {
		d.known = nil
	}
	if state == tape.StateNoTape {
		d.forgetTape()
	}
	if calibrating, err := d.calibrates(dev, state); err != nil {
		return tape.Status{}, err
	} else if calibrating {
		// Nothing more is sent to the drive than these two questions, which it answers from
		// memory.
		st := d.status(state)
		st.Calibrating = d.moving
		return st, nil
	}
	inserted := state == tape.StateLoaded && d.known == nil
	if inserted {
		identify := func() (identity, error) { return d.identify(ctx, dev) }
		if incompatible {
			identify = func() (identity, error) { return identifyIncompatible(dev, d.info.Generation, d.log) }
		}
		id, err := identify()
		if err != nil {
			return tape.Status{}, err
		}
		if id.kind == scsi.KindCleaning {
			d.cleaning = true
			return d.status(tape.StateCleaning), nil
		}
		d.log.Info("a tape is in the drive", "cartridge", id.Cartridge, "generation", id.Generation, "variant", id.Variant, "content", id.Content,
			"volume", id.Volume.Name, "barcode", id.Volume.Barcode, "write_protected", id.WriteProtected, "end_of_data", id.End)
		if id.End == tape.EndMissing && !d.endless {
			d.log.Warn("the tape has no end of data, as after a power cut during a write; it is not repaired and nothing is written to it, because that can make its files unreadable; do not repair it with another program either",
				"cartridge", id.Cartridge, "volume", id.Volume.Name, "barcode", id.Volume.Barcode)
		}
		d.endless = id.End == tape.EndMissing
		d.known = &id
	}
	// While the drive ejects the cartridge, it is neither cleaning nor done.
	stopped := d.cleaning && state != tape.StateCleaning && state != tape.StateMoving
	if inserted || stopped || time.Since(d.refreshed) >= refreshEvery {
		if err := d.refresh(dev, inserted, stopped); err != nil {
			return tape.Status{}, err
		}
	}
	d.cleaning = state == tape.StateCleaning || d.cleaning && !stopped
	st := d.status(state)
	if state == tape.StateLoaded {
		st.Tape = new(d.known.Tape)
	}
	return st, nil
}

// identify is the function identify, which it calls a second time if the first look has left a
// doubt: the first commands after an insertion can fail for reasons that pass. Neither a second
// look nor a later one makes a tape blank on which the drive has found a place that it could
// not read, because only something that was written can be unreadable.
func (d *Drive) identify(ctx context.Context, dev *scsi.Device) (id identity, err error) {
	for range 2 {
		if id, err = identify(ctx, dev, d.info.Generation, d.log); err != nil {
			return id, err
		}
		if errors.Is(id.doubt, scsi.ErrMedium) {
			d.damaged = true
		}
		if id.doubt == nil || id.settled {
			break
		}
	}
	if d.damaged && id.Content == tape.ContentBlank {
		d.log.Warn("the content of the tape stays unknown, because its beginning could not be read before")
		id.Content = tape.ContentUnknown
	}
	// Another tape can be in the drive without news, because LTFS has got them.
	if d.foundEndless != nil && *d.foundEndless == id.Cartridge {
		id.End = tape.EndMissing
	}
	return id, nil
}

// calibrates reports whether the drive measures a new tape; see tape.Status.Calibrating.
func (d *Drive) calibrates(dev *scsi.Device, state tape.State) (bool, error) {
	if _, longest := d.info.Generation.Calibration(); longest == 0 || state != tape.StateMoving {
		return false, nil
	}
	calibrating, err := dev.Calibrating()
	if err != nil {
		if about := deviceError(err); about != nil {
			return false, about
		}
		d.log.Debug("the drive does not tell whether it calibrates a tape", "err", err)
	}
	if calibrating = calibrating || time.Since(d.moving) >= calibrationAssumed; !calibrating {
		return false, nil
	}
	if !d.calibrating() {
		usual, longest := d.info.Generation.Calibration()
		d.log.Info("the drive calibrates a new tape, which is normal and happens once; do not switch it off", "usually", usual, "up_to", longest)
	}
	return true, nil
}

// calibrating reports whether the last look has found that.
func (d *Drive) calibrating() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.last.Calibrating.IsZero()
}

// readiness translates the answer to TEST UNIT READY.
func readiness(dev *scsi.Device) (tape.State, error) {
	err := dev.TestUnitReady()
	switch {
	case err == nil:
		return tape.StateLoaded, nil
	case errors.Is(err, scsi.ErrCleaningCartridge):
		return tape.StateCleaning, nil
	case errors.Is(err, scsi.ErrNoMedium), errors.Is(err, scsi.ErrNotLoaded):
		return tape.StateNoTape, nil
	case errors.Is(err, scsi.ErrNotReady):
		return tape.StateMoving, nil
	}
	if about := deviceError(err); about != nil {
		return 0, about
	}
	if errors.Is(err, scsi.ErrIncompatible) {
		return 0, err
	}
	// Such as a hardware error. The drive is there, but it is no use.
	return 0, fmt.Errorf("the drive reports a fault: %w", err)
}

// refresh reads what can change without a new tape: the counters, the TapeAlert flags, the
// temperature and the chip, which tells whether this is still the tape that was identified. None of
// them is needed to use the tape, so a drive that does not have them is accepted.
// stopped means that a cleaning cartridge was at work until now.
func (d *Drive) refresh(dev *scsi.Device, inserted, stopped bool) error {
	d.refreshed = time.Now()
	st := d.status(tape.StateMoving)

	// The counter of the drive decides whether the cartridge has cleaned it. It also
	// tells about a cleaning that nobody has watched.
	counts, more := false, false
	if statistics, err := dev.Statistics(); err == nil {
		st.PowerOnHours, st.Loads = known(statistics.PowerOnHours), known(statistics.Loads)
		counts = d.cleanings.Known && statistics.Cleanings.Known
		more = counts && statistics.Cleanings.N > d.cleanings.N
		d.cleanings = statistics.Cleanings
	} else if err := d.optional("the counters", err); err != nil {
		return err
	}
	cleaned := stopped || more

	flags, err := dev.TapeAlerts()
	if err == nil {
		// A flag can go out in the drive before anybody has seen it. So each one stays
		// until the next tape, and a request for cleaning until the drive was cleaned.
		alerts := slices.DeleteFunc(slices.Clone(st.Alerts), func(a tape.Alert) bool {
			if a == tape.AlertCleanNow || a == tape.AlertCleanPeriodic {
				return cleaned
			}
			return inserted || stopped // also the flags of the cleaning cartridge before
		})
		st.Alerts, st.AlertsKnown = withFlags(alerts, flags), true
	} else if err := d.optional("the TapeAlert flags", err); err != nil {
		return err
	}
	if degrees, err := dev.Temperature(); err == nil {
		st.Temperature = temperature(degrees)
	} else if err := d.optional("its temperature", err); err != nil {
		return err
	}
	if st.CorrectedReads, err = d.countReads(dev); err != nil {
		return err
	}
	if more || stopped && !counts && !slices.ContainsFunc(flags, cleanedNothing) {
		st.CleanedAt = time.Now()
		d.log.Info("the drive was cleaned")
	} else if stopped {
		d.log.Warn("a cleaning cartridge has left the drive, which does not count that as a cleaning", "flags", flags)
	}

	if !inserted && d.known != nil {
		if chip, err := dev.Cartridge(0); err == nil {
			if chip.Serial != d.known.Cartridge {
				// The change went to another program.
				return fmt.Errorf("the chip has another serial number: %w", scsi.ErrMediumChanged)
			}
			d.known.Label = chip.VolumeName
		} else if err := d.optional("the chip", err); err != nil {
			return err
		}
	}
	d.note(st, nil)
	return nil
}

// known returns nil for a number that the drive has not told.
func known(c scsi.Count) *int {
	if !c.Known {
		return nil
	}
	return new(int(c.N))
}

// countReads returns tape.Status.CorrectedReads with the counter as it is now. The drive
// begins at 0 with every tape, so a smaller number than before is all new. If the new
// tape has more errors than the old one, some are missed.
func (d *Drive) countReads(dev *scsi.Device) (*int64, error) {
	d.mu.Lock()
	total := d.last.CorrectedReads
	d.mu.Unlock()
	now, err := dev.CorrectedReads()
	if err != nil {
		return total, d.optional("the read errors", err)
	}
	if !now.Known {
		return total, nil
	}
	before := d.corrected
	d.corrected = now
	if total == nil {
		total = new(int64)
	}
	switch {
	case !before.Known:
		return total, nil
	case now.N >= before.N:
		return new(*total + int64(now.N-before.N)), nil
	}
	return new(*total + int64(now.N)), nil
}

// cleanedNothing reports whether a flag says that the cleaning cartridge is used up or of
// the wrong kind.
func cleanedNothing(flag scsi.TapeAlert) bool {
	const invalidCleaningCartridge = 23
	return tape.Alert(flag) == tape.AlertCleaningExpired || flag == invalidCleaningCartridge
}

// optional returns nil for the failure of a command that a drive may not have.
func (d *Drive) optional(what string, err error) error {
	if about := deviceError(err); about != nil {
		return about
	}
	d.log.Debug("the drive does not tell "+what, "err", err)
	return nil
}

// Load implements tape.Drive.
func (d *Drive) Load(ctx context.Context) error {
	end, err := d.begin(ctx, "loading")
	if err != nil {
		return err
	}
	defer end()
	begun := time.Now()
	var asked time.Time // when the command to load was sent
	cleaned := false
	for {
		st, err := d.look(ctx)
		if err != nil {
			return err
		}
		switch st.State {
		case tape.StateLoaded:
			return nil
		case tape.StateCleaning:
			cleaned = true
		case tape.StateNoTape:
			switch {
			case cleaned, !asked.IsZero() && time.Since(asked) > loadGrace:
				return tape.ErrNoTape
			case asked.IsZero():
				// The drive refuses if it has no cartridge.
				if err := d.with(ctx, false, pullIn); err != nil {
					return err
				}
				asked = time.Now()
				continue
			}
		}
		every := loadEvery
		switch {
		case cleaned:
		case !st.Calibrating.IsZero():
			if time.Since(st.Calibrating) > calibrationLimit {
				return fmt.Errorf("the drive has calibrated the new tape for more than %v", calibrationLimit)
			}
			every = pollEvery
			begun = time.Now() // reading the tape comes after that
		case time.Since(begun) > loadLimit:
			return fmt.Errorf("the tape did not become ready within %v", loadLimit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

func pullIn(dev *scsi.Device) error {
	err := repeat(dev.Load)
	if about := deviceError(err); about != nil {
		return about
	}
	if err != nil {
		return fmt.Errorf("the drive does not load the tape: %w", err)
	}
	return nil
}

// repeat calls f again while it fails only because the drive has news.
func repeat(f func() error) (err error) {
	for range maxNews {
		if err = f(); !news(err) {
			return err
		}
	}
	return err
}

// Eject implements tape.Drive.
func (d *Drive) Eject() error {
	ctx := context.Background()
	end, err := d.begin(ctx, "ejecting")
	if err != nil {
		return err
	}
	defer end()
	st, err := d.settled(ctx)
	switch {
	case err != nil:
		return err
	case st.State == tape.StateNoTape:
		return nil
	case !st.Calibrating.IsZero():
		return fmt.Errorf("the drive calibrates a new tape, which must not be interrupted: %w", tape.ErrBusy)
	case st.State != tape.StateLoaded:
		return fmt.Errorf("the drive is %s: %w", st.State, tape.ErrBusy)
	}
	d.known = nil
	err = d.with(ctx, false, func(dev *scsi.Device) error {
		// The drive forgets its counter when the tape is out.
		moving := d.status(tape.StateMoving)
		var err error
		if moving.CorrectedReads, err = d.countReads(dev); err != nil {
			return err
		}
		d.note(moving, nil)
		// An LTFS that was killed leaves the button locked, and then UNLOAD fails too.
		if err := repeat(dev.AllowRemoval); err != nil {
			d.log.Warn("cannot unlock the eject button", "err", err)
		}
		err = repeat(dev.Unload)
		if errors.Is(err, scsi.ErrNotReady) {
			return nil // somebody pressed the button
		}
		if err != nil {
			return cmp.Or(deviceError(err), fmt.Errorf("the drive does not eject the tape: %w", err))
		}
		d.corrected.N = 0
		return nil
	})
	if err != nil {
		return err
	}
	_, err = d.look(ctx)
	return err
}

// settled is look, but it waits for the end of a movement that something else has begun.
func (d *Drive) settled(ctx context.Context) (tape.Status, error) {
	for begun := time.Now(); ; {
		st, err := d.look(ctx)
		if err != nil || !d.positioning || time.Since(begun) >= settleLimit {
			return st, err
		}
		select {
		case <-ctx.Done():
			return tape.Status{}, ctx.Err()
		case <-time.After(loadEvery):
		}
	}
}

// loaded returns the tape in the drive, or why there is none that can be used now. With
// fresh it reads the tape even if it is known.
func (d *Drive) loaded(ctx context.Context, fresh bool) (*identity, error) {
	if fresh {
		d.known = nil
	}
	d.refreshed = time.Time{} // so that the chip is compared
	st, err := d.settled(ctx)
	if err != nil {
		return nil, err
	}
	switch st.State {
	case tape.StateNoTape:
		return nil, tape.ErrNoTape
	case tape.StateLoaded:
		return d.known, nil
	}
	return nil, fmt.Errorf("the drive is %s: %w", st.State, tape.ErrBusy)
}

// changeable is writable for everything but Erase.
func (d *Drive) changeable(id *identity) error {
	if id.End == tape.EndMissing {
		return tape.ErrNoEnd
	}
	return d.writable(id)
}

// writable returns why nothing can be written to the tape, or nil.
func (d *Drive) writable(id *identity) error {
	refusal := tape.Refusal(d.info, &id.Tape)
	switch {
	case refusal != "":
		return fmt.Errorf("%w: %s", tape.ErrGeneration, refusal)
	case id.kind == scsi.KindUnknown:
		return fmt.Errorf("the chip in the cartridge does not say what the cartridge is: %w", tape.ErrMedia)
	case id.kind != scsi.KindData:
		return fmt.Errorf("the cartridge is of the kind %q, not for data that can be erased: %w", id.kind, tape.ErrGeneration)
	case id.WriteProtected:
		return tape.ErrWriteProtected
	}
	return nil
}

// Format implements tape.Drive.
func (d *Drive) Format(ctx context.Context, opts tape.FormatOptions) error {
	if err := opts.Validate(); err != nil {
		return err
	}
	end, err := d.begin(ctx, "formatting")
	if err != nil {
		return err
	}
	defer end()
	var cartridge, uuid string
	err = d.whenFree(ctx, func() error {
		id, err := d.loaded(ctx, true)
		if err != nil {
			return err
		}
		if err := d.changeable(id); err != nil {
			return err
		}
		if id.Content != tape.ContentBlank {
			return fmt.Errorf("the content of the tape is %s: %w", id.Content, tape.ErrNotBlank)
		}
		cartridge = id.Cartridge
		d.known = nil
		uuid, err = d.programs.Format(ctx, FormatOptions{Name: opts.Name, Serial: opts.Barcode[:6], Existing: Blank, BlockSize: tapeBlock})
		return err
	})
	if err != nil {
		return err
	}
	// The volume is complete, so the rest is not interrupted.
	ctx = context.WithoutCancel(ctx)
	id, err := d.loaded(ctx, true)
	if err != nil {
		return fmt.Errorf("after the format: %w", err)
	}
	if id.Cartridge != cartridge {
		return fmt.Errorf("the cartridge was changed during the format: %w", tape.ErrWrongTape)
	}
	if id.Volume.UUID != uuid {
		return fmt.Errorf("the tape does not have the volume that was just made: %w", tape.ErrMedia)
	}
	if id.End == tape.EndMissing {
		return fmt.Errorf("after the format: %w", tape.ErrNoEnd)
	}
	if err := d.label(ctx, cartridge, opts.Name, opts.Barcode); err != nil {
		return err
	}
	_, err = d.loaded(ctx, true)
	return err
}

// Erase implements tape.Drive.
func (d *Drive) Erase(ctx context.Context, cartridge string) error {
	end, err := d.begin(ctx, "erasing")
	if err != nil {
		return err
	}
	defer end()
	err = d.whenFree(ctx, func() error {
		id, err := d.loaded(ctx, true)
		if err != nil {
			return err
		}
		if cartridge == "" || id.Cartridge != cartridge {
			return fmt.Errorf("the cartridge in the drive is %q, not %q: %w", id.Cartridge, cartridge, tape.ErrWrongTape)
		}
		if err := d.writable(id); err != nil {
			return err
		}
		d.known = nil
		return d.programs.Wipe(ctx)
	})
	if err != nil {
		return err
	}
	d.damaged, d.foundEndless = false, nil
	id, err := d.loaded(context.WithoutCancel(ctx), true)
	if err != nil {
		return fmt.Errorf("after the erasure: %w", err)
	}
	if id.Cartridge != cartridge {
		return fmt.Errorf("the cartridge was changed during the erasure: %w", tape.ErrWrongTape)
	}
	if id.Content != tape.ContentBlank {
		return fmt.Errorf("the tape is not blank after the erasure but %s: %w", id.Content, tape.ErrMedia)
	}
	return nil
}

// label writes the names into the chip, empty ones not. A failure is only logged,
// because the names are for people. The exception is the news that earlier data did not
// reach the tape.
func (d *Drive) label(ctx context.Context, cartridge, text, barcode string) error {
	text = labelText(text)
	if cartridge == "" || text == "" && barcode == "" {
		return nil
	}
	err := d.with(ctx, true, func(dev *scsi.Device) error {
		return repeatUnlessLost(func() error {
			return dev.WriteLabel(cartridge, scsi.Label{VolumeName: text, Barcode: barcode})
		})
	})
	if errors.Is(err, scsi.ErrDeferred) {
		return fmt.Errorf("%w: %w", tape.ErrMedia, err)
	}
	if err != nil {
		d.log.Warn("the label in the chip of the cartridge is not written", "err", err)
	}
	return nil
}

// WriteChip implements tape.ChipWriter.
func (d *Drive) WriteChip(ctx context.Context, cartridge, text string) error {
	end, err := d.begin(ctx, "writing to the chip")
	if err != nil {
		return err
	}
	defer end()
	id, err := d.loaded(ctx, false)
	if err != nil {
		return err
	}
	if cartridge == "" || id.Cartridge != cartridge {
		return fmt.Errorf("the cartridge in the drive is %q, not %q: %w", id.Cartridge, cartridge, tape.ErrWrongTape)
	}
	if id.End == tape.EndMissing {
		return tape.ErrNoEnd
	}
	d.refreshed = time.Time{} // so that the next look shows the new text
	err = d.with(ctx, true, func(dev *scsi.Device) error {
		return repeatUnlessLost(func() error {
			return dev.WriteLabel(cartridge, scsi.Label{VolumeName: labelText(text), Protected: true})
		})
	})
	switch {
	case errors.Is(err, scsi.ErrDeferred):
		return fmt.Errorf("%w: %w", tape.ErrMedia, err)
	case errors.Is(err, scsi.ErrWriteProtected):
		return fmt.Errorf("%w: %w", tape.ErrWriteProtected, err)
	case err != nil:
		return fmt.Errorf("write the chip of the cartridge: %w", err)
	}
	return nil
}

// repeatUnlessLost is repeat, except that an earlier write that failed is reported.
func repeatUnlessLost(f func() error) (err error) {
	for range maxNews {
		if err = f(); !errors.Is(err, scsi.ErrUnitAttention) {
			return err
		}
	}
	return err
}

// labelText makes a text that the chip can hold: what cannot be shown becomes a space,
// and spaces at the ends do not survive.
func labelText(text string) string {
	text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, " "))
	return strings.TrimSpace(tape.FitLabel(strings.TrimSpace(text)))
}

// Mount implements tape.Drive.
func (d *Drive) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	end, err := d.begin(ctx, "mounting")
	if err != nil {
		return nil, err
	}
	defer end()
	var v driveVolume
	err = d.whenFree(ctx, func() (err error) {
		v, err = d.mount(ctx, mode)
		if errors.Is(err, tape.ErrInUse) {
			d.known = nil // the other program can have changed the tape
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.volume = v
	d.mu.Unlock()
	return v, nil
}

// mount is one attempt of Mount.
func (d *Drive) mount(ctx context.Context, mode tape.MountMode) (driveVolume, error) {
	id, err := d.loaded(ctx, false)
	if err != nil {
		return nil, err
	}
	known := mode == tape.ReadNoEnd && id.End != tape.EndMissing
	if mode == tape.ReadNoEnd {
		missing := *id
		missing.End = tape.EndMissing
		id, mode = &missing, tape.ReadOnly
	}
	if err := d.mountable(id, mode); err != nil {
		return nil, err
	}
	if known { // by the caller, and now by the drive too
		d.known, d.foundEndless = id, new(id.Cartridge)
	}
	if id.End == tape.EndMissing {
		return d.mountDirect(ctx, id)
	}
	opts := MountOptions{Dir: d.mountpoint, Sync: syncMode, ReadOnly: mode == tape.ReadOnly}
	s, err := d.programs.mount(ctx, opts)
	if errors.Is(err, tape.ErrNeedsRepair) && mode == tape.ReadWrite {
		d.log.Warn("the volume was not unmounted properly; going back to its last index", "volume", id.Volume.Name, "reason", err)
		if _, err := d.programs.Repair(ctx, RestoreIndex); err != nil {
			d.forgetAfter(id, err)
			return nil, fmt.Errorf("repair the volume: %w", err)
		}
		s, err = d.programs.mount(ctx, opts)
	}
	if err != nil {
		d.forgetAfter(id, err)
		return nil, err
	}
	if s.Repaired() {
		if mode == tape.ReadOnly {
			d.log.Error("LTFS has written an index although it was told not to write", "volume", id.Volume.Name)
		} else {
			d.log.Warn("LTFS has completed the last session", "volume", id.Volume.Name)
		}
	}
	v, err := newVolume(ctx, d, s, id, mode)
	if err != nil {
		d.known = nil
		return nil, err
	}
	return v, nil
}

// mountDirect mounts a tape without an end of data for reading. The device stays open until Unmount.
func (d *Drive) mountDirect(ctx context.Context, id *identity) (driveVolume, error) {
	dev, err := d.opened(ctx, false)
	if err != nil {
		return nil, err
	}
	v, err := openDirect(ctx, dev, d.log, nil)
	if err == nil && v.info.UUID != id.Volume.UUID {
		err = fmt.Errorf("the tape has the volume %s, not %s: %w", v.info.UUID, id.Volume.UUID, tape.ErrWrongTape)
	}
	if err != nil {
		dev.Close()
		d.known = nil
		return nil, err
	}
	v.info = id.Volume
	v.leave = func(good bool) error {
		closed := dev.Close()
		if !good {
			id = nil
		}
		return errors.Join(closed, d.unmounted(id, tape.ReadOnly, nil))
	}
	return v, nil
}

// forgetAfter makes the next look read the tape again if LTFS was cut off, because it may have written,
// and if it says something else about the tape than the drive. What it says about the end of the data
// counts from then on.
func (d *Drive) forgetAfter(id *identity, err error) {
	switch {
	case errors.Is(err, tape.ErrDriveGone):
		d.known = nil
	case errors.Is(err, tape.ErrNoEnd):
		d.log.Error("LTFS and the drive disagree: LTFS finds no end of data on the tape, which is not repaired and not written",
			"volume", id.Volume.Name, "end_of_data_says_the_drive", id.End, "err", err)
		d.known, d.foundEndless = nil, new(id.Cartridge)
	}
}

// mountable returns why the tape cannot be mounted in this mode, or nil.
func (d *Drive) mountable(id *identity, mode tape.MountMode) error {
	if !d.info.Generation.Reads(id.Generation) {
		return fmt.Errorf("a tape of %s in a drive of %s: %w", id.Generation, d.info.Generation, tape.ErrGeneration)
	}
	if mode == tape.ReadWrite && id.End == tape.EndMissing {
		return tape.ErrNoEnd
	}
	switch id.Content {
	case tape.ContentVolume:
	case tape.ContentUnknown:
		if id.doubt != nil {
			return fmt.Errorf("the beginning of the tape cannot be read: %w: %v", tape.ErrMedia, id.doubt)
		}
		return fmt.Errorf("the beginning of the tape cannot be read: %w", tape.ErrMedia)
	default:
		return tape.ErrNoVolume
	}
	if mode == tape.ReadWrite {
		return d.writable(id)
	}
	if id.End != tape.EndMissing && !id.Unmounted && !id.WriteProtected {
		// LTFS would write the missing index while it mounts, even read-only.
		return fmt.Errorf("%w, or set the write-protect tab of the cartridge to read it as it is", tape.ErrNeedsRepair)
	}
	return nil
}

// unmounted takes the drive back from a volume. id is the tape as it is now, or nil if nobody knows, as
// when LTFS has not written the last index. It returns an error when the drive says that data was lost.
func (d *Drive) unmounted(id *identity, mode tape.MountMode, label *string) (err error) {
	d.mu.Lock()
	d.user = "unmounting" // Status still must not open the device
	d.volume = nil
	d.mu.Unlock()
	d.take(context.Background())
	defer func() {
		d.release()
		d.mu.Lock()
		d.user = ""
		d.mu.Unlock()
	}()

	d.known, d.refreshed = id, time.Time{}
	if id == nil || mode == tape.ReadOnly {
		return nil
	}
	ctx := context.Background()
	err = d.with(ctx, false, func(dev *scsi.Device) error { return repeatUnlessLost(dev.TestUnitReady) })
	if errors.Is(err, scsi.ErrDeferred) {
		d.known = nil
		return fmt.Errorf("%w: %w", tape.ErrMedia, err)
	}
	if label != nil {
		return d.label(ctx, id.Cartridge, *label, "")
	}
	return nil
}
