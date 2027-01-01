package lab

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
)

// record is a line of powercut.jsonl.
//
// A record is on the disk, with fsync, before the step that it announces begins:
// "file-begin", "sync-begin" and "unmount-begin". So after a power cut the log is
// never behind the tape. Seq gives the order, and nothing else does: the clock of
// a NAS can jump after a restart. Elapsed counts from the start of one run and
// must not be compared between runs.
type record struct {
	Seq     int       `json:"seq"`
	Elapsed float64   `json:"elapsed_seconds"` // from a clock that never jumps
	UTC     time.Time `json:"utc"`
	Event   string    `json:"event"`

	File  string `json:"file,omitempty"`
	Size  int64  `json:"size,omitempty"`  // of the file
	Bytes int64  `json:"bytes,omitempty"` // accepted in this run so far, also those of the current file
	// Generation and Location are the index that LTFS reported after a sync.
	Generation uint64  `json:"generation,omitempty"`
	Location   string  `json:"location,omitempty"`
	Seconds    float64 `json:"seconds,omitempty"` // how long the step took
	Free       int64   `json:"free,omitempty"`    // on the tape
	Error      string  `json:"error,omitempty"`

	// Only in "start".
	UUID         string  `json:"volume_uuid,omitempty"`
	Boot         string  `json:"boot_id,omitempty"`
	SyncInterval float64 `json:"sync_interval_seconds,omitempty"`
	During       string  `json:"during,omitempty"`
}

// The events. "progress" comes once a second, and more often during the unmount, so the
// last record tells the moment of the cut to about a second.
const (
	evStart        = "start"
	evFileBegin    = "file-begin"
	evFileEnd      = "file-end" // LTFS accepted all of it; it is not safe before a sync
	evProgress     = "progress"
	evSyncBegin    = "sync-begin"
	evSyncEnd      = "sync-end"
	evUnmountBegin = "unmount-begin"
	evUnmountEnd   = "unmount-end"
	evError        = "error"
)

const logName = "powercut.jsonl"

// journal is the log on the NAS.
type journal struct {
	mu    sync.Mutex
	f     *os.File
	space *space
	begin time.Time
	seq   int
	bytes int64
}

// add writes a record and returns when it is on the disk.
func (j *journal) add(r record) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.seq++
	now := time.Now()
	r.Seq, r.Elapsed, r.UTC, r.Bytes = j.seq, round(now.Sub(j.begin).Seconds(), 3), now.UTC().Round(time.Millisecond), j.bytes
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := j.space.take(int64(len(line)) + 1); err != nil {
		return err
	}
	if _, err := j.f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write the log: %w", err)
	}
	if err := j.f.Sync(); err != nil {
		return fmt.Errorf("write the log: %w", err)
	}
	return nil
}

// beat adds a record about the progress from time to time, until ctx ends.
func (j *journal) beat(ctx context.Context, every time.Duration, then func(i int)) error {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for i := 1; ; i++ {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		if err := j.add(record{Event: evProgress}); err != nil {
			return err
		}
		then(i)
	}
}

// unmountBeat is how often the log gets a record during the unmount, whose steps are short.
const unmountBeat = 200 * time.Millisecond

func (j *journal) wrote(n int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.bytes += int64(n)
}

// readJournal reads the log of an earlier run. A power cut can leave half of the
// last line, which is left out.
func readJournal(path string) ([]record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var records []record
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var r record
		line := bytes.Trim(lines.Bytes(), "\x00") // some filesystems leave zeros after a power cut
		if len(line) == 0 {
			continue
		}
		if err := json.Unmarshal(line, &r); err != nil {
			if lines.Scan() {
				return nil, fmt.Errorf("%s: the line after record %d is damaged: %w", path, len(records), err)
			}
			break
		}
		records = append(records, r)
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if len(records) == 0 || records[0].Event != evStart {
		return nil, fmt.Errorf("%s is not a log of `tapeshelf lab powercut write`", path)
	}
	return records, nil
}

// powercutResults is report.json of the write step. The log has more.
type powercutResults struct {
	Log       string  `json:"log"`
	Files     int     `json:"files"`
	Bytes     int64   `json:"bytes"`
	Syncs     int     `json:"syncs"`
	LastSync  float64 `json:"last_sync_seconds"`
	Longest   float64 `json:"longest_sync_seconds"`
	Unmounted bool    `json:"unmounted_properly"`
}

// enoughLeft is the free space at which the writing ends by itself.
const enoughLeft = 20 * gb

