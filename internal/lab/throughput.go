package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// throughputResults is the matrix with what came out.
type throughputResults struct {
	Path string `json:"path"` // "ltfs", "raw" or "directory"
	// Source is "generated", or "directory" for real files.
	Source string `json:"source"`
	// SourceFilesystem is "nfs", "cifs" or "fuse" for a share, or a number of the
	// kernel.
	SourceFilesystem string `json:"source_filesystem,omitempty"`
	Planned          matrix `json:"planned"`
	// Compression is whether LTFS switched the compression of the drive on. The
	// generated data does not compress either way; compression_ratio in the
	// counters shows it.
	Compression string `json:"ltfs_compression,omitempty"`
	BlockSize   string `json:"ltfs_block_size,omitempty"`
	// Repositions says where the numbers about repositions come from.
	Repositions string       `json:"repositions_from"`
	SourceAlone *sourceSpeed `json:"source_alone,omitempty"`
	Cases       []caseResult `json:"cases"`
}

// sourceSpeed is the reader of the pipeline without a tape. If it is not much
// faster than the tape, the cases measure the source.
type sourceSpeed struct {
	Bytes         int64   `json:"bytes"`
	MBps          float64 `json:"mb_s"`
	SlowestSecond float64 `json:"slowest_second_mb_s"`
	LongestPause  float64 `json:"longest_pause_seconds"`
}

// caseResult is what one case showed. Times are in seconds, and MB are 10^6 bytes.
type caseResult struct {
	testCase
	Error string `json:"error,omitempty"`

	Primed      float64 `json:"priming_seconds"` // before the files started
	Writing     float64 `json:"writing_seconds"` // from the first write to the end of the last one
	Sync        float64 `json:"sync_seconds"`    // until LTFS and the drive had everything on the tape
	BytesOut    int64   `json:"bytes_written"`
	AcceptedMB  float64 `json:"accepted_mb_s"` // into LTFS and the memory of the drive, without the sync
	ToTapeMB    float64 `json:"to_tape_mb_s"`  // with the sync
	EmptyAfter  float64 `json:"buffer_empty_after_seconds,omitempty"`
	AfterEmpty  float64 `json:"mb_s_after_buffer_was_empty,omitempty"`
	WaitingData float64 `json:"waiting_for_data_seconds"`

	// Blocked are pauses in which the drive took nothing although data was there.
	Blocked stallSummary `json:"blocked"`
	// Starved are pauses in which the pipeline had no data.
	Starved stallSummary `json:"starved"`

	Repositions *repositions `json:"repositions,omitempty"`
	Before      *counters    `json:"counters_before,omitempty"`
	After       *counters    `json:"counters_after,omitempty"`
	CounterErr  string       `json:"counter_error,omitempty"`

	// Processor time per second, so 1 is one core.
	LTFSCores float64 `json:"ltfs_cores"`
	SelfCores float64 `json:"pipeline_cores"`
}

// repositions sums up the counter of the drive over a case.
type repositions struct {
	Samples int     `json:"samples"`
	Mean    float64 `json:"mean_per_100mb"`
	Max     uint64  `json:"max_per_100mb"`
	Last    uint64  `json:"last_per_100mb"`
}

// stallFrom is how long the stream must pause to count as a stall.
const stallFrom = time.Second

// sampleEvery is the time between two lines of samples.csv. readCountersEvery is
// longer, because the drive updates its counters only every 100 MB.
const (
	sampleEvery       = time.Second
	readCountersEvery = 2 * time.Second
)

