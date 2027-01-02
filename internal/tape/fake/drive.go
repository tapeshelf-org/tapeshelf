package fake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Drive is a simulated tape drive.
type Drive struct {
	shelf *Shelf
	info  tape.DriveInfo
	speed float64
	// foundNoEnd is true after Mount has found that the tape has no end of data, or was told so, until the tape is
	// loaded again or erased.
	foundNoEnd bool

	on        bool
	onSince   time.Time
	startedAt time.Time // until then the drive starts and does nothing else
	saved     driveFile
	tape      *Tape     // in the drive, loaded or ejected
	readyAt   time.Time // until then the tape moves or the drive is cleaned
	loadedAt  time.Time // when it began to pull in the tape
	head      int64     // offset of the head on the tape
	alerts    map[tape.Alert]bool
	operating bool    // Format, Erase, Mount or Eject runs
	vol       *volume // mounted, until Unmount
	// connection ends when the drive or the tape is lost.
	connection *connection

	// Faults.
	corrected   int64             // read errors
	temperature *tape.Temperature // nil: it says none
	slow        float64
	cutAfter    int64 // bytes until the power is cut, if cutArmed
	cutArmed    bool
	cutAtSync   int // syncs until the power is cut, 0 for never
	cutPhase    SyncPhase
	losesEnd    bool // see LoseEnd
	onPowerOff  func()
}

var _ tape.Drive = (*Drive)(nil)

// driveFile is the content of drives/<serial>.json.
type driveFile struct {
	Tape      string // ID
	Ejected   bool
	Loads     int
	PoweredOn time.Duration
	CleanedAt time.Time
	// Silent is DriveOptions.EndUnknown, or what HideEnd has set.
	Silent bool `json:",omitempty"`
}

// connection tells waiting operations that the drive or the tape is gone.
type connection struct {
	lost chan struct{}
	err  error // set before lost is closed
}

func newConnection() *connection { return &connection{lost: make(chan struct{})} }

func (c *connection) end(err error) {
	if c.err == nil {
		c.err = err
		close(c.lost)
	}
}

// Insert puts a tape from the shelf into the drive, which loads it. An ejected
// tape that is still in the drive goes back to the shelf first. A cleaning
// cartridge starts to clean.
func (d *Drive) Insert(t *Tape) error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.settle(); err != nil {
		return err
	}
	if t.drive != nil && t.drive != d {
		return fmt.Errorf("tape %s is in drive %s", t.id, t.drive.info.Serial)
	}
	if d.tape != nil && !d.saved.Ejected {
		return fmt.Errorf("tape %s is in the drive already", d.tape.id)
	}
	d.takeTape()
	d.tape, t.drive = t, d
	d.saved.Tape, d.saved.Ejected = t.id, false
	if d.on {
		d.startLoading()
	}
	return d.save()
}

// TakeOut puts an ejected tape back on the shelf.
func (d *Drive) TakeOut() error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.settle(); err != nil {
		return err
	}
	if d.tape != nil && !d.saved.Ejected {
		return fmt.Errorf("tape %s is not ejected", d.tape.id)
	}
	d.takeTape()
	return d.save()
}

// PullOut is a fault: the tape leaves the drive by force, even while a volume is
// mounted, and goes back to the shelf.
func (d *Drive) PullOut() error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.lose(tape.ErrNoTape)
	if d.on {
		d.connection = newConnection() // the drive itself is still there, and may be starting
	}
	d.takeTape()
	return d.save()
}

// PowerOff is a fault: the drive is gone at once, because of a power cut or a
// pulled cable. A tape stays inside. What was not synced is lost. An application
// that goes on running must still unmount its volume; see also CrashApp.
func (d *Drive) PowerOff() {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.cutPower()
}

// PowerOffAfter cuts the power when n more bytes of files have been written.
func (d *Drive) PowerOffAfter(n int64) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.cutAfter, d.cutArmed = n, true
}

