package lab

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// The routes to the drive. The order matters: the ones that can disturb LTFS
// come last.
const (
	routeAttributes = "attributes" // extended attributes of the mounted tape
	routeSG         = "sg"         // /dev/sg*, which LTFS opens for itself alone
	routeBSG        = "bsg"        // /dev/bsg/*
	routeNST        = "nst"        // /dev/nst*, whose driver sends commands of its own
	routeNone       = "none"       // nothing is read, for comparison
)

var allRoutes = []string{routeAttributes, routeSG, routeBSG, routeNST}

// The states of the drive in which the routes are tried.
const (
	stateBefore  = "not mounted"
	stateIdle    = "mounted, idle"
	stateWriting = "mounted, writing"
	stateAfter   = "unmounted again"
)

type sgioResults struct {
	Phases []*phase `json:"phases"`
	// Clearing is whether reading the TapeAlert flags clears them.
	Clearing *clearing   `json:"tape_alert_clearing,omitempty"`
	Labels   []labelTest `json:"write_attribute"`
	// Compared files were written while the drive was asked, and Damaged of them
	// came back different.
	Compared int `json:"files_compared"`
	Damaged  int `json:"files_damaged"`
}

// phase is a period in which one route was used in one state.
type phase struct {
	Number   int     `json:"number"`
	State    string  `json:"state"`
	Route    string  `json:"route"`
	Seconds  float64 `json:"seconds"`
	OpenErr  string  `json:"open_error,omitempty"`
	Attempts int     `json:"attempts"`
	OK       int     `json:"ok"`
	// Reads has each kind of reading.
	Reads   map[string]*readStats `json:"reads,omitempty"`
	Longest float64               `json:"longest_read_ms"`

	// Only while writing.
	MBps         float64 `json:"written_mb_s,omitempty"`
	LongestWrite float64 `json:"longest_write_ms,omitempty"`
	// Compared is the speed relative to the quiet phases around it, in percent.
	Compared     float64   `json:"speed_compared_to_quiet_percent,omitempty"`
	LTFSProblems []problem `json:"ltfs_problems,omitempty"`
	WriteError   string    `json:"write_error,omitempty"`
}

type readStats struct {
	Attempts int            `json:"attempts"`
	OK       int            `json:"ok"`
	Errors   map[string]int `json:"errors,omitempty"` // how often each one came
	Last     string         `json:"last_value,omitempty"`
}

// works says whether everything was read at least once and nothing failed.
func (p *phase) works() string {
	switch {
	case p.OpenErr != "":
		return "cannot be opened: " + p.OpenErr
	case p.OK == 0:
		return "does not work: " + p.firstError()
	case p.OK < p.Attempts:
		var bad []string
		for _, name := range readNames() {
			if s := p.Reads[name]; s != nil && s.OK < s.Attempts {
				bad = append(bad, fmt.Sprintf("%s %d of %d", name, s.Attempts-s.OK, s.Attempts))
			}
		}
		return "works partly; failed: " + strings.Join(bad, ", ")
	}
	return "works"
}

// firstError returns the error of the first kind of reading that failed.
func (p *phase) firstError() string {
	for _, name := range readNames() {
		if s := p.Reads[name]; s != nil && len(s.Errors) > 0 {
			return slices.Sorted(maps.Keys(s.Errors))[0]
		}
	}
	return "no answer"
}

// clearing is the answer to: may two programs read the TapeAlert flags?
type clearing struct {
	Before       []string `json:"before"`
	AfterReading []string `json:"after_reading_page_12h_again"`
	FromPage2E   []string `json:"from_page_2eh"`
	AfterPage2E  []string `json:"page_12h_after_page_2eh"`
	LTFSSays     string   `json:"ltfs_media_storage_alert"` // a bit field that LTFS keeps
	Verdict      string   `json:"verdict"`
	Error        string   `json:"error,omitempty"`
}

// labelTest writes the bar code into the cartridge memory and reads it again.
type labelTest struct {
	When    string `json:"when"`
	Wrote   string `json:"wrote"`
	Read    string `json:"read_back"`
	OK      bool   `json:"ok"`
	Outcome string `json:"outcome"`
}