func (l *lab) throughput(ctx context.Context, args []string) (err error) {
	var o targetOptions
	var d dimensions
	fs := l.flags("throughput", throughputHelp)
	o.register(fs, true)
	name := fs.String("matrix", "", "prepared `name`: quick, standard, source, raw or tiny (default: quick; source with --source; raw with --raw; tiny for a directory)")
	fs.StringVar(&d.rates, "rates", "", "own matrix: source limits in MB/s, such as 20,40,unlimited")
	fs.StringVar(&d.buffers, "buffers", "", "own matrix: buffer `sizes`, such as 1GB,2GB")
	fs.StringVar(&d.blocks, "writes", "", "own matrix: `sizes` of one write, such as 256KiB,1MiB")
	fs.BoolVar(&d.refill, "refill", false, "in every case, wait for a full buffer again when it ran empty")
	fs.Var(&d.caseSize, "case-size", "write this `size` in every case (default: enough for 5 minutes)")
	fs.Var(&d.fileSize, "file-size", "split each case into files of this `size` (default: one large file)")
	sourceDir := fs.String("source", "", "read real files from this `directory`, such as a network share, instead of generated data")
	raw := fs.Bool("raw", false, "write straight to /dev/nst* without LTFS. The tape is no LTFS tape afterwards")
	planOnly := fs.Bool("plan", false, "show the cases, the time and the tape they need, and stop")
	if err := parse(fs, args); err != nil {
		return err
	}

	m, err := chooseMatrix(*name, d, *raw, *sourceDir != "", o.dir != "" || o.ltfsDir != "")
	if err != nil {
		return err
	}
	if *planOnly {
		fmt.Fprint(l.out, m.plan(*raw))
		return nil
	}
	if *raw && (o.appendTo || o.ltfsDir != "") {
		return errors.New("--raw writes from the beginning of a real tape, so it does not go with --append or --ltfs-dir")
	}
	var files []realFile
	var available int64
	if *sourceDir != "" {
		if files, available, err = findFiles(*sourceDir); err != nil {
			return err
		}
	}

	results := &throughputResults{Path: "ltfs", Source: "generated", Planned: m, Cases: []caseResult{}}
	if *sourceDir != "" {
		results.Source = "directory"
	}
	ctx, r, err := l.newReport(ctx, "throughput", o.report, results, func() string { return throughputSummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	if *sourceDir != "" {
		r.redact.add(*sourceDir)
		results.SourceFilesystem = l.filesystem(*sourceDir)
		if err := r.save(); err != nil {
			return err
		}
	}
	run := &throughputRun{l: l, r: r, results: results, files: &fileRing{files: files}}
	if len(files) == 0 {
		run.files = nil
	} else if available < m.bytes() {
		r.note("The source has %s, and the cases read %s. Some files are read more than once, perhaps from a cache.", formatSize(available/1e6*1e6), formatSize(m.bytes()))
	}
	if err := run.createTables(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, run.closeTables()) }()

	t, err := o.open(ctx, l, r)
	if err != nil {
		return err
	}
	r.change(func() { r.content.Target = t })
	if *raw {
		err = run.openRaw(ctx, t, o)
	} else {
		err = run.openVolume(ctx, t, &o)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, run.close()) }()
	return run.all(ctx, m, *raw)
}

func chooseMatrix(name string, d dimensions, raw, source, directory bool) (matrix, error) {
	if name != "" && d.given() {
		return nil, errors.New("use either --matrix or --rates, --buffers and --writes")
	}
	if name == "" {
		switch {
		case directory:
			name = "tiny"
		case raw:
			name = "raw"
		case source:
			name = "source"
		default:
			name = "quick"
		}
	}
	m, err := prepared(name)
	if d.given() {
		m, err = d.cases()
	}
	if err != nil {
		return nil, err
	}
	return m, m.finish(d)
}

// throughputRun is the state while the matrix runs.
type throughputRun struct {
	l       *lab
	r       *report
	results *throughputResults
	files   *fileRing // nil for generated data
	arena   []byte

	samples, events, cases *table

	// The sink of the cases, and how it makes a case durable.
	sink  func(testCase) (sink, error)
	sync  func(context.Context) error
	close func() error
	free  int64
	// drive reads the counters. It is nil when there are none.
	drive *counterReader
}

func (run *throughputRun) createTables() (err error) {
	if run.samples, err = run.r.table("samples.csv", "case", "second", "read_mb", "written_mb", "buffer_percent",
		"longest_write_ms", "repositions_per_100mb", "drive_from_host_mb_s", "drive_into_buffer_mb_s", "drive_media_mb", "counter_ms", "drive_temperature_c"); err != nil {
		return err
	}
	if run.events, err = run.r.table("stalls.csv", "case", "kind", "at_second", "seconds"); err != nil {
		return err
	}
	run.cases, err = run.r.table("cases.csv", "case", "source_mb_s", "buffer_bytes", "write_bytes", "file_bytes", "refill", "quiet",
		"bytes", "priming_s", "writing_s", "sync_s", "accepted_mb_s", "to_tape_mb_s", "buffer_empty_after_s", "mb_s_after_empty",
		"blocked", "blocked_s", "starved", "starved_s", "repositions_mean", "repositions_max", "ltfs_cores", "pipeline_cores", "error")
	return err
}