func (l *lab) powercutWrite(ctx context.Context, args []string) (err error) {
	var o targetOptions
	fs := l.flags("powercut write", powercutWriteHelp)
	o.register(fs, true)
	during := fs.String("during", "write", "what the power cut should hit: write; sync, which writes an index after every file; or idle, which writes nothing any more after the first sync")
	interval := fs.Duration("sync", 5*time.Minute, "`time` between two index syncs while writing")
	fileSize := size(gb)
	fs.Var(&fileSize, "file-size", "the `size` of each file (default with --during sync: 64MB)")
	fill := size(0)
	fs.Var(&fill, "until-free", "write until only this `size` is free, then say that it is time to cut the power, and go on")
	rate := fs.Float64("rate", 0, "limit the writing to this many `MB/s` (default: as fast as the drive, or 50 for a directory)")
	limit := fs.Duration("for", 0, "end properly after this `time`, without a power cut")
	if err := parse(fs, args); err != nil {
		return err
	}
	switch {
	case *during != "write" && *during != "sync" && *during != "idle":
		return errors.New("--during must be write, sync or idle")
	case *interval < time.Second:
		return errors.New("--sync must be at least 1s")
	case *during == "sync" && int64(fileSize) == gb:
		fileSize = 64e6
	}
	if *limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *limit)
		defer cancel()
	}

	results := &powercutResults{Log: logName}
	ctx, r, err := l.newReport(ctx, "powercut write", o.report, results, func() string { return powercutWriteSummary(*results) })
	if err != nil {
		return err
	}
	ended := func(err error) error { // the end of the time is not an error
		if errors.Is(err, context.DeadlineExceeded) {
			return nil
		}
		return err
	}
	defer func() { err = r.finish(ctx, ended(err)) }()
	if kind := l.filesystem(r.dir); kind == "overlay" || kind == "tmpfs" {
		return fmt.Errorf("the log would be lost in a power cut, because %s is only in the container (%s). Choose a directory in a volume with --report", r.dir, kind)
	}
	f, err := r.create(logName)
	if err != nil {
		return err
	}
	if err := syncDir(r.dir); err != nil {
		return err
	}
	j := &journal{f: f, space: r.space, begin: time.Now()}
	defer func() { err = errors.Join(err, f.Close()) }()

	t, err := o.open(ctx, l, r)
	if err != nil {
		return err
	}
	r.change(func() { r.content.Target = t })
	if err := t.prepare(ctx, &o, r); err != nil {
		return err
	}
	v, err := t.mount(ctx, r, ltfs.MountOptions{})
	if err != nil {
		return err
	}
	boot, _ := os.ReadFile(filepath.Join(l.proc, "sys/kernel/random/boot_id"))
	start := record{Event: evStart, UUID: t.UUID, Boot: strings.TrimSpace(string(boot)), SyncInterval: interval.Seconds(), During: *during}
	w := &cutWriter{r: r, j: j, v: v, results: results, interval: *interval, everyFile: *during == "sync", idle: *during == "idle", fileSize: int64(fileSize), fill: int64(fill)}
	w.space = t.space
	if t.Drive == nil {
		if *rate == 0 {
			*rate = directoryRate
		}
	}
	w.limit.rate = *rate * 1e6
	if err := errors.Join(j.add(start), r.save()); err != nil {
		return errors.Join(err, stop(v))
	}

	writeErr := w.write(ctx)
	if writeErr != nil && ctx.Err() == nil {
		r.say("Writing failed: %v", writeErr)
		writeErr = errors.Join(writeErr, j.add(record{Event: evError, Error: string(r.redact.clean([]byte(writeErr.Error())))}))
		r.say("If you have cut the power of the drive: switch it on again, wait until it has loaded the tape, and run `tapeshelf lab powercut verify`. Trying to unmount; press Ctrl-C twice if this takes more than 10 minutes.")
	}
	err = j.add(record{Event: evUnmountBegin})
	if writeErr == nil || ctx.Err() != nil {
		r.say("*** THE UNMOUNT BEGINS NOW. To cut the power during the unmount, cut it now. Otherwise wait. ***")
	}
	beat, stopBeat := context.WithCancel(context.Background()) // ctx can have ended
	beating := make(chan error, 1)
	go func() { beating <- j.beat(beat, unmountBeat, func(int) {}) }()
	began := time.Now()
	unmountErr := stop(v)
	stopBeat()
	err = errors.Join(err, <-beating)
	end := record{Event: evUnmountEnd, Seconds: seconds(began)}
	if unmountErr != nil {
		end.Error = string(r.redact.clean([]byte(unmountErr.Error())))
	}
	r.change(func() { results.Unmounted = unmountErr == nil })
	return errors.Join(ended(writeErr), err, unmountErr, j.add(end))
}

// cutWriter writes files until the power goes.
type cutWriter struct {
	r         *report
	j         *journal
	v         volume
	results   *powercutResults
	interval  time.Duration
	everyFile bool
	idle      bool
	fileSize  int64
	fill      int64

	lastSync  time.Time // guarded by the lock of j
	synced    bool      // the same
	announced bool
	space     *space // nil for a tape
	limit     limiter
}

// directoryRate is about the speed of a tape that gets its data from a slow source.
const directoryRate = 50 // MB/s