// labBarcode begins the bar codes of these tests.
const labBarcode = "LAB"

// reads is what every route is asked for.
var reads = []struct {
	name string
	page byte // 0 for the cartridge memory
	read func(*scsi.Device) (string, error)
}{
	{"bytes written (log page 0Ch)", pageSequential, func(d *scsi.Device) (string, error) {
		params, err := d.LogPage(pageSequential)
		var c counters
		c.take(pageSequential, params)
		return fmt.Sprintf("%v MB", megabytes(c.HostBytes)), err
	}},
	{"repositions (log page 34h)", pagePerformance, func(d *scsi.Device) (string, error) {
		params, err := d.LogPage(pagePerformance)
		var c counters
		c.take(pagePerformance, params)
		return fmt.Sprintf("%v per 100 MB", value(c.RepositionsPer100MB)), err
	}},
	{"TapeAlert (log page 12h)", pageAlerts, func(d *scsi.Device) (string, error) {
		alerts, err := d.TapeAlerts()
		return fmt.Sprintf("%d flags %s", len(alerts), strings.Join(alertNames(alerts), ", ")), err
	}},
	{"cartridge memory (READ ATTRIBUTE)", 0, func(d *scsi.Device) (string, error) {
		as, err := d.Attributes(0)
		return fmt.Sprintf("%d attributes", len(as)), err
	}},
}

func readNames() (names []string) {
	for _, r := range reads {
		names = append(names, r.name)
	}
	return names
}

type sgioOptions struct {
	targetOptions
	seconds, interval  time.Duration
	routes             string
	rate               float64
	buffer, fileSize   size
	pressEject, labels bool
}

func (l *lab) sgio(ctx context.Context, args []string) (err error) {
	var o sgioOptions
	fs := l.flags("sgio", sgioHelp)
	o.register(fs, true)
	fs.DurationVar(&o.seconds, "phase", 0, "how long each phase of the writing lasts, as a `time` (default: 1m, or 2s for a directory)")
	fs.DurationVar(&o.interval, "interval", time.Second, "`time` between two rounds of reading")
	fs.StringVar(&o.routes, "routes", strings.Join(allRoutes, ","), "the `routes` to try")
	fs.Float64Var(&o.rate, "rate", 0, "limit the writing to this many `MB/s` (default: as fast as the drive, or 20 for a directory)")
	fs.Var(&o.buffer, "buffer", "`size` of the buffer before the tape (default: 1GB, or 32MB for a directory)")
	fs.Var(&o.fileSize, "file-size", "`size` of each file (default: 500MB, or 10MB for a directory)")
	fs.BoolVar(&o.pressEject, "press-eject", false, "ask you to press the eject button once, so that there is a TapeAlert flag to clear")
	fs.BoolVar(&o.labels, "labels", true, "write a bar code into the cartridge memory before, during and after the mount")
	if err := parse(fs, args); err != nil {
		return err
	}
	routes, err := list(o.routes, func(s string) (string, error) {
		if !slices.Contains(allRoutes, s) {
			return "", fmt.Errorf("unknown route %q; there are %s", s, strings.Join(allRoutes, ", "))
		}
		return s, nil
	})
	if err != nil {
		return err
	}
	o.defaults()
	if o.interval < 10*time.Millisecond || o.seconds < 2*o.interval {
		return errors.New("--interval must be at least 10ms, and --phase twice as long")
	}

	results := &sgioResults{Phases: []*phase{}, Labels: []labelTest{}}
	ctx, r, err := l.newReport(ctx, "sgio", o.report, results, func() string { return sgioSummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	run := &sgioRun{l: l, r: r, o: o, results: results}
	if run.reads, err = r.table("reads.csv", "phase", "state", "route", "second", "what", "ok", "ms", "value", "error"); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, run.reads.close()) }()
	if run.samples, err = r.table("samples.csv", "phase", "state", "route", "second", "written_mb", "longest_write_ms", "buffer_percent"); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, run.samples.close()) }()
	for _, name := range allRoutes {
		if slices.Contains(routes, name) {
			run.routes = append(run.routes, name)
		}
	}

	t, err := o.open(ctx, l, r)
	if err != nil {
		return err
	}
	r.change(func() { r.content.Target = t })
	run.t = t
	return run.all(ctx)
}