func (run *throughputRun) closeTables() error {
	return errors.Join(run.samples.close(), run.events.close(), run.cases.close())
}

func (run *throughputRun) openVolume(ctx context.Context, t *target, o *targetOptions) error {
	if err := t.prepare(ctx, o, run.r); err != nil {
		return err
	}
	v, err := t.mount(ctx, run.r, ltfs.MountOptions{})
	if err != nil {
		return err
	}
	run.close = func() error {
		run.r.say("Unmounting the tape.")
		return stop(v)
	}
	usage, err := v.Usage(ctx)
	if err != nil {
		return errors.Join(err, run.close())
	}
	run.free = usage.Free - usage.Free/50 // an index needs room too
	if t.space != nil {
		left, err := t.space.left()
		if err != nil {
			return errors.Join(err, run.close())
		}
		run.free = min(run.free, left)
	}
	folder := "throughput-" + run.r.content.Started.Format("20060102-150405")
	run.sink = func(c testCase) (sink, error) {
		dir := filepath.Join(v.Dir(), folder, fmt.Sprintf("case-%02d", c.Number))
		return &fileSink{dir: dir, space: t.space}, os.MkdirAll(dir, 0o755)
	}
	run.sync = func(ctx context.Context) error { _, err := v.Sync(ctx); return err }
	run.results.Repositions = "the pauses of the stream, because a directory has no drive"
	if t.ltfs == nil {
		run.results.Path = "directory"
		return nil
	}
	for name, field := range map[string]*string{attributeCompression: &run.results.Compression, attributeBlockSize: &run.results.BlockSize} {
		if b, err := run.l.getAttribute(v.Dir(), name); err == nil {
			*field = string(b)
		}
	}
	if t.Drive == nil {
		return nil
	}
	reader, err := run.l.countersOfVolume(v)
	run.setDrive(reader, err, "log page 34h of the drive, read through LTFS")
	return nil
}

func (run *throughputRun) openRaw(ctx context.Context, t *target, o targetOptions) error {
	run.results.Path = "raw"
	run.sync = nil
	if t.Drive == nil {
		if err := t.prepare(ctx, &o, run.r); err != nil {
			return err
		}
		node, err := newFileNode(filepath.Join(t.content(), "raw"), t.space)
		if err != nil {
			return err
		}
		run.useNode(node)
		if run.free, err = t.space.left(); err != nil {
			return errors.Join(err, run.close())
		}
		run.results.Repositions = "the pauses of the stream, because a directory has no drive"
		return nil
	}
	if err := allowErase(t.id, o.erase); err != nil {
		return err
	}
	if t.Drive.NST == "" {
		return errors.New("the kernel has no /dev/nst* for the drive. Load the module st on the NAS")
	}
	// Until the end, so that no other program moves the tape meanwhile.
	dev, noCounters := openFree(ctx, run.r.say, run.l.openSCSI, t.Drive.SG)
	if scsi.InUse(noCounters) {
		return noCounters
	}
	if dev != nil {
		// Linux does not open /dev/nst* while the tape moves.
		if err := waitReady(ctx, dev, run.r.say); err != nil {
			return errors.Join(err, dev.Close())
		}
	}
	node, err := run.l.openTape(t.Drive.NST)
	if err != nil {
		if dev != nil {
			err = errors.Join(err, dev.Close())
		}
		return err
	}
	run.useNode(node)
	// The first partition of a tape with LTFS has only 37 GB. Every case starts at
	// the beginning, so that is enough.
	if c := t.id.Cartridge.CapacityMiB; c.Known {
		run.free = int64(c.N) << 20 / 10 * 8
	} else {
		run.free = 30 * gb
	}
	run.r.say("Writing without LTFS from the beginning of the tape. Everything on it is lost now.")
	if noCounters != nil {
		run.setDrive(nil, noCounters, "")
		return nil
	}
	closeNode := run.close
	run.close = func() error { return errors.Join(closeNode(), dev.Close()) }
	var pages []byte
	if _, err = dev.LogPage(pagePerformance); err == nil {
		pages = atEnds
	}
	run.setDrive(&counterReader{dev, pages}, err, "log page 34h of the drive, read through /dev/sg*")
	return nil
}