// SyncPhase is a moment inside a sync.
type SyncPhase int

const (
	// BeforeIndex is before the new index is on the tape, so the sync is lost.
	BeforeIndex SyncPhase = iota
	// AfterIndex is when the new index is on the tape, but the caller does not
	// know it yet.
	AfterIndex
)

// PowerOffAtSync cuts the power in the nth sync from now on, counted from 1.
// Syncs without changes do not count. The one in Unmount does.
func (d *Drive) PowerOffAtSync(n int, phase SyncPhase) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.cutAtSync, d.cutPhase = n, phase
}

// LoseEnd lets a power cut take the end of the data from the tape, as on a real drive that is writing.
// It applies to the next cut, from PowerOff, PowerOffAfter or PowerOffAtSync, that comes while a volume is
// mounted for writing. The tape then has tape.EndMissing until it is erased, and the files of the last
// proper unmount. A cut in Unmount after the index is written, such as AfterIndex, leaves the files of that
// index: a real drive has lost the older one then, which was being overwritten. A drive with DriveOptions.EndUnknown says so only after the first Mount, which fails and
// finds it out.
func (d *Drive) LoseEnd() {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.losesEnd = true
}

// HideEnd makes it a drive that cannot say whether a tape has its end of data, as DriveOptions.EndUnknown does, or
// one that can. It stays so when the same directory is opened again.
func (d *Drive) HideEnd(hide bool) error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.saved.Silent = hide
	return d.save()
}

// HidesEnd reports whether the drive cannot say it.
func (d *Drive) HidesEnd() bool {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	return d.saved.Silent
}

// OnPowerOff sets a function that runs at every power cut, before the
// interrupted operation returns. A real power cut stops the application at the
// same moment, so a test can copy its database here.
func (d *Drive) OnPowerOff(f func()) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.onPowerOff = f
}

// PowerOn brings the drive back. As a real drive, it needs some time to start, with
// tape.AlertLostStatistics and as tape.StateMoving, also without a tape. Then it loads the
// tape inside again.
func (d *Drive) PowerOn() {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if !d.on {
		d.powerUp(d.scale(startTime))
	}
}

// AwaitStart waits until a drive that was switched on has started, as a person does before pressing
// the eject button.
func (d *Drive) AwaitStart() {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if d.starting() {
		_ = d.sleep(context.Background(), d.connection, time.Until(d.startedAt)) // or until the power is cut again
	}
}

// CrashApp simulates that the application died without unmounting. Its volume
// stops working, and the next application can mount the tape again. Call it
// between two applications that use the same Drive.
//
// Nobody may hear what the dead application says after that: its volume fails with
// tape.ErrUnmounted, and not with one of the three errors of a volume that is lost.
func (d *Drive) CrashApp() {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if d.vol != nil {
		d.vol.connection.end(tape.ErrUnmounted)
		d.vol = nil
	}
}

// EndLTFS is a fault: something else ends LTFS, such as the kernel when the memory is full. The drive
// stays on and keeps its tape. A Format or an Erase that runs leaves the tape as a power cut does, and
// a mounted volume is lost.
func (d *Drive) EndLTFS() {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.lose(tape.ErrProgramEnded)
	d.connection = newConnection()
}

// PoweredOn reports whether the drive is switched on.
func (d *Drive) PoweredOn() bool {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	return d.on
}

// SlowWrites makes writing take factor times as long. 1 is normal.
func (d *Drive) SlowWrites(factor float64) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.slow = factor
}

// RaiseAlert sets a TapeAlert flag. tape.AlertCleanNow asks for cleaning.
func (d *Drive) RaiseAlert(a tape.Alert) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.raise(a)
}

// Warm makes the drive say a temperature from now on, read at this moment. A new one says none.
func (d *Drive) Warm(celsius int) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.temperature = &tape.Temperature{Celsius: celsius, ReadAt: time.Now()}
}