func (o *sgioOptions) defaults() {
	phase, buffer, file, rate := time.Minute, size(gb), size(5e8), 0.0
	if o.dir != "" || o.ltfsDir != "" {
		phase, buffer, file, rate = 2*time.Second, 32e6, 1e7, 20
	}
	if o.seconds == 0 {
		o.seconds = phase
	}
	if o.buffer == 0 {
		o.buffer = buffer
	}
	if o.fileSize == 0 {
		o.fileSize = file
	}
	if o.rate == 0 {
		o.rate = rate
	}
}

type sgioRun struct {
	l       *lab
	r       *report
	o       sgioOptions
	t       *target
	v       volume // nil while the tape is not mounted
	routes  []string
	pages   []byte // that LTFS may ask the drive for; nil if unknown
	results *sgioResults

	reads, samples *table
	writing        *background // nil while nothing is written
	// during has for each phase of the writing a file that was open in it.
	during []int
}

func (run *sgioRun) all(ctx context.Context) (err error) {
	if err := run.t.prepare(ctx, &run.o.targetOptions, run.r); err != nil {
		return err
	}
	if err := run.shortPhases(ctx, stateBefore); err != nil {
		return err
	}
	run.label(ctx, "before the mount, through /dev/sg*", labBarcode+"001L5", run.writeLabel, run.readLabel)

	mount := func(opts ltfs.MountOptions) error {
		run.r.say("Mounting the tape.")
		v, err := run.t.mount(ctx, run.r, opts)
		if err == nil {
			run.v = v
		}
		return err
	}
	unmount := func() error {
		if run.v == nil {
			return nil
		}
		run.r.say("Unmounting the tape.")
		v := run.v
		run.v = nil
		return stop(v)
	}
	defer func() { err = errors.Join(err, unmount()) }()

	if err := mount(ltfs.MountOptions{}); err != nil {
		return err
	}
	run.pages, _ = scsi.New(attributeTransport{run.v.Dir(), run.l.getAttribute}).LogPages()
	if err := run.shortPhases(ctx, stateIdle); err != nil {
		return err
	}
	if err := run.whileWriting(ctx); err != nil {
		return err
	}
	run.label(ctx, "while mounted, through LTFS", labBarcode+"002L5", func(_ context.Context, code string) error {
		return run.l.setAttribute(run.v.Dir(), attributeBarcode, code)
	}, run.readLabel)
	if err := run.clear(ctx); err != nil {
		return err
	}
	if err := unmount(); err != nil {
		return err
	}
	run.label(ctx, "after the unmount: is the one from LTFS still there?", "", nil, run.readLabel)
	if err := run.shortPhases(ctx, stateAfter); err != nil {
		return err
	}
	run.label(ctx, "after the unmount, through /dev/sg*", labBarcode+"003L5", run.writeLabel, run.readLabel)

	// The label must not harm the volume, and the files must be good.
	if err := mount(ltfs.MountOptions{ReadOnly: true}); err != nil {
		return err
	}
	if err := run.compare(ctx); err != nil {
		return err
	}
	if err := unmount(); err != nil {
		return err
	}
	run.label(ctx, "after another mount: is it still there?", "", nil, run.readLabel)
	return run.r.save()
}

// device opens a route.
func (run *sgioRun) device(ctx context.Context, route string) (*scsi.Device, error) {
	path := ""
	if d := run.t.Drive; d != nil {
		path = map[string]string{routeSG: d.SG, routeBSG: d.BSG, routeNST: d.NST}[route]
	}
	switch {
	case route == routeAttributes && run.v == nil:
		return nil, errors.New("the tape is not mounted")
	case route == routeAttributes:
		return scsi.New(attributeTransport{run.v.Dir(), run.l.getAttribute}), nil
	case run.t.Drive == nil:
		return nil, errors.New("a directory has no drive")
	case path == "":
		return nil, errors.New("the kernel has no such device for the drive")
	case route == routeSG && run.v != nil:
		return run.l.openSCSI(path) // LTFS has it, and that is the result
	case route == routeSG:
		return openFree(ctx, run.r.say, run.l.openSCSI, path)
	}
	return run.l.openRoute(route, path)
}