func (run *throughputRun) useNode(node tapeNode) {
	s := &rawSink{node}
	run.sink = func(testCase) (sink, error) { return s, node.rewind() }
	run.sync = func(context.Context) error { return node.writeMark() }
	run.close = func() error { return errors.Join(node.rewind(), node.close()) }
}

func (run *throughputRun) setDrive(reader *counterReader, err error, from string) {
	run.drive = reader
	run.results.Repositions = from
	if err != nil {
		run.results.Repositions = "the pauses of the stream, because the drive does not count: " + err.Error()
		run.r.note("Repositions are only inferred from pauses: %v. A drive that gets its data too slowly repositions without a pause that can be seen here.", err)
	}
}

// spareMemory leaves this much for LTFS and everything else on the machine.
const spareMemory = 1e9

func (run *throughputRun) all(ctx context.Context, m matrix, raw bool) error {
	available := run.r.content.Environment.AvailableMB * 1e6
	if available > 0 {
		available = max(1, available-spareMemory)
	}
	m, notes := m.fit(run.free, available, raw)
	for _, n := range notes {
		run.r.note("%s", n)
	}
	if len(m) == 0 {
		return errors.New("no case is left")
	}
	fmt.Fprintf(run.l.out, "\n%s\n", m.plan(raw))
	var largest int64
	for _, c := range m {
		largest = max(largest, c.Buffer)
	}
	run.arena = make([]byte, largest)

	alone, err := run.sourceAlone(ctx)
	if err != nil {
		return err
	}
	run.r.change(func() { run.results.Planned, run.results.SourceAlone = m, alone })
	run.r.say("The source alone delivers %.0f MB/s.", alone.MBps)
	if alone.MBps > 0 && alone.MBps < 1.5*driveRate && run.files == nil {
		run.r.note("This machine generates and hashes only %.0f MB/s, so the unlimited cases may measure the processor and not the tape.", alone.MBps)
	}
	if err := run.r.save(); err != nil {
		return err
	}
	for _, c := range m {
		run.r.say("Case %d of %d: %s, about %s", c.Number, m[len(m)-1].Number, c, about(c.duration()))
		result, err := run.one(ctx, c)
		if err != nil {
			result.Error = err.Error()
		}
		run.r.change(func() { run.results.Cases = append(run.results.Cases, result) })
		if err := errors.Join(run.record(result), run.r.save()); err != nil {
			return err
		}
		if err != nil {
			return fmt.Errorf("case %d: %w", c.Number, err)
		}
		run.r.say("  %.1f MB/s to the tape, %s", result.ToTapeMB, result.movement())
		if result.Repositions != nil && result.Repositions.Max == 0 && c.Rate > 0 && c.Rate <= tooSlow && result.EmptyAfter > 0 && !c.Refill {
			run.r.note("No drive can write as slowly as case %d without repositions, but the counter stayed at 0. Do not trust the counter of this drive; look at the pauses.", c.Number)
		}
	}
	return nil
}

// tooSlow is a rate, in MB/s, at which every LTO drive has to reposition.
const tooSlow = 20

// source returns the files for a case.
func (run *throughputRun) source(c testCase) source {
	if run.files != nil {
		return run.files.take(c.Bytes)
	}
	return &generated{prefix: fmt.Sprintf("case-%02d-", c.Number), size: c.File, count: int(c.Bytes / c.File)}
}

// sourceAlone reads as the cases do and throws the data away.
func (run *throughputRun) sourceAlone(ctx context.Context) (*sourceSpeed, error) {
	bytes := min(int64(len(run.arena)), gb)
	if run.files != nil {
		bytes = 4 * int64(len(run.arena))
		run.r.say("Reading %s from the source without writing.", formatSize(bytes))
	}
	m := newMeter(time.Hour)
	arena := run.arena[:min(len(run.arena), 8*int(defaultWrite))]
	f := flow{src: run.source(testCase{Bytes: bytes, File: bytes}), dst: nowhere{}, meter: m,
		arena: arena, block: min(int(defaultWrite), len(arena)/2)}
	done := make(chan struct{})
	slowest, longest := -1.0, 0
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		var before [10]int64
		var last int64
		pause := 0
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			case <-ticker.C:
			}
			read := m.now().read
			if pause++; read != last {
				longest, pause, last = max(longest, pause-1), 0, read
			}
			if i >= 10 {
				if rate := float64(read-before[i%10]) / 1e6; slowest < 0 || rate < slowest {
					slowest = rate
				}
			}
			before[i%10] = read
		}
	}()
	err := f.run(ctx)
	took := time.Since(m.begin)
	close(done)
	<-watched
	if err != nil {
		return nil, err
	}
	total := m.now().read
	s := &sourceSpeed{Bytes: total, MBps: rateOf(total, took), LongestPause: round(float64(longest)/10, 1), SlowestSecond: round(slowest, 1)}
	if slowest < 0 { // it took less than a second
		s.SlowestSecond = s.MBps
	}
	return s, nil
}

