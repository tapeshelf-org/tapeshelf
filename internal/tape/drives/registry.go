package drives

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Source returns the drives that are connected now. The registry calls it every
// few seconds, also while a job uses a drive, which is how it notices a drive
// that is plugged in or out.
//
//   - It must not open a device that may be in use, and must still list it. On
//     Linux, sysfs has the serial number without opening the device. A source
//     can also remember which drive it has found under a device name.
//   - It returns the same tape.Drive, a pointer, as long as the drive is
//     attached under the same name, and another one afterwards, because
//     tape.Drive.Info must not change.
//   - A drive that is listed may still be switched off. Its Status says so.
//   - It also lists a drive that tape.Refusal refuses. The registry only tells about it.
//   - An error means that nothing can be said now. The registry keeps what it
//     knows and asks again.
type Source func(ctx context.Context) ([]tape.Drive, error)

// Registry knows all drives. It is safe for concurrent use.
//
// Do not call Use or Eject inside store.Store.WriteTx: they may wait for a write
// of the registry.
type Registry struct {
	log     *slog.Logger
	store   *store.Store
	bus     *events.Bus
	source  Source
	scanned problemLog
	numbers Numbers // nil without Recognize
	// leaving is nil without AnnounceEjects.
	leaving func(serial, stay string) Leaving
	// stopping is closed when the context of Run has ended.
	stopping chan struct{}

	// The names of the stays are unique also across restarts. stays needs changing.
	process string
	stays   int

	// changing is full while somebody changes a drive, from reading the old facts until
	// the event is published. So facts and events have the same order. It is not a
	// mutex, because its holder waits for the database: the fake clock of the tests
	// stands still while a goroutine waits for a mutex, and then SQLite never wakes up.
	changing chan struct{}

	mu      sync.Mutex // never held while waiting
	drives  map[string]*drive
	refused []Refused // of the last scan
}

// drive is one drive in the registry. The pointer stays the same for ever.
type drive struct {
	// These never change.
	serial    string
	simulated bool
	addedAt   int64

	asked, saved, savedSeen problemLog
	wake                    chan struct{} // asks watch to poll at once

	stored     gen.Drive // the row in the catalog; guarded by Registry.changing
	storedSeen seen      // what the catalog says about the tape; guarded like stored

	facts // written under Registry.changing and Registry.mu; read under either
	// asking is the poll that runs now, or nil. It needs Registry.mu.
	asking *poll
	// tapeInUse is for Registry.TapesInUse, and needs Registry.mu.
	tapeInUse bool
}

// facts are everything that can change about a drive.
type facts struct {
	row gen.Drive // what the row should be

	// device is nil while the source does not list the drive.
	device  tape.Drive
	contact contact
	// status is the last answer, without meaning before the first one.
	status tape.Status
	loaded *Loaded
	// unsure means that the drive could not say anything the last time, not even that it is
	// gone.
	unsure bool
	// seen is what is known about the tape beyond the answers of the drive.
	seen seen
	// user is who uses the drive, or nil. The registry itself does not count.
	user *user
}

// contact is what came of the last attempt to ask a drive.
type contact int

const (
	notAsked contact = iota
	answered
	// occupied means that another program uses the device.
	occupied
	lost
)

// user is a job, or with the number 0 a person who ejects the tape, or tapeshelf itself.
type user struct {
	job   int64
	doing string // what tapeshelf does itself, as a sentence, or ""
}

// poll is a question to a drive.
type poll struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Open returns the registry with the drives in the catalog. Nothing is known
// about their state before Run. A nil source means that there are no drives,
// which is a normal state.
func Open(ctx context.Context, log *slog.Logger, st *store.Store, bus *events.Bus, source Source) (*Registry, error) {
	r := &Registry{process: rand.Text(), log: log, store: st, bus: bus, source: source, stopping: make(chan struct{}), changing: make(chan struct{}, 1), drives: map[string]*drive{}}
	if r.source == nil {
		r.source = func(context.Context) ([]tape.Drive, error) { return nil, nil }
	}
	rows, err := st.Read().ListDrives(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the drives: %w", err)
	}
	for _, row := range rows {
		d, err := newDrive(row)
		if err != nil {
			return nil, err
		}
		r.drives[row.Serial] = d
	}
	tapes, err := st.Read().ListDriveTapes(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which tapes were in the drives: %w", err)
	}
	for _, row := range tapes {
		if d := r.drives[row.Drive]; d != nil {
			d.seen = seenOf(row)
			d.storedSeen = d.seen
		}
	}
	return r, nil
}