// shortPhases tries every route a few times while nothing is written.
func (run *sgioRun) shortPhases(ctx context.Context, state string) error {
	for _, route := range run.routes {
		if route == routeAttributes && run.v == nil {
			continue
		}
		if err := run.phase(ctx, state, route, 3*run.o.interval); err != nil {
			return err
		}
	}
	return run.r.save()
}

// phase reads through a route again and again for some time.
func (run *sgioRun) phase(ctx context.Context, state, route string, lasting time.Duration) (err error) {
	p := &phase{Number: len(run.results.Phases) + 1, State: state, Route: route, Reads: map[string]*readStats{}}
	run.r.change(func() { run.results.Phases = append(run.results.Phases, p) })
	start := time.Now()
	var dev *scsi.Device
	if route != routeNone {
		// /dev/nst* can be open only once, so the two do not overlap.
		d, openErr := run.device(ctx, route)
		if openErr == nil {
			if err := run.recordedRound(p, d, start); err != nil {
				return err
			}
			d, openErr = run.device(ctx, route)
		}
		if openErr != nil {
			run.r.change(func() { p.OpenErr = openErr.Error() })
			if err := run.reads.add(p.Number, state, route, 0, "open", false, 0, nil, openErr); err != nil {
				return err
			}
			run.r.say("%s, route %s: cannot be opened: %v", state, route, openErr)
			return nil
		}
		dev = d
		defer func() { err = errors.Join(err, dev.Close()) }()
	}
	if run.writing != nil {
		run.writing.watch(p.Number, state, route)
	}

	ticker := time.NewTicker(run.o.interval)
	defer ticker.Stop()
	end := time.NewTimer(lasting)
	defer end.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-end.C:
			break loop
		case <-ticker.C:
		}
		if run.writing != nil {
			if err := run.writing.failed(); err != nil {
				run.r.change(func() { p.WriteError = err.Error() })
				return fmt.Errorf("the writing failed while the drive was read through the route %s: %w", route, err)
			}
		}
		if dev != nil {
			if err := run.round(p, dev, start); err != nil {
				return err
			}
		}
	}
	run.r.change(func() {
		p.Seconds = round(time.Since(start).Seconds(), 1)
		if run.writing != nil {
			p.MBps, p.LongestWrite = run.writing.speed()
		}
	})
	time.Sleep(settle)
	run.r.change(func() { p.LTFSProblems = run.r.messages.shared.between(start, time.Now()) })
	said := ""
	if run.writing != nil {
		said = fmt.Sprintf(", %.1f MB/s", p.MBps)
	}
	if route == routeNone {
		run.r.say("%s, nothing is read%s", state, said)
	} else {
		run.r.say("%s, route %s: %s%s", state, route, p.works(), said)
	}
	return nil
}

// settle is how late a message of LTFS can be. It comes through a file, and it
// must not be counted in the next phase.
const settle = 300 * time.Millisecond

// recordedRound is the first round of a phase. The commands and their answers go
// into files that can become test fixtures. It closes the device.
func (run *sgioRun) recordedRound(p *phase, dev *scsi.Device, start time.Time) error {
	raw, err := os.MkdirTemp("", "tapeshelf-lab-")
	if err != nil {
		return errors.Join(err, dev.Close())
	}
	defer os.RemoveAll(raw)
	err = errors.Join(dev.Record(raw), run.round(p, dev, start), dev.Close())
	_, saveErr := run.r.saveRecordings(raw, filepath.Join(run.r.dir, fmt.Sprintf("scsi-phase-%02d-%s", p.Number, p.Route)))
	return errors.Join(err, saveErr)
}