func (w *cutWriter) write(ctx context.Context) error {
	folder := filepath.Join(w.v.Dir(), "powercut-"+w.r.content.Started.Format("20060102-150405"))
	if err := os.Mkdir(folder, 0o755); err != nil {
		return err
	}
	w.didSync(false)

	// The heartbeat runs on its own, so that the log also shows how long a write
	// was blocked before the cut.
	beat, stopBeat := context.WithCancel(ctx)
	beating := make(chan error, 1)
	go func() {
		beating <- w.j.beat(beat, time.Second, func(i int) {
			if i%10 == 0 {
				w.tell()
			}
		})
	}()
	defer func() { stopBeat(); <-beating }()

	for i := 0; ; i++ {
		select {
		case err := <-beating:
			beating <- err
			if err != nil {
				return err
			}
		default:
		}
		usage, err := w.v.Usage(ctx)
		if err != nil {
			return err
		}
		if w.space != nil {
			left, err := w.space.left()
			if err != nil {
				return err
			}
			usage.Free, usage.Capacity = min(usage.Free, left), min(usage.Capacity, w.space.limit)
		}
		if usage.Free < min(enoughLeft, usage.Capacity/50)+w.fileSize {
			w.r.say("The tape is full. The power was not cut, so the tape is unmounted properly. To repeat, run the command again with --append or --erase.")
			return nil
		}
		if w.fill > 0 && usage.Free < w.fill && !w.announced {
			w.announced = true
			if err := w.sync(ctx); err != nil {
				return err
			}
			w.r.say("*** The tape has only %s left. CUT THE POWER NOW, or in the next minutes. ***", formatSize(usage.Free/1e9*1e9))
		}
		name := filepath.Join(filepath.Base(folder), fmt.Sprintf("%06d.bin", i))
		if err := w.j.add(record{Event: evFileBegin, File: name, Size: w.fileSize, Free: usage.Free}); err != nil {
			return err
		}
		if err := w.file(ctx, name); err != nil {
			return err
		}
		if err := w.j.add(record{Event: evFileEnd, File: name, Size: w.fileSize}); err != nil {
			return err
		}
		w.r.change(func() { w.results.Files++; w.results.Bytes += w.fileSize })
		if w.everyFile || w.sinceSync() >= w.interval {
			if err := w.sync(ctx); err != nil {
				return err
			}
			if w.idle {
				w.r.say("Nothing more is written, and the tape stays mounted. Wait at least a minute before you cut the power.")
				select {
				case <-ctx.Done():
					return ctx.Err()
				case err := <-beating: // the log cannot be written any more
					beating <- err
					return err
				}
			}
		}
	}
}

func (w *cutWriter) file(ctx context.Context, name string) (err error) {
	f, err := os.OpenFile(filepath.Join(w.v.Dir(), name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	content, b := guard.Reader(ctx, contentOf(name, w.fileSize)), make([]byte, ioSize)
	for left := w.fileSize; left > 0; {
		n, err := content.Read(b[:min(left, ioSize)])
		if err != nil {
			return err
		}
		if err := w.limit.wait(ctx, n); err != nil {
			return err
		}
		if err := w.space.take(int64(n)); err != nil {
			return err
		}
		if _, err := f.Write(b[:n]); err != nil {
			return err
		}
		w.j.wrote(n)
		left -= int64(n)
	}
	return nil
}

func (w *cutWriter) sync(ctx context.Context) error {
	if err := w.j.add(record{Event: evSyncBegin}); err != nil {
		return err
	}
	start := time.Now()
	index, err := w.v.Sync(ctx)
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	took := time.Since(start)
	position := index.Position
	end := record{Event: evSyncEnd, Generation: index.Generation, Location: fmt.Sprintf("%s:%d", position.Partition, position.Block), Seconds: round(took.Seconds(), 3)}
	if err := w.j.add(end); err != nil {
		return err
	}
	w.didSync(true)
	w.r.change(func() {
		w.results.Syncs++
		w.results.LastSync, w.results.Longest = end.Seconds, max(w.results.Longest, end.Seconds)
	})
	return w.r.save()
}

func (w *cutWriter) didSync(synced bool) {
	w.j.mu.Lock()
	defer w.j.mu.Unlock()
	w.lastSync, w.synced = time.Now(), synced
}

func (w *cutWriter) sinceSync() time.Duration {
	w.j.mu.Lock()
	defer w.j.mu.Unlock()
	return time.Since(w.lastSync)
}

// tell says on the terminal how far the writing is.
func (w *cutWriter) tell() {
	w.j.mu.Lock()
	total, synced, since := w.j.bytes, w.synced, time.Since(w.lastSync).Round(time.Second)
	w.j.mu.Unlock()
	if !synced {
		w.r.say("%s written. Wait for the first index sync before you cut the power.", formatSize(total/1e6*1e6))
		return
	}
	w.r.say("%s written, the last index sync was %s ago. You can cut the power at any time.", formatSize(total/1e6*1e6), since)
}

func powercutWriteSummary(r powercutResults) string {
	text := fmt.Sprintf("%d files (%s) and %d index syncs, the last one in %.1f s and the longest in %.1f s.\n",
		r.Files, formatSize(r.Bytes), r.Syncs, r.LastSync, r.Longest)
	if r.Unmounted {
		return text + "The tape was unmounted properly, so there was no power cut.\n"
	}
	return text + "The tape was not unmounted. Run `tapeshelf lab powercut verify` next.\n"
}