type nowhere struct{}

func (nowhere) begin(string) error { return nil }
func (nowhere) write([]byte) error { return nil }
func (nowhere) end() error         { return nil }

// one runs a case.
func (run *throughputRun) one(ctx context.Context, c testCase) (caseResult, error) {
	result := caseResult{testCase: c}
	dst, err := run.sink(c)
	if err != nil {
		return result, err
	}
	if run.drive != nil {
		before, err := run.drive.read(atEnds)
		result.Before = &before
		if err != nil {
			result.CounterErr = err.Error()
		}
	}
	cpuBefore := run.l.cpu()
	m := newMeter(stallFrom)
	f := flow{src: run.source(c), dst: dst, arena: run.arena[:c.Buffer], block: int(c.Block), refill: c.Refill, rate: c.Rate * 1e6, meter: m}

	sampling, stopSampling := context.WithCancel(context.Background())
	sampled := make(chan error, 1)
	var seen repositions
	go func() { sampled <- run.sample(sampling, c, m, &seen) }()
	flowErr := f.run(ctx)
	// The sync also runs after an interruption, so that the tape is in a good state.
	var syncErr error
	syncStart := time.Now()
	if !m.first.IsZero() {
		syncErr = run.sync(context.Background())
	}
	end := time.Now()
	stopSampling()
	err = errors.Join(flowErr, syncErr, <-sampled)

	result.fill(m, syncStart, end)
	if run.drive != nil {
		after, err := run.drive.read(atEnds)
		result.After = &after
		if err != nil {
			result.CounterErr = err.Error()
		}
		if v := after.RepositionsPer100MB; v != nil {
			seen.add(*v)
		}
	}
	if seen.Samples > 0 {
		result.Repositions = &seen
	}
	if wall := end.Sub(m.begin).Seconds(); wall > 0 {
		cpuAfter := run.l.cpu()
		result.LTFSCores = round((cpuAfter.ltfs-cpuBefore.ltfs)/wall, 2)
		result.SelfCores = round((cpuAfter.self-cpuBefore.self)/wall, 2)
	}
	for _, s := range m.stalls.stalls {
		err = errors.Join(err, run.events.add(c.Number, s.Kind, s.At, s.Seconds))
	}
	return result, err
}

// fill takes the times out of the meter. The flow has ended.
func (r *caseResult) fill(m *meter, syncStart, end time.Time) {
	r.BytesOut = m.written
	r.Primed = round(m.stalls.total[priming].Seconds(), 3)
	r.WaitingData = round(m.stalls.total[starving].Seconds(), 3)
	r.Sync = round(end.Sub(syncStart).Seconds(), 3)
	r.Blocked, r.Starved = m.stalls.summary("blocked"), m.stalls.summary("starved")
	if m.first.IsZero() {
		return
	}
	r.Writing = round(m.last.Sub(m.first).Seconds(), 3)
	r.AcceptedMB = rateOf(m.written, m.last.Sub(m.first))
	r.ToTapeMB = rateOf(m.written, end.Sub(m.first))
	if empty := m.stalls.firstEmpty; !empty.IsZero() {
		r.EmptyAfter = round(empty.Sub(m.first).Seconds(), 3)
		r.AfterEmpty = rateOf(m.written-m.atEmpty, m.last.Sub(empty))
	}
}