// round reads everything once.
func (run *sgioRun) round(p *phase, dev *scsi.Device, start time.Time) error {
	for _, r := range reads {
		// See scsi.Device.LogPages. Without a list, the errors are the result.
		if p.Route == routeAttributes && r.page != 0 && run.pages != nil && !slices.Contains(run.pages, r.page) {
			continue
		}
		began := time.Now()
		got, err := r.read(dev)
		took := round(float64(time.Since(began).Microseconds())/1000, 1)
		if err != nil {
			got = ""
		}
		run.r.change(func() {
			s := p.Reads[r.name]
			if s == nil {
				s = &readStats{Errors: map[string]int{}}
				p.Reads[r.name] = s
			}
			p.Attempts++
			s.Attempts++
			p.Longest = max(p.Longest, took)
			if err != nil {
				s.Errors[err.Error()]++
				return
			}
			p.OK++
			s.OK++
			s.Last = got
		})
		var text any
		if err != nil {
			text = err.Error()
		}
		if err := run.reads.add(p.Number, p.State, p.Route, round(began.Sub(start).Seconds(), 2), r.name, err == nil, took, got, text); err != nil {
			return err
		}
	}
	return nil
}

// whileWriting tries the routes while files are written, each between two quiet
// phases.
func (run *sgioRun) whileWriting(ctx context.Context) (err error) {
	buffer := int64(run.o.buffer)
	if spare := run.r.content.Environment.AvailableMB*1e6 - spareMemory; run.t.Drive != nil && spare > 0 {
		buffer = min(buffer, spare)
	}
	phases := 2*len(run.routes) + 1
	run.r.say("Writing for about %s, as fast as it goes.", about(time.Duration(phases)*run.o.seconds+30*time.Second))
	folder := filepath.Join(run.v.Dir(), run.folder())
	if err := os.Mkdir(folder, 0o755); err != nil {
		return err
	}
	run.writing = startWriting(ctx, flow{dst: &fileSink{dir: folder, space: run.t.space}, arena: make([]byte, max(buffer, 4*defaultWrite)), block: int(defaultWrite), rate: run.o.rate * 1e6},
		int64(run.o.fileSize), run.samples)
	// Every phase is about a stream that is already flowing.
	if err := run.writing.flowing(ctx); err != nil {
		return errors.Join(err, run.writing.stop())
	}
	first := len(run.results.Phases)
	err = run.phase(ctx, stateWriting, routeNone, run.o.seconds)
	for _, route := range run.routes {
		if err != nil {
			break
		}
		err = run.phase(ctx, stateWriting, route, run.o.seconds)
		run.during = append(run.during, int(run.writing.written()/int64(run.o.fileSize)))
		if err == nil {
			err = run.phase(ctx, stateWriting, routeNone, run.o.seconds)
		}
		err = errors.Join(err, run.r.save())
	}
	run.r.change(func() { compareSpeeds(run.results.Phases[first:]) })
	run.r.say("Finishing the last file and writing the index.")
	err = errors.Join(err, run.writing.stop())
	run.writing = nil
	if err != nil {
		return err
	}
	_, err = run.v.Sync(ctx)
	return errors.Join(err, run.r.save())
}

func (run *sgioRun) folder() string {
	return "sgio-" + run.r.content.Started.Format("20060102-150405")
}

// compareSpeeds sets the speed of each phase against the quiet ones next to it.
func compareSpeeds(phases []*phase) {
	for i, p := range phases {
		if p.Route == routeNone || p.MBps == 0 {
			continue
		}
		sum, n := 0.0, 0.0
		for _, j := range []int{i - 1, i + 1} {
			if j >= 0 && j < len(phases) && phases[j].Route == routeNone && phases[j].MBps > 0 {
				sum, n = sum+phases[j].MBps, n+1
			}
		}
		if n > 0 {
			p.Compared = round(100*p.MBps/(sum/n), 1)
		}
	}
}

// background writes files until it is stopped.
type background struct {
	meter   *meter
	done    chan struct{} // closed after the last file
	enough  chan struct{} // closed to end
	sampled chan struct{}
	samples *table

	mu           sync.Mutex
	err          error
	phase        int
	state, route string
	from         time.Time
	before       int64
	longest      time.Duration
}

func startWriting(ctx context.Context, f flow, fileSize int64, samples *table) *background {
	w := &background{meter: newMeter(stallFrom), done: make(chan struct{}), enough: make(chan struct{}), sampled: make(chan struct{}), samples: samples}
	f.meter = w.meter
	f.src = &generated{prefix: filePrefix, size: fileSize, count: -1, stop: w.enough}
	go func() {
		defer close(w.done)
		w.fail(f.run(ctx))
	}()
	go w.sample()
	return w
}