// CorrectReads pretends that the drive has corrected n more read errors.
func (d *Drive) CorrectReads(n int64) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	d.corrected += n
}

// Info implements tape.Drive.
func (d *Drive) Info() tape.DriveInfo { return d.info }

// Status implements tape.Drive.
func (d *Drive) Status(ctx context.Context) (tape.Status, error) {
	if err := ctx.Err(); err != nil {
		return tape.Status{}, err
	}
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.settle(); err != nil {
		return tape.Status{}, err
	}
	if !d.on {
		return tape.Status{}, tape.ErrDriveGone
	}
	st := tape.Status{
		State:          d.state(),
		Alerts:         slices.Sorted(maps.Keys(d.alerts)),
		AlertsKnown:    true,
		PowerOnHours:   new(int((d.saved.PoweredOn + time.Since(d.onSince)).Hours())),
		Loads:          new(d.saved.Loads),
		CorrectedReads: new(d.corrected),
		Temperature:    d.temperature,
		CleanedAt:      d.saved.CleanedAt,
	}
	if d.starting() {
		st.Alerts = slices.Compact(slices.Sorted(slices.Values(append(st.Alerts, tape.AlertLostStatistics))))
	}
	if d.calibrates() {
		st.Calibrating = d.loadedAt
	}
	if st.State == tape.StateLoaded {
		m := d.tape.meta
		st.Tape = &tape.Tape{
			Cartridge:      m.Serial,
			Generation:     m.Generation,
			Variant:        m.Variant,
			WriteProtected: m.WriteProtected,
			Content:        m.Content,
			Volume:         m.Volume,
			Label:          m.Label,
			End:            d.end(),
			Unmounted:      m.Content == tape.ContentVolume && !m.Mounted && !m.NoEnd,
		}
		if !d.info.Generation.Reads(m.Generation) {
			st.Tape.Content, st.Tape.Volume, st.Tape.Unmounted = tape.ContentUnknown, tape.VolumeInfo{}, false
		} else if m.NoIndex {
			st.Tape.Content, st.Tape.Volume, st.Tape.Unmounted = tape.ContentUnknown, tape.VolumeInfo{}, false
			if st.Tape.End == tape.EndMissing {
				st.Tape.LabelUUID = m.Volume.UUID
			}
		}
	}
	return st, nil
}

// Load implements tape.Drive.
func (d *Drive) Load(ctx context.Context) error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.settle(); err != nil {
		return err
	}
	if d.on && !d.operating && d.tape != nil && d.saved.Ejected && !d.tape.meta.Cleaning {
		d.saved.Ejected = false
		d.startLoading()
		if err := d.save(); err != nil {
			return err
		}
	}
	for {
		if err := d.settle(); err != nil {
			return err
		}
		switch {
		case !d.on:
			return tape.ErrDriveGone
		case d.operating:
			return tape.ErrBusy
		case d.state() == tape.StateLoaded:
			return ctx.Err()
		case d.state() == tape.StateNoTape:
			return tape.ErrNoTape
		}
		if err := d.sleep(ctx, d.connection, time.Until(later(d.readyAt, d.startedAt))); err != nil {
			return err
		}
	}
}

// Eject implements tape.Drive.
func (d *Drive) Eject() error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.settle(); err != nil {
		return err
	}
	switch {
	case !d.on:
		return tape.ErrDriveGone
	case d.starting() || d.operating || d.vol != nil || d.state() == tape.StateCleaning || d.calibrates():
		return tape.ErrBusy
	case d.state() == tape.StateNoTape:
		return nil
	}
	// A tape that is still being loaded is ejected after that.
	start := time.Now()
	if d.readyAt.After(start) {
		start = d.readyAt
	}
	d.readyAt = start.Add(d.scale(unloadTime + d.tape.travelTime(d.head, 0)))
	d.operating = true
	err := d.sleep(context.Background(), d.connection, time.Until(d.readyAt))
	d.operating = false
	if err != nil {
		return err
	}
	d.saved.Ejected = true
	return d.save()
}