func newDrive(row gen.Drive) (*drive, error) {
	d := &drive{serial: row.Serial, simulated: row.Simulated != 0, addedAt: row.AddedAt,
		wake: make(chan struct{}, 1), stored: row, facts: facts{row: row}}
	d.status.PowerOnHours, d.status.Loads = convert[int](row.PowerOnHours), convert[int](row.Loads)
	d.status.AlertsKnown = row.TapeAlerts != alertsUnknown
	if err := json.Unmarshal([]byte(row.TapeAlerts), &d.status.Alerts); err != nil {
		return nil, fmt.Errorf("the alerts of drive %s: %w", row.Serial, err)
	}
	return d, nil
}

// alertsUnknown is stored for a drive that has not said which alerts are active.
const alertsUnknown = "null"

// convert changes the type of a number that may not be known.
func convert[To, From int | int64](n *From) *To {
	if n == nil {
		return nil
	}
	return new(To(*n))
}

// Run looks for drives and asks them for their state until ctx ends. It returns
// when nothing of it runs any more; what others do with a drive goes on. Call
// it once.
func (r *Registry) Run(ctx context.Context) {
	context.AfterFunc(ctx, func() { close(r.stopping) })
	var watchers sync.WaitGroup
	defer watchers.Wait()
	watched := map[*drive]bool{}
	tick := time.NewTicker(scanEvery)
	defer tick.Stop()
	for {
		r.scan(ctx)
		for _, d := range r.all() {
			if !watched[d] {
				watched[d] = true
				watchers.Go(func() { r.watch(ctx, d) })
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// List returns all drives, in the order in which they were first connected.
func (r *Registry) List() []Drive {
	return r.withNumbers(r.list())
}

func (r *Registry) list() []Drive {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []Drive
	for _, d := range slices.SortedFunc(maps.Values(r.drives), byAge) {
		if v, ok := d.view(); ok {
			list = append(list, v)
		}
	}
	return list
}

// Get returns one drive, or a fault.NotFound.
func (r *Registry) Get(serial string) (Drive, error) {
	d, err := r.get(serial)
	if err != nil {
		return Drive{}, err
	}
	return r.withNumbers([]Drive{d})[0], nil
}

func (r *Registry) get(serial string) (Drive, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.drives[serial]; d != nil {
		if v, ok := d.view(); ok {
			return v, nil
		}
	}
	return Drive{}, unknown(serial)
}

// Refused returns the drives that are connected but cannot be used, with the reason.
func (r *Registry) Refused() []Refused {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.refused)
}

// refuse notes what the last scan has left out.
func (r *Registry) refuse(list []Refused) {
	r.mu.Lock()
	same := slices.Equal(r.refused, list)
	r.refused = list
	r.mu.Unlock()
	if !same {
		r.bus.Publish(events.DriveUpdated{})
	}
}

// Numbers returns the number of the tape for each UUID of a volume that is in the
// library.
type Numbers func(ctx context.Context, uuids []string) (map[string]string, error)

// Recognize sets how the registry finds the numbers of tapes. Without it, every
// tape that is not blank is foreign. Call it before Run.
func (r *Registry) Recognize(numbers Numbers) { r.numbers = numbers }

// AnnounceEjects sets who knows which tapes come out of the drives by themselves, so that
// everybody who sees a drive sees that too. of must not wait for anything. Whoever sets it
// publishes events.DriveUpdated when an answer changes. Call it before Run.
func (r *Registry) AnnounceEjects(of func(serial, stay string) Leaving) { r.leaving = of }

// withNumbers finds out which tapes are in the drives, and when they come out. It changes the drives in the
// list, but not what their pointers lead to.
func (r *Registry) withNumbers(list []Drive) []Drive {
	var uuids []string
	for _, d := range list {
		if d.Loaded != nil && d.Loaded.Cartridge.Volume.UUID != "" {
			uuids = append(uuids, d.Loaded.Cartridge.Volume.UUID)
		}
	}
	var known map[string]string
	if r.numbers != nil && len(uuids) > 0 {
		var err error
		if known, err = r.numbers(context.Background(), uuids); err != nil {
			// To call one of our own tapes foreign is safe: nobody erases such a tape
			// without a question.
			r.log.Error("cannot find out which tapes are in the drives", "err", err)
		}
	}
	for i, d := range list {
		if d.Loaded == nil {
			continue
		}
		loaded := *d.Loaded
		loaded.Tape = known[loaded.Cartridge.Volume.UUID]
		loaded.Foreign = !loaded.Blank && loaded.Tape == ""
		if r.leaving != nil {
			loaded.Leaving = r.leaving(d.Serial, loaded.Stay)
		}
		list[i].Loaded = &loaded
	}
	return list
}

// Status returns the last answer of a drive without asking it, for a job that
// waits for a tape. It fails with tape.ErrDriveGone, and with tape.ErrBusy when
// somebody uses the drive or it has not answered yet.
func (r *Registry) Status(serial string) (tape.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.drives[serial]
	switch {
	case d == nil:
		return tape.Status{}, unknown(serial)
	case d.contact == lost:
		return tape.Status{}, tape.ErrDriveGone
	case d.user != nil || d.contact != answered:
		return tape.Status{}, tape.ErrBusy
	}
	return d.status, nil
}

// TapesInUse returns the serial numbers of the drives whose tape must not be left alone now, because
// LTFS has it mounted, or formats or erases it. If the process ends then, LTFS can end with it.
func (r *Registry) TapesInUse() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var serials []string
	for _, d := range slices.SortedFunc(maps.Values(r.drives), byAge) {
		if d.tapeInUse {
			serials = append(serials, d.serial)
		}
	}
	return serials
}

func unknown(serial string) error {
	return fault.New(fault.NotFound, "There is no drive with the serial number %s.", serial)
}

// view returns the drive for callers, and false if it does not exist for them: a
// simulated drive in the catalog of an instance that does not simulate any more.
func (f *facts) view() (Drive, bool) {
	if f.row.Simulated != 0 && f.device == nil {
		return Drive{}, false
	}
	return f.drive(), true
}

func (f *facts) drive() Drive {
	v := Drive{
		DriveInfo: tape.DriveInfo{
			Serial:     f.row.Serial,
			Vendor:     f.row.Vendor,
			Model:      f.row.Model,
			Firmware:   f.row.Firmware,
			Device:     f.row.Device,
			Computer:   f.row.Computer,
			Generation: tape.Generation(f.row.Generation),
			Simulated:  f.row.Simulated != 0,
		},
		Version:      f.row.Version,
		State:        f.state(),
		Loaded:       f.loaded,
		Cleaning:     f.contact == answered && f.status.State == tape.StateCleaning,
		Alerts:       f.status.Alerts,
		AlertsKnown:  f.status.AlertsKnown,
		PowerOnHours: f.status.PowerOnHours,
		Loads:        f.status.Loads,
		AddedAt:      time.Unix(f.row.AddedAt, 0),
	}
	if f.contact == answered {
		v.Calibrating = f.status.Calibrating
	}
	if f.contact != lost {
		v.Temperature = f.status.Temperature
	}
	if f.row.Role != nil {
		v.Role = Role(*f.row.Role)
	}
	v.Dismissed = f.row.Dismissed != 0
	if f.row.CleanedAt != nil {
		v.CleanedAt = time.Unix(*f.row.CleanedAt, 0)
	}
	if f.user != nil {
		v.Job = f.user.job
	}
	return v
}

func (f *facts) state() State {
	switch {
	case f.contact == lost:
		return StateGone
	case f.row.Role == nil:
		return StateNew
	case f.user != nil || f.contact != answered,
		f.status.State == tape.StateMoving, f.status.State == tape.StateCleaning:
		return StateBusy
	case f.status.NeedsCleaning():
		return StateNeedsCleaning
	}
	return StateIdle
}

// change lets f change the facts about a drive. It stores what has to survive a
// restart, makes the change visible and then publishes it, if there is anything
// to see. When f returns an error, nothing has changed.
func (r *Registry) change(d *drive, f func(*facts) error) error {
	r.changing <- struct{}{}
	defer func() { <-r.changing }()
	next := d.facts
	if err := f(&next); err != nil {
		return err
	}
	r.follow(&d.facts, &next)
	if !reflect.DeepEqual(next.row, d.stored) {
		// What the drive says counts, also if the catalog cannot be written. The
		// next change tries to store it again.
		err := r.save(next.row)
		if err == nil {
			d.stored = next.row
		}
		d.saved.report(r.log, "cannot store the state of a tape drive", err, "serial", d.serial)
	}
	if next.seen != d.storedSeen {
		err := r.saveSeen(d.serial, next.seen)
		if err == nil {
			d.storedSeen = next.seen
		}
		d.savedSeen.report(r.log, "cannot store which tape is in a drive", err, "serial", d.serial)
	}

	r.mu.Lock()
	before, was := d.view()
	d.facts = next
	after, is := d.view()
	r.mu.Unlock()
	if was != is || !reflect.DeepEqual(before, after) {
		r.bus.Publish(events.DriveUpdated{Drive: d.serial})
	}
	if before.State != after.State && (before.State == StateGone || after.State == StateGone) {
		r.log.Info("tape drive", "serial", d.serial, "state", after.State, "device", after.Device)
	}
	return nil
}

// follow names the stay of the tape that is in the drive now, see Loaded.Stay, and finds out
// whether a job has used it.
func (r *Registry) follow(before, now *facts) {
	now.see(before)
	if now.loaded == nil {
		return
	}
	stay := ""
	if now.contact == answered && !now.unsure {
		if before.loaded != nil && before.loaded.Stay != "" && before.same(now) {
			stay = before.loaded.Stay
		} else {
			r.stays++
			stay = fmt.Sprintf("%s-%d", r.process, r.stays)
		}
	}
	if now.loaded.Stay != stay || now.loaded.Used != now.seen.used {
		loaded := *now.loaded // others may have the old one
		loaded.Stay, loaded.Used = stay, now.seen.used
		now.loaded = &loaded
	}
}

// same reports whether nothing says that the tape has left the drive or was changed. The
// drive counts how often it has loaded a tape, so a tape that was out between two
// questions is noticed too.
func (f *facts) same(now *facts) bool {
	a, b := &f.loaded.Cartridge, &now.loaded.Cartridge
	return f.device == now.device && reflect.DeepEqual(f.status.Loads, now.status.Loads) &&
		a.Cartridge == b.Cartridge && a.Generation == b.Generation && a.Content == b.Content &&
		a.Volume.UUID == b.Volume.UUID && a.WriteProtected == b.WriteProtected
}

func (r *Registry) save(row gen.Drive) error {
	// It takes milliseconds, so it is not interrupted when the server stops.
	ctx := context.Background()
	return r.store.WriteTx(ctx, func(q *gen.Queries) error {
		return q.UpdateDriveFacts(ctx, gen.UpdateDriveFactsParams{
			Vendor: row.Vendor, Model: row.Model, Firmware: row.Firmware, Device: row.Device, Computer: row.Computer, Generation: row.Generation,
			PowerOnHours: row.PowerOnHours, Loads: row.Loads, TapeAlerts: row.TapeAlerts, CleanedAt: row.CleanedAt, Serial: row.Serial,
		})
	})
}

// scan compares the drives that are connected with the known ones.
func (r *Registry) scan(ctx context.Context) {
	found, err := r.source(ctx)
	if ctx.Err() != nil {
		return
	}
	problems := []error{err}
	listed := map[string]bool{}
	if err == nil {
		known := map[bool]int{} // a simulated drive says nothing about real ones
		for _, d := range r.all() {
			known[d.simulated]++
		}
		var refused []Refused
		var added []tape.Drive
		for _, device := range found {
			info := device.Info()
			if why := tape.Refusal(info, nil); why != "" {
				refused = append(refused, Refused{info, why})
				continue
			}
			if info.Serial == "" || listed[info.Serial] {
				problems = append(problems, fmt.Errorf("%s is ignored, because its serial number %q is empty or used twice", info.Device, info.Serial))
				continue
			}
			listed[info.Serial] = true
			if d := r.find(info.Serial); d != nil {
				r.attach(d, device)
			} else {
				known[info.Simulated]++
				added = append(added, device)
			}
		}
		for _, device := range added {
			// With a single drive there is nothing to decide. Of two, nobody knows which one
			// the user means.
			if err := r.add(device, known[device.Info().Simulated] == 1); err != nil {
				problems = append(problems, err) // the next scan tries again
			}
		}
		r.refuse(refused)
	}
	r.scanned.report(r.log, "cannot find all tape drives", errors.Join(problems...))
	for _, d := range r.all() {
		r.changeUnlessListed(d, err, listed)
	}
}

// changeUnlessListed notes that a drive is gone if the scan did not find it. A
// scan that failed says nothing about a drive that was found before.
func (r *Registry) changeUnlessListed(d *drive, scanFailed error, listed map[string]bool) {
	r.change(d, func(f *facts) error {
		if listed[d.serial] || scanFailed != nil && f.device != nil {
			return errNoChange
		}
		f.device, f.contact, f.loaded = nil, lost, nil
		return nil
	})
}

// errNoChange ends a change that turns out to be unnecessary.
var errNoChange = errors.New("no change")

// attach notes where a known drive is connected now.
func (r *Registry) attach(d *drive, device tape.Drive) {
	err := r.change(d, func(f *facts) error {
		if f.device == device {
			return errNoChange
		}
		f.device = device
		info := device.Info()
		f.row.Vendor, f.row.Model, f.row.Firmware, f.row.Device, f.row.Computer = info.Vendor, info.Model, info.Firmware, info.Device, info.Computer
		f.row.Generation = int64(info.Generation)
		return nil
	})
	if err == nil {
		d.poke()
	}
}

// add stores a drive that was never connected before.
func (r *Registry) add(device tape.Drive, chosen bool) error {
	info := device.Info()
	row := gen.AddDriveParams{
		Serial: info.Serial, Vendor: info.Vendor, Model: info.Model, Firmware: info.Firmware, Device: info.Device, Computer: info.Computer,
		Generation: int64(info.Generation), AddedAt: time.Now().Unix(),
	}
	if info.Simulated {
		row.Simulated = 1
	}
	if chosen {
		row.Role = new(string(RoleAll))
	}
	var d *drive
	ctx := context.Background()
	err := r.store.WriteTx(ctx, func(q *gen.Queries) error {
		stored, err := q.AddDrive(ctx, row)
		if err != nil {
			return err
		}
		d, err = newDrive(stored)
		return err
	})
	if err != nil {
		return fmt.Errorf("store the new drive %s: %w", info.Serial, err)
	}
	d.device = device
	d.seen = seen{known: true} // no job has had this drive
	r.mu.Lock()
	r.drives[info.Serial] = d
	r.mu.Unlock()
	r.log.Info("found a new tape drive", "serial", info.Serial, "model", info.Model, "device", info.Device)
	r.bus.Publish(events.DriveUpdated{Drive: info.Serial})
	return nil
}

// watch asks a drive for its state from time to time.
func (r *Registry) watch(ctx context.Context, d *drive) {
	for {
		r.poll(ctx, d)
		next := time.NewTimer(r.pause(d))
		select {
		case <-ctx.Done():
			next.Stop()
			return
		case <-next.C:
		case <-d.wake:
			next.Stop()
		}
	}
}

// Calm is a drive that must be asked less often than every two seconds.
type Calm interface {
	// PollEvery is how long the registry waits between two calls of Status.
	PollEvery() time.Duration
}

// pause is the time until the next question to a drive.
func (r *Registry) pause(d *drive) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := d.device.(Calm); ok {
		return c.PollEvery()
	}
	return pollEvery
}

// poke makes watch ask at once.
func (d *drive) poke() {
	select {
	case d.wake <- struct{}{}:
	default: // it will already
	}
}

// poll asks a drive for its state, unless somebody uses it.
func (r *Registry) poll(ctx context.Context, d *drive) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &poll{cancel: cancel, done: make(chan struct{})}
	r.mu.Lock()
	device := d.device
	if d.user != nil || device == nil {
		r.mu.Unlock()
		return
	}
	d.asking = p
	r.mu.Unlock()

	status, err := device.Status(ctx)
	if ctx.Err() == nil {
		r.note(d, device, status, err)
	}

	r.mu.Lock()
	d.asking = nil
	r.mu.Unlock()
	close(p.done)
}