// filePrefix begins the names of the files of sgio.
const filePrefix = "sgio-"

func (w *background) fail(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.err = errors.Join(w.err, err)
}

func (w *background) failed() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// sample writes a line every second, or four during a short trial.
func (w *background) sample() {
	defer close(w.sampled)
	ticker := time.NewTicker(sampleEvery / 4)
	defer ticker.Stop()
	for i := 1; ; i++ {
		select {
		case <-w.done:
			return
		case <-ticker.C:
		}
		m := w.meter.now()
		w.mu.Lock()
		w.longest = max(w.longest, m.longest)
		phase, state, route := w.phase, w.state, w.route
		w.mu.Unlock()
		if err := w.samples.add(phase, state, route, round(time.Since(w.meter.begin).Seconds(), 2), m.written/1e6, m.longest.Milliseconds(), round(100*m.level, 0)); err != nil {
			w.fail(err)
		}
	}
}

// flowing waits until the stream has left the buffer.
func (w *background) flowing(ctx context.Context) error {
	for w.written() == 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.done:
			return errors.Join(w.failed(), errors.New("the writing ended before it began"))
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

func (w *background) written() int64 {
	w.meter.mu.Lock()
	defer w.meter.mu.Unlock()
	return w.meter.written
}

// watch begins to measure a phase, and speed returns its result.
func (w *background) watch(phase int, state, route string) {
	written := w.written()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.phase, w.state, w.route, w.from, w.before, w.longest = phase, state, route, time.Now(), written, 0
}

func (w *background) speed() (mbps, longestWrite float64) {
	written := w.written()
	w.mu.Lock()
	defer w.mu.Unlock()
	return rateOf(written-w.before, time.Since(w.from)), float64(w.longest.Milliseconds())
}

// stop waits for the end of the current file.
func (w *background) stop() error {
	close(w.enough)
	<-w.done
	<-w.sampled
	return w.failed()
}

// clear finds out whether reading the TapeAlert flags clears them. It goes
// through LTFS, the only route that is sure not to disturb it.
func (run *sgioRun) clear(ctx context.Context) error {
	c := &clearing{Verdict: "not tested"}
	run.r.change(func() { run.results.Clearing = c })
	dev := scsi.New(attributeTransport{run.v.Dir(), run.l.getAttribute})
	var failed error
	alerts := func(read func() ([]scsi.TapeAlert, error)) []string {
		flags, err := read()
		if err != nil && failed == nil {
			failed = err
		}
		return alertNames(flags)
	}
	before := alerts(dev.TapeAlerts)
	if failed == nil && len(before) == 0 && run.o.pressEject {
		run.r.say("*** Press the eject button of the drive ONCE, briefly. Do not hold it. Waiting for a minute. ***")
		for end := time.Now().Add(time.Minute); len(before) == 0 && failed == nil && time.Now().Before(end); {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			before = alerts(dev.TapeAlerts)
		}
		run.r.say("Flags now: %d. You need not press it again.", len(before))
	}
	if failed == nil {
		again, cleared := alerts(dev.TapeAlerts), alerts(dev.TapeAlertsAndClear)
		after := alerts(dev.TapeAlerts)
		said, err := run.l.getAttribute(run.v.Dir(), attributeAlerts)
		if err != nil {
			said = []byte(err.Error())
		}
		run.r.change(func() {
			c.Before, c.AfterReading, c.FromPage2E, c.AfterPage2E, c.LTFSSays = before, again, cleared, after, string(said)
			c.Verdict = clearingVerdict(before, again, after)
		})
	}
	if failed != nil {
		run.r.change(func() { c.Verdict, c.Error = "could not be tested", failed.Error() })
	}
	run.r.say("TapeAlert: %s", c.Verdict)
	return run.r.save()
}

func clearingVerdict(before, again, after []string) string {
	switch {
	case len(before) == 0:
		return "inconclusive, because no flag was set"
	case len(again) == 0:
		return "reading page 12h clears the flags"
	case len(after) == 0:
		return "reading page 12h leaves the flags, and reading page 2Eh clears them"
	}
	return "reading page 12h leaves the flags, and so does page 2Eh"
}

// writeLabel and readLabel use the cartridge memory while the tape is not
// mounted. readLabel also works while it is, through LTFS.
func (run *sgioRun) writeLabel(ctx context.Context, code string) error {
	if run.t.Drive == nil {
		return errors.New("a directory has no cartridge memory")
	}
	dev, err := openFree(ctx, run.r.say, run.l.openWritable, run.t.Drive.SG)
	if err != nil {
		return err
	}
	return errors.Join(dev.WriteLabel(run.t.id.Cartridge.Serial, scsi.Label{Barcode: code}), dev.Close())
}

func (run *sgioRun) readLabel(ctx context.Context) (string, error) {
	route := routeSG
	if run.v != nil {
		route = routeAttributes
	}
	dev, err := run.device(ctx, route)
	if err != nil {
		return "", err
	}
	as, err := dev.Attributes(0)
	return as.Text(scsi.AttrBarcode), errors.Join(err, dev.Close())
}

// label writes a bar code and reads it back. Without write it expects the last
// one that was stored. A failure is a result and not an error.
func (run *sgioRun) label(ctx context.Context, when, code string, write func(context.Context, string) error, read func(context.Context) (string, error)) {
	if !run.o.labels {
		return
	}
	test := labelTest{When: when, Wrote: code}
	var err error
	if write != nil {
		err = write(ctx, code)
	} else {
		for _, l := range run.results.Labels {
			if l.Wrote != "" && l.OK {
				code = l.Wrote
			}
		}
	}
	if err == nil {
		test.Read, err = read(ctx)
	}
	switch {
	case err != nil:
		test.Outcome = err.Error()
	case code == "":
		test.Outcome = "nothing was stored before"
	case test.Read != code:
		test.Outcome = "the cartridge memory has another bar code"
	default:
		test.OK, test.Outcome = true, "stored"
	}
	run.r.change(func() { run.results.Labels = append(run.results.Labels, test) })
	run.r.say("Cartridge memory %s: %s", when, test.Outcome)
}

// compare reads back one file from each phase in which the drive was asked.
func (run *sgioRun) compare(ctx context.Context) error {
	for _, i := range slices.Compact(slices.Sorted(slices.Values(run.during))) {
		name := fmt.Sprintf("%s%06d.bin", filePrefix, i)
		path := filepath.Join(run.v.Dir(), run.folder(), name)
		if _, err := os.Stat(path); err != nil {
			continue // the stream ended before this file
		}
		run.r.say("Comparing %s", name)
		err := compareContent(ctx, path, name, int64(run.o.fileSize))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		run.r.change(func() {
			run.results.Compared++
			if err != nil {
				run.results.Damaged++
			}
		})
		if err != nil {
			run.r.note("%s is damaged: %v", name, err)
		}
	}
	return nil
}

func sgioSummary(results *sgioResults) string {
	var b strings.Builder
	for _, p := range results.Phases {
		what := p.Route
		if what == routeNone {
			what = "-"
		}
		fmt.Fprintf(&b, "%-17s %-11s", p.State, what)
		if p.State == stateWriting && p.OpenErr == "" {
			fmt.Fprintf(&b, "%6.1f MB/s", p.MBps)
			if p.Compared > 0 {
				fmt.Fprintf(&b, " (%3.0f %% of quiet)", p.Compared)
			} else {
				b.WriteString("                 ")
			}
			fmt.Fprintf(&b, "  longest write %5.0f ms  %d LTFS problems  ", p.LongestWrite, len(p.LTFSProblems))
		}
		if p.Route != routeNone {
			b.WriteString(p.works())
			if p.Attempts > 0 {
				fmt.Fprintf(&b, ", longest read %.0f ms", p.Longest)
			}
		}
		b.WriteString("\n")
	}
	if c := results.Clearing; c != nil {
		fmt.Fprintf(&b, "\nTapeAlert: %s\n", c.Verdict)
	}
	b.WriteString("\nBar code in the cartridge memory:\n")
	for _, t := range results.Labels {
		fmt.Fprintf(&b, "  %s: %s\n", t.When, t.Outcome)
	}
	fmt.Fprintf(&b, "\n%d files that were written meanwhile were read back, %d of them damaged.\n", results.Compared, results.Damaged)
	return b.String()
}