// Format implements tape.Drive.
func (d *Drive) Format(ctx context.Context, opts tape.FormatOptions) error {
	if err := opts.Validate(); err != nil {
		return err
	}
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.checkChangeable(); err != nil {
		return err
	}
	if d.tape.meta.Content != tape.ContentBlank {
		return tape.ErrNotBlank
	}
	t := d.tape
	return d.overwrite(ctx, formatTime, func() error {
		return t.writeEmptyVolume(tape.VolumeInfo{UUID: newUUID(), Name: opts.Name, Barcode: opts.Barcode})
	})
}

// Erase implements tape.Drive.
func (d *Drive) Erase(ctx context.Context, cartridge string) error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.checkWritable(); err != nil {
		return err
	}
	if d.tape.meta.Serial != cartridge {
		return fmt.Errorf("%w: %s instead of %s", tape.ErrWrongTape, d.tape.meta.Serial, cartridge)
	}
	t := d.tape
	return d.overwrite(ctx, eraseTime, func() error {
		d.foundNoEnd = false
		return t.clear(tape.ContentBlank)
	})
}

// WriteChip implements tape.ChipWriter. The fake cartridge takes it also if it is write-protected.
func (d *Drive) WriteChip(_ context.Context, cartridge, text string) error {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	if err := d.checkReadable(); err != nil {
		return err
	}
	if cartridge == "" || d.tape.meta.Serial != cartridge {
		return fmt.Errorf("%w: %s instead of %s", tape.ErrWrongTape, d.tape.meta.Serial, cartridge)
	}
	if d.end() == tape.EndMissing {
		return tape.ErrNoEnd
	}
	d.tape.meta.Label = tape.FitLabel(text)
	return d.tape.save()
}

// overwrite runs an operation that leaves neither a blank tape nor a volume
// when it does not finish.
func (d *Drive) overwrite(ctx context.Context, duration time.Duration, finish func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.tape.clear(tape.ContentOther); err != nil {
		return err
	}
	duration += d.tape.travelTime(d.head, 0)
	d.head = 0
	if err := d.operate(ctx, duration); err != nil {
		return err
	}
	return finish()
}

// Mount implements tape.Drive.
func (d *Drive) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	d.shelf.mu.Lock()
	defer d.shelf.mu.Unlock()
	check := d.checkReadable
	if mode == tape.ReadWrite {
		check = d.checkChangeable
	}
	if err := check(); err != nil {
		return nil, err
	}
	t := d.tape
	if t.meta.Content != tape.ContentVolume {
		return nil, tape.ErrNoVolume
	}
	if t.meta.NoIndex {
		return nil, fmt.Errorf("no index on the tape can be trusted: %w", tape.ErrMedia)
	}
	duration := mountTime
	known := mode == tape.ReadNoEnd || d.end() == tape.EndMissing
	if mode == tape.ReadNoEnd {
		d.foundNoEnd, mode = true, tape.ReadOnly
	}
	// LTFS repairs nothing on a tape that is write-protected, and reads it as of its last
	// index.
	repair := t.meta.Mounted && !t.meta.WriteProtected && !known
	if repair {
		if mode == tape.ReadOnly {
			return nil, tape.ErrNeedsRepair
		}
		duration += repairTime
	}
	if err := d.operate(ctx, duration); err != nil {
		return nil, err
	}
	if t.meta.NoMount {
		return nil, tape.ErrMedia
	}
	if t.meta.NoEnd && !known {
		d.foundNoEnd = true
		return nil, tape.ErrNoEnd // the drive has not said it, and LTFS mounts nothing then
	}

	read := t.readIndex
	if repair {
		read = t.repair
	}
	idx, err := read()
	if err == nil && known && t.meta.Mounted { // what was synced after the last unmount is not there
		var before *index
		if before, err = t.readBefore(); before != nil {
			idx = *before
		}
	}
	if err != nil {
		return nil, err
	}
	if mode == tape.ReadWrite {
		full := t.meta.Final && t.free(idx.Position) == 0
		t.meta.Mounted = !full
		if err := t.save(); err != nil {
			return nil, err
		}
		if full {
			return nil, tape.ErrNoSpace // LTFS lets it only be read
		}
	}
	d.vol = newVolume(d, mode, idx)
	return d.vol, nil
}