// sample writes a line for every second until ctx ends. It reads the counters of
// the drive, which LTFS answers between two blocks.
func (run *throughputRun) sample(ctx context.Context, c testCase, m *meter, seen *repositions) error {
	ticker := time.NewTicker(sampleEvery)
	defer ticker.Stop()
	var nextRead, nextLine time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		now := time.Now()
		var count counters
		var took any
		if run.drive != nil && !c.Quiet && !now.Before(nextRead) {
			nextRead = now.Add(readCountersEvery)
			// An error is in the result of the case, from the reading at its end.
			count, _ = run.drive.read(often)
			took = time.Since(now).Milliseconds()
			if v := count.RepositionsPer100MB; v != nil {
				seen.add(*v)
			}
		}
		s := m.now()
		if err := run.samples.add(c.Number, round(now.Sub(m.begin).Seconds(), 1), s.read/1e6, s.written/1e6, round(100*s.level, 0),
			s.longest.Milliseconds(), value(count.RepositionsPer100MB), value(count.FromHost), value(count.IntoBuffer), megabytes(count.MediaBytes), took, value(count.Temperature)); err != nil {
			return err
		}
		if !now.Before(nextLine) {
			if !nextLine.IsZero() {
				run.r.say("  %s of %s, buffer %.0f %% full", formatSize(s.written/1e8*1e8), formatSize(c.Bytes), 100*s.level)
			}
			nextLine = now.Add(time.Minute)
		}
	}
}

func (s *repositions) add(v uint64) {
	s.Mean = round((s.Mean*float64(s.Samples)+float64(v))/float64(s.Samples+1), 3)
	s.Samples++
	s.Max, s.Last = max(s.Max, v), v
}

// value makes an empty cell of a missing number.
func value[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func megabytes(bytes *uint64) any {
	if bytes == nil {
		return nil
	}
	return *bytes / 1e6
}

func (run *throughputRun) record(r caseResult) error {
	var mean, highest any
	if r.Repositions != nil {
		mean, highest = r.Repositions.Mean, r.Repositions.Max
	}
	return run.cases.add(r.Number, r.Rate, r.Buffer, r.Block, r.File, r.Refill, r.Quiet, r.BytesOut, r.Primed, r.Writing, r.Sync,
		r.AcceptedMB, r.ToTapeMB, r.EmptyAfter, r.AfterEmpty, r.Blocked.Count, r.Blocked.Seconds, r.Starved.Count, r.Starved.Seconds,
		mean, highest, r.LTFSCores, r.SelfCores, r.Error)
}

// movement says in words how steadily the tape moved.
func (r caseResult) movement() string {
	if r.Repositions != nil {
		return fmt.Sprintf("%.1f repositions per 100 MB (at most %d)", r.Repositions.Mean, r.Repositions.Max)
	}
	return fmt.Sprintf("%d pauses of the drive, %d of the source", r.Blocked.Count, r.Starved.Count)
}

func throughputSummary(results *throughputResults) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Path: %s. Source: %s. Repositions come from %s.\n", results.Path, results.Source, results.Repositions)
	if results.Compression != "" {
		fmt.Fprintf(&b, "LTFS compression: %s, block size on the tape: %s.\n", results.Compression, results.BlockSize)
	}
	if s := results.SourceAlone; s != nil {
		fmt.Fprintf(&b, "Source alone: %.1f MB/s, slowest second %.1f MB/s, longest pause %.1f s.\n", s.MBps, s.SlowestSecond, s.LongestPause)
	}
	b.WriteString("\n           source  buffer   write           to tape  after the buffer   repos. per 100 MB   pauses      LTFS\n")
	b.WriteString("    case     MB/s                              MB/s  was empty, MB/s    mean     max    drive source  cores\n")
	for _, r := range results.Cases {
		source, mode, empty, mean, highest := "max", "", "-", "?", "?"
		if r.Rate > 0 {
			source = fmt.Sprintf("%g", r.Rate)
		}
		if r.Refill {
			mode = "refill"
		}
		if r.File < r.Bytes {
			mode = "files"
		}
		if r.Quiet {
			mode = "quiet"
		}
		if r.EmptyAfter > 0 {
			empty = fmt.Sprintf("%.1f", r.AfterEmpty)
		}
		if r.Repositions != nil {
			mean, highest = fmt.Sprintf("%.1f", r.Repositions.Mean), fmt.Sprint(r.Repositions.Max)
		}
		fmt.Fprintf(&b, "    %4d  %7s  %6s  %6s  %-6s  %8.1f  %15s  %6s  %6s  %6d %6d  %5.2f", r.Number, source, formatSize(r.Buffer), formatSize(r.Block),
			mode, r.ToTapeMB, empty, mean, highest, r.Blocked.Count, r.Starved.Count, r.LTFSCores)
		if r.Error != "" {
			b.WriteString("  " + r.Error)
		}
		b.WriteString("\n")
	}
	if len(results.Cases) < len(results.Planned) {
		fmt.Fprintf(&b, "%d of %d cases are done.\n", len(results.Cases), len(results.Planned))
	}
	return b.String()
}