// note takes over the answer of Status.
func (r *Registry) note(d *drive, device tape.Drive, status tape.Status, err error) {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return
	case errors.Is(err, tape.ErrDriveGone), errors.Is(err, tape.ErrBusy):
	case err != nil:
		// It says nothing about the drive, so what is known stays, except for the stay.
		d.asked.report(r.log, "cannot read the state of a tape drive", err, "serial", d.serial)
		r.change(d, func(f *facts) error {
			if f.device != device || f.unsure {
				return errNoChange
			}
			f.unsure = true
			return nil
		})
		return
	default:
		d.asked.report(r.log, "", nil)
	}
	r.change(d, func(f *facts) error {
		if f.device != device {
			return errNoChange // it was attached again in the meantime
		}
		switch {
		case errors.Is(err, tape.ErrDriveGone):
			f.contact, f.loaded = lost, nil
		case err != nil:
			f.contact = occupied
		default:
			alerts := []byte(alertsUnknown)
			if status.AlertsKnown {
				if alerts, err = json.Marshal(append([]tape.Alert{}, status.Alerts...)); err != nil {
					return err
				}
			}
			if len(status.Alerts) == 0 {
				status.Alerts = nil // so that two answers without alerts are the same
			}
			f.contact, f.unsure, f.status, f.loaded = answered, false, status, describe(status.Tape)
			f.row.PowerOnHours, f.row.Loads, f.row.TapeAlerts = convert[int64](status.PowerOnHours), convert[int64](status.Loads), string(alerts)
			// A drive forgets its own date when it is connected again.
			if at := status.CleanedAt; !at.IsZero() && (f.row.CleanedAt == nil || *f.row.CleanedAt < at.Unix()) {
				f.row.CleanedAt = new(at.Unix())
			}
		}
		return nil
	})
}

func (r *Registry) find(serial string) *drive {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drives[serial]
}

func (r *Registry) all() []*drive {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.SortedFunc(maps.Values(r.drives), byAge)
}

func byAge(a, b *drive) int {
	return cmp.Or(cmp.Compare(a.addedAt, b.addedAt), cmp.Compare(a.serial, b.serial))
}

// problemLog writes a problem to the log when it begins or changes, and not each
// time it is found again.
type problemLog struct {
	mu   sync.Mutex
	last string
}

// report logs err unless it is the same as in the last call. nil means that the
// problem is over.
func (p *problemLog) report(log *slog.Logger, message string, err error, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	text := ""
	if err != nil {
		text = err.Error()
	}
	if text != p.last && err != nil {
		log.Error(message, append(args, "err", err)...)
	}
	p.last = text
}