// The methods below need the mutex of the shelf.

// checkReadable returns an error unless a volume on the tape could be mounted
// now.
func (d *Drive) checkReadable() error {
	if err := d.settle(); err != nil {
		return err
	}
	switch {
	case !d.on:
		return tape.ErrDriveGone
	case d.operating || d.vol != nil:
		return tape.ErrBusy
	case d.state() == tape.StateNoTape:
		return tape.ErrNoTape
	case d.state() != tape.StateLoaded:
		return tape.ErrBusy
	case !d.info.Generation.Reads(d.tape.meta.Generation):
		return d.generationError()
	}
	return nil
}

func (d *Drive) checkWritable() error {
	if err := d.checkReadable(); err != nil {
		return err
	}
	if tape.Refusal(d.info, &tape.Tape{Generation: d.tape.meta.Generation, Variant: d.tape.meta.Variant}) != "" {
		return d.generationError()
	}
	if d.tape.meta.WriteProtected {
		return tape.ErrWriteProtected
	}
	return nil
}

// checkChangeable is checkWritable for everything but Erase.
func (d *Drive) checkChangeable() error {
	if err := d.checkReadable(); err != nil {
		return err
	}
	if d.end() == tape.EndMissing {
		return tape.ErrNoEnd
	}
	return d.checkWritable()
}

// end is what is known about the end of the data on the loaded tape.
func (d *Drive) end() tape.End {
	switch {
	case !d.info.Generation.Reads(d.tape.meta.Generation):
		return tape.EndUnknown
	case d.foundNoEnd || d.tape.meta.NoEnd && !d.saved.Silent:
		return tape.EndMissing
	case d.saved.Silent:
		return tape.EndUnknown
	}
	return tape.EndMarked
}

func (d *Drive) generationError() error {
	return fmt.Errorf("%w: %s in a drive for %s", tape.ErrGeneration, d.tape.meta.Generation, d.info.Generation)
}

func (d *Drive) state() tape.State {
	switch {
	case d.starting():
		return tape.StateMoving
	case d.tape == nil || d.saved.Ejected:
		return tape.StateNoTape
	case time.Now().Before(d.readyAt) && d.tape.meta.Cleaning:
		return tape.StateCleaning
	case time.Now().Before(d.readyAt):
		return tape.StateMoving
	}
	return tape.StateLoaded
}

// starting reports whether the drive was switched on a moment ago.
func (d *Drive) starting() bool { return d.on && time.Now().Before(d.startedAt) }

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// calibrates reports whether the drive measures a new tape now.
func (d *Drive) calibrates() bool {
	return !d.starting() && d.state() == tape.StateMoving && !d.operating && d.tape.meta.Calibration > 0
}

// startLoading begins to pull in the tape, as soon as the drive has started. Nothing
// waits for the end; state and settle look at the clock instead.
func (d *Drive) startLoading() {
	d.connection = newConnection()
	d.head = 0
	d.foundNoEnd = false
	maps.DeleteFunc(d.alerts, func(a tape.Alert, _ bool) bool {
		return a != tape.AlertCleanNow && a != tape.AlertCleanPeriodic
	})
	duration := loadTime
	if d.tape.meta.Cleaning {
		if d.tape.meta.CleaningsLeft > 0 {
			duration += cleanTime
		}
	} else {
		d.saved.Loads++
	}
	d.loadedAt = later(time.Now(), d.startedAt)
	d.readyAt = d.loadedAt.Add(d.scale(duration + d.tape.meta.Calibration))
}