// fileSink writes files to a mounted tape.
type fileSink struct {
	dir   string
	space *space
	f     *os.File
}

func (s *fileSink) begin(name string) (err error) {
	s.f, err = os.OpenFile(filepath.Join(s.dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	return err
}

func (s *fileSink) write(p []byte) error {
	if err := s.space.take(int64(len(p))); err != nil {
		return err
	}
	_, err := s.f.Write(p)
	return err
}

func (s *fileSink) end() error { return s.f.Close() }

// rawSink writes a tape without LTFS. The files follow each other without a mark
// between them, as their blocks do on an LTFS tape.
type rawSink struct{ node tapeNode }

func (s *rawSink) begin(string) error   { return nil }
func (s *rawSink) write(p []byte) error { return s.node.write(p) }
func (s *rawSink) end() error           { return nil }

// fileNode is a file that takes the place of /dev/nst*.
type fileNode struct {
	f        *os.File
	space    *space
	at, size int64
}

func newFileNode(path string, room *space) (tapeNode, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	return &fileNode{f: f, space: room}, err
}

// write asks only for what makes the file longer.
func (n *fileNode) write(p []byte) error {
	end := n.at + int64(len(p))
	if err := n.space.take(max(0, end-n.size)); err != nil {
		return err
	}
	n.at, n.size = end, max(n.size, end)
	_, err := n.f.Write(p)
	return err
}

func (n *fileNode) writeMark() error { return n.f.Sync() }

func (n *fileNode) rewind() error {
	n.at = 0
	_, err := n.f.Seek(0, io.SeekStart)
	return err
}

func (n *fileNode) close() error { return n.f.Close() }

// realFile is a file of the user. Its name never gets into a report.
type realFile struct {
	path string
	size int64
}

// enoughFiles ends the search in a large share.
const enoughFiles = 100_000

func findFiles(dir string) (files []realFile, total int64, err error) {
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		info, err := e.Info()
		if err == nil && info.Size() > 0 {
			files, total = append(files, realFile{path, info.Size()}), total+info.Size()
		}
		if len(files) == enoughFiles {
			return fs.SkipAll
		}
		return err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("the source: %w", err)
	}
	if len(files) == 0 {
		return nil, 0, fmt.Errorf("the source %s has no files", dir)
	}
	return files, total, nil
}

// fileRing hands out the files of a directory one after the other, also over
// several cases, so that a case does not read what is still in some cache.
type fileRing struct {
	files []realFile
	at    int
	laps  int // how often it began again
}

func (r *fileRing) take(bytes int64) source { return &ringPart{ring: r, left: bytes} }

type ringPart struct {
	ring *fileRing
	left int64
	made int
}

func (p *ringPart) next() (sourceFile, error) {
	if p.left <= 0 {
		return sourceFile{}, io.EOF
	}
	file := p.ring.files[p.ring.at]
	if p.ring.at++; p.ring.at == len(p.ring.files) {
		p.ring.at = 0
		p.ring.laps++
	}
	f, err := os.Open(file.path)
	if err != nil {
		return sourceFile{}, withoutName(err)
	}
	dropFromCache(f.Fd())
	size := min(file.size, p.left)
	p.left -= size
	name := fmt.Sprintf("%06d.bin", p.made)
	p.made++
	return sourceFile{name, size, partOf{io.LimitReader(f, size), f}}, nil
}

// partOf reads the beginning of a file and closes all of it.
type partOf struct {
	r io.Reader
	io.Closer
}

func (p partOf) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	return n, withoutName(err)
}

// withoutName takes the name of a file out of an error, which goes into the
// report.
func withoutName(err error) error {
	if e, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Errorf("%s a file: %w", e.Op, e.Err)
	}
	return err
}