// settle finishes a cleaning or a calibration whose time is over. Every method calls it
// before it looks at the state.
func (d *Drive) settle() error {
	if !d.on || d.tape == nil || d.saved.Ejected || time.Now().Before(d.readyAt) {
		return nil
	}
	if d.tape.meta.Calibration > 0 {
		d.tape.meta.Calibration = 0
		return d.tape.save()
	}
	if !d.tape.meta.Cleaning {
		return nil
	}
	if d.tape.meta.CleaningsLeft > 0 {
		d.tape.meta.CleaningsLeft--
		delete(d.alerts, tape.AlertCleanNow)
		delete(d.alerts, tape.AlertCleanPeriodic)
		d.saved.CleanedAt = d.readyAt
	} else {
		d.raise(tape.AlertCleaningExpired)
	}
	d.saved.Ejected = true
	return errors.Join(d.tape.save(), d.save())
}

func (d *Drive) raise(a tape.Alert) {
	if d.alerts == nil {
		d.alerts = map[tape.Alert]bool{}
	}
	d.alerts[a] = true
}

// powerUp switches the drive on, which needs this time to start.
func (d *Drive) powerUp(start time.Duration) {
	d.on, d.onSince = true, time.Now()
	d.startedAt = d.onSince.Add(start)
	d.connection = newConnection()
	if d.tape != nil && !d.saved.Ejected {
		d.startLoading()
	}
}

// cutPower switches the drive off. It releases the mutex while the function of
// OnPowerOff runs.
func (d *Drive) cutPower() {
	if !d.on {
		return
	}
	d.saved.PoweredOn += time.Since(d.onSince)
	d.on, d.cutArmed, d.cutAtSync = false, false, 0
	if d.losesEnd && d.vol != nil && d.vol.mode == tape.ReadWrite && d.vol.connection.err == nil {
		d.losesEnd = false
		if err := d.vol.t.loseEnd(d.vol.indexed); err != nil {
			panic(fmt.Sprintf("fake: take the end of the data from %s: %v", d.vol.t.id, err)) // only tests and people ask for it
		}
	}
	d.lose(tape.ErrDriveGone)
	if f := d.onPowerOff; f != nil {
		d.shelf.mu.Unlock()
		defer d.shelf.mu.Lock()
		f()
	}
}

// lose ends everything that needs the tape.
func (d *Drive) lose(err error) {
	if d.connection != nil {
		d.connection.end(err)
	}
	if d.vol != nil {
		d.vol.connection.end(err)
	}
}

// takeTape puts the tape in the drive, if there is one, back on the shelf.
func (d *Drive) takeTape() {
	if d.tape != nil {
		d.tape.drive = nil
	}
	d.tape, d.saved.Tape, d.saved.Ejected = nil, "", false
}

// operate waits for an operation of the drive, which is busy meanwhile.
func (d *Drive) operate(ctx context.Context, duration time.Duration) error {
	d.operating = true
	defer func() { d.operating = false }()
	return d.sleep(ctx, d.connection, d.scale(duration))
}

func (d *Drive) scale(t time.Duration) time.Duration { return time.Duration(float64(t) / d.speed) }

// sleep waits without holding the mutex. It returns early when the context or
// the connection ends.
func (d *Drive) sleep(ctx context.Context, c *connection, duration time.Duration) error {
	if duration > 0 && c.err == nil && ctx.Err() == nil {
		d.shelf.mu.Unlock()
		timer := time.NewTimer(duration)
		select {
		case <-timer.C:
		case <-ctx.Done():
		case <-c.lost:
		}
		timer.Stop()
		d.shelf.mu.Lock()
	}
	if c.err != nil {
		return c.err
	}
	return ctx.Err()
}

func (d *Drive) path() string {
	return filepath.Join(d.shelf.dir, "drives", d.info.Serial+".json")
}

func (d *Drive) save() error { return writeJSON(d.path(), d.saved) }
