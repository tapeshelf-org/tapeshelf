package lab

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
)

// verifyResults says what a power cut left on the tape.
type verifyResults struct {
	Log  logSummary `json:"log"`
	Tape struct {
		// Check is the first ltfsck, before anything is repaired.
		Check checkStep `json:"first_check"`
		// Mount is whether LTFS mounts the tape as it is.
		Mount step `json:"mount_before_repair"`
		// Repair is empty when the tape needed none.
		Repair *repairStep `json:"repair,omitempty"`
		// Again is ltfsck on the good tape.
		Again checkStep `json:"second_check"`
	} `json:"tape"`

	// FileCounts is nil until the files on the tape were compared with the log, so that no report
	// has numbers about files that nobody has looked for.
	*FileCounts
	Files []fileResult `json:"-"`
}

// FileCounts compares the files of the log with those on the tape. It has a capital letter
// because encoding/json reads no embedded pointer without one.
type FileCounts struct {
	SyncedFiles   int `json:"synced_files"`
	SyncedPresent int `json:"synced_files_present"`
	// SyncedLost breaks the promise of LTFS when it is not 0.
	SyncedLost      int   `json:"synced_files_lost"`
	UnsyncedFiles   int   `json:"unsynced_files"`
	UnsyncedPresent int   `json:"unsynced_files_present"`
	Compared        int   `json:"files_compared"`
	Damaged         int   `json:"files_damaged"`
	Unexpected      int   `json:"unexpected_files"`
	LostBytes       int64 `json:"lost_bytes"` // accepted by LTFS, but not on the tape
	// RecoveredBlocks are the files in _ltfs_lostandfound.
	RecoveredBlocks int `json:"recovered_blocks"`
}

type checkStep struct {
	Seconds     float64 `json:"seconds"`
	Outcome     string  `json:"outcome"` // "good", "needs a repair", …
	Indexes     int     `json:"indexes"`
	Newest      uint64  `json:"newest_generation,omitempty"`
	NewestBlock string  `json:"newest_location,omitempty"`
	Error       string  `json:"error,omitempty"`
}

type repairStep struct {
	Mode    string  `json:"mode"`
	Seconds float64 `json:"seconds"`
	Error   string  `json:"error,omitempty"`
}

// logSummary is what the log says about the moment of the cut.
type logSummary struct {
	Records int `json:"records"`
	// Moment is what happened when the log ends: "writing", "syncing the index",
	// "unmounting", or "nothing" after a proper end.
	Moment         string    `json:"moment_of_the_cut"`
	LastRecord     time.Time `json:"last_record"`
	Accepted       int64     `json:"accepted_bytes"`
	SyncedBytes    int64     `json:"synced_bytes"`
	SinceSync      float64   `json:"seconds_since_last_sync"`
	UnsyncedBytes  int64     `json:"accepted_bytes_since_last_sync"`
	Syncs          int       `json:"syncs"`
	SyncSeconds    spread    `json:"sync_seconds"`
	LastGeneration uint64    `json:"last_synced_generation"`
	LastLocation   string    `json:"last_synced_location"`
	Interval       float64   `json:"sync_interval_seconds"`
	During         string    `json:"during"`
	UUID           string    `json:"volume_uuid"`
	WriteError     string    `json:"write_error,omitempty"`
}

type spread struct {
	Least  float64 `json:"min"`
	Median float64 `json:"median"`
	Most   float64 `json:"max"`
}

func spreadOf(values []float64) spread {
	if len(values) == 0 {
		return spread{}
	}
	v := slices.Sorted(slices.Values(values))
	return spread{v[0], v[len(v)/2], v[len(v)-1]}
}

// fileResult compares a file of the log with the tape.
type fileResult struct {
	Name string
	Size int64
	// Promise is "synced" if a sync began after the file was complete and
	// succeeded, "unsynced" if it was complete, and "unfinished" otherwise.
	Promise string
	// Found is "complete", "partial" or "missing".
	Found   string
	OnTape  int64
	Content string // "same", "damaged" or "not read"
}

// readLog works out from the log what must be on the tape.
func readLog(records []record) (logSummary, []fileResult) {
	first, last := records[0], records[len(records)-1]
	s := logSummary{Records: len(records), LastRecord: last.UTC, Accepted: last.Bytes, Interval: first.SyncInterval,
		During: first.During, UUID: first.UUID, Moment: "writing"}
	var files []fileResult
	var syncs []float64
	syncedAt, pending := first.Elapsed, 0
	var pendingBytes int64
	for _, r := range records {
		switch r.Event {
		case evFileBegin:
			files = append(files, fileResult{Name: r.File, Size: r.Size, Promise: "unfinished"})
		case evFileEnd:
			files[len(files)-1].Promise = "unsynced"
		case evSyncBegin:
			s.Moment, pending, pendingBytes = "syncing the index", len(files), r.Bytes
		case evUnmountBegin:
			s.Moment, pending, pendingBytes = "unmounting", len(files), r.Bytes
		case evSyncEnd, evUnmountEnd:
			s.Moment = "writing"
			if r.Event == evUnmountEnd {
				s.Moment = "nothing, the tape was unmounted"
			} else {
				syncs = append(syncs, r.Seconds)
				s.LastGeneration, s.LastLocation = r.Generation, r.Location
			}
			if r.Error != "" {
				s.Moment = "unmounting, which failed"
				continue
			}
			for i := range files[:pending] {
				if files[i].Promise == "unsynced" {
					files[i].Promise = "synced"
				}
			}
			syncedAt, s.SyncedBytes = r.Elapsed, pendingBytes
		case evError:
			s.WriteError = r.Error
		}
	}
	// The time until the cut counts, not the one until the error or the unmount.
	lastWrite := last
	for _, r := range records {
		if r.Event == evError {
			lastWrite = r
			break
		}
	}
	s.SinceSync = round(max(0, lastWrite.Elapsed-syncedAt), 1)
	s.UnsyncedBytes = s.Accepted - s.SyncedBytes
	s.Syncs, s.SyncSeconds = len(syncs), spreadOf(syncs)
	return s, files
}

func (l *lab) powercutVerify(ctx context.Context, args []string) (err error) {
	var o targetOptions
	fs := l.flags("powercut verify", powercutVerifyHelp)
	o.register(fs, false)
	logDir := fs.String("log", "", "report `directory` of the write step (default: the newest in /data/lab)")
	read := fs.String("read", "10", "`how many` synced files to read back and compare, from the last one backwards: a number, all or none")
	keep := fs.Bool("keep-lost-blocks", false, "let the repair save what was written after the last index into _ltfs_lostandfound. This can take long")
	if err := parse(fs, args); err != nil {
		return err
	}
	compare := 0
	switch *read {
	case "none":
	case "all":
		compare = 1 << 30
	default:
		if compare, err = strconv.Atoi(*read); err != nil || compare < 0 {
			return errors.New("--read must be a number, all or none")
		}
	}
	if *logDir == "" {
		if *logDir, err = newestLog(l.reports); err != nil {
			return err
		}
	}
	records, err := readJournal(filepath.Join(*logDir, logName))
	if err != nil {
		return err
	}

	results := &verifyResults{}
	results.Log, results.Files = readLog(records)
	ctx, r, err := l.newReport(ctx, "powercut verify", o.report, results, func() string { return verifySummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	r.say("Comparing with the log in %s", *logDir)
	t, err := o.open(ctx, l, r)
	if err != nil {
		return err
	}
	r.change(func() { r.content.Target = t })
	if t.Drive != nil {
		if err := allowAppend(t.id); err != nil {
			return err
		}
	}
	return (&verification{l: l, r: r, t: t, results: results, compare: compare, keep: *keep}).run(ctx)
}

// newestLog finds the last write step.
func newestLog(reports string) (string, error) {
	logs, err := filepath.Glob(filepath.Join(reports, "*", logName))
	if err != nil {
		return "", err
	}
	if len(logs) == 0 {
		return "", fmt.Errorf("there is no log of `powercut write` in %s. Name its directory with --log", reports)
	}
	for i := range logs {
		logs[i] = filepath.Dir(logs[i])
	}
	return slices.Max(logs), nil // the names begin with the time
}

type verification struct {
	l       *lab
	r       *report
	t       *target
	results *verifyResults
	compare int
	keep    bool
}

func (v *verification) run(ctx context.Context) error {
	if v.t.ltfs == nil {
		return v.compareFiles(ctx, v.t.content())
	}
	res := &v.results.Tape

	v.r.say("Checking the tape with ltfsck. This repairs nothing. This can take from a minute to hours.")
	first, checkErr, err := v.check(ctx)
	v.r.change(func() { res.Check = first })
	if err := errors.Join(err, v.r.save()); err != nil {
		return err
	}

	v.r.say("Trying to mount the tape as it is.")
	start := time.Now()
	vol, mountErr := v.t.mount(ctx, v.r, ltfs.MountOptions{ReadOnly: true})
	mount := step{Name: "mount", Seconds: seconds(start)}
	if mountErr != nil {
		mount.Error = mountErr.Error()
	}
	v.r.change(func() { res.Mount = mount })
	if err := v.r.save(); err != nil {
		return errors.Join(err, stopIf(vol))
	}

	if mountErr != nil {
		if ctx.Err() != nil || !repairable(mountErr) && !repairable(checkErr) {
			return mountErr
		}
		mode, name := ltfs.RestoreIndex, "back to the last index"
		switch {
		case errors.Is(mountErr, tape.ErrNoEnd) || errors.Is(checkErr, tape.ErrNoEnd):
			mode, name = ltfs.FindEnd, "find the end of the data"
		case v.keep:
			mode, name = ltfs.KeepLostBlocks, "back to the last index, and save the blocks after it"
		}
		v.r.say("Repairing the tape with ltfsck: %s.", name)
		start := time.Now()
		err := whenFree(ctx, v.r.say, func() error {
			_, err := v.t.ltfs.Repair(ctx, mode)
			return err
		})
		repair := &repairStep{Mode: name, Seconds: seconds(start)}
		if err != nil {
			repair.Error = err.Error()
		}
		v.r.change(func() { res.Repair = repair })
		if err := errors.Join(err, v.r.save()); err != nil {
			return err
		}
		if vol, err = v.t.mount(ctx, v.r, ltfs.MountOptions{ReadOnly: true}); err != nil {
			return err
		}
	}
	err = v.sameTape()
	if err == nil {
		err = v.compareFiles(ctx, vol.Dir())
	}
	if err := errors.Join(err, stop(vol)); err != nil {
		return err
	}

	v.r.say("Checking the tape again, to time ltfsck on a good tape.")
	again, _, err := v.check(ctx)
	v.r.change(func() { res.Again = again })
	return err
}

// repairable reports whether ltfsck has a mode for what is wrong with the tape.
func repairable(err error) bool {
	return errors.Is(err, tape.ErrNeedsRepair) || errors.Is(err, tape.ErrNoEnd)
}

func stopIf(v volume) error {
	if v == nil {
		return nil
	}
	return stop(v)
}

func (v *verification) sameTape() error {
	if want := v.results.Log.UUID; want != "" && v.t.UUID != want {
		return fmt.Errorf("the log is about another tape or an earlier format: the volume is %s, not %s", v.t.UUID, want)
	}
	return nil
}

// check runs ltfsck without a repair. err is only an interruption; what is wrong
// with the tape is in found.
func (v *verification) check(ctx context.Context) (s checkStep, found, err error) {
	start := time.Now()
	result, found := v.t.check(ctx, v.r)
	s = checkStep{Seconds: seconds(start), Outcome: "good", Indexes: len(result.Indexes)}
	if len(result.Indexes) > 0 {
		newest := result.Indexes[0]
		s.Newest, s.NewestBlock = newest.Generation, fmt.Sprintf("%s:%d", newest.Position.Partition, newest.Position.Block)
	}
	switch {
	case found == nil:
		return s, nil, nil
	case errors.Is(found, tape.ErrNoEnd):
		s.Outcome = "needs a repair, because the end of the data is not marked"
	case errors.Is(found, tape.ErrNeedsRepair):
		s.Outcome = "needs a repair"
	default:
		s.Outcome = "failed"
	}
	s.Error = found.Error()
	return s, found, ctx.Err()
}

// lostAndFound is where ltfsck puts blocks that belong to no file.
const lostAndFound = "_ltfs_lostandfound"

// compareFiles looks for every file of the log below dir.
func (v *verification) compareFiles(ctx context.Context, dir string) (err error) {
	table, err := v.r.table("files.csv", "file", "bytes", "promise", "found", "bytes_on_tape", "content")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, table.close()) }()
	res := v.results
	var lost int64
	expected := map[string]bool{}
	for i := range res.Files {
		f := &res.Files[i]
		expected[filepath.Dir(f.Name)], expected[f.Name] = true, true
		f.Found, f.Content = "missing", "not read"
		info, err := os.Stat(filepath.Join(dir, f.Name))
		if err == nil {
			f.OnTape, f.Found = info.Size(), "partial"
			if f.OnTape == f.Size {
				f.Found = "complete"
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	// The last synced files come first: if a sync promises too much, they are the
	// ones that suffer.
	left := v.compare
	for i := len(res.Files) - 1; i >= 0 && left > 0; i-- {
		f := &res.Files[i]
		if f.Promise != "synced" || f.Found != "complete" {
			continue
		}
		left--
		v.r.say("Reading %s", f.Name)
		err := compareContent(ctx, filepath.Join(dir, f.Name), f.Name, f.Size)
		switch {
		case err == nil:
			f.Content = "same"
		case ctx.Err() != nil:
			return err
		default:
			f.Content = "damaged"
			v.r.note("%s is damaged: %v", f.Name, err)
		}
	}

	unexpected, recovered := 0, 0
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, path)
		switch {
		case err != nil:
			return err
		case strings.HasPrefix(name, lostAndFound+string(filepath.Separator)):
			recovered++
		case !e.IsDir() && expected[filepath.Dir(name)] && !expected[name]:
			unexpected++
		}
		return nil
	})
	if err != nil {
		return err
	}
	v.r.change(func() {
		res.FileCounts = &FileCounts{Unexpected: unexpected, RecoveredBlocks: recovered}
		for _, f := range res.Files {
			present := f.Found == "complete"
			switch f.Promise {
			case "synced":
				res.SyncedFiles++
				if present {
					res.SyncedPresent++
				} else {
					res.SyncedLost++
				}
			default:
				res.UnsyncedFiles++
				if present {
					res.UnsyncedPresent++
				}
			}
			if f.Content != "not read" {
				res.Compared++
			}
			if f.Content == "damaged" {
				res.Damaged++
			}
			lost += f.OnTape
		}
		res.LostBytes = max(0, res.Log.Accepted-lost)
	})
	for _, f := range res.Files {
		if err := table.add(f.Name, f.Size, f.Promise, f.Found, f.OnTape, f.Content); err != nil {
			return err
		}
	}
	return v.r.save()
}

func verifySummary(r *verifyResults) string {
	var b strings.Builder
	g := r.Log
	fmt.Fprintf(&b, "At the end of the log: %s. Last record at %s.\n", g.Moment, g.LastRecord.Format(time.RFC3339))
	fmt.Fprintf(&b, "Since the last index sync: %.0f s and %s. Interval: %.0f s.\n", g.SinceSync, formatSize(g.UnsyncedBytes/1e6*1e6), g.Interval)
	fmt.Fprintf(&b, "%d syncs took %.1f s (median), %.1f to %.1f s.\n\n", g.Syncs, g.SyncSeconds.Median, g.SyncSeconds.Least, g.SyncSeconds.Most)
	if c := r.Tape.Check; c.Outcome != "" {
		fmt.Fprintf(&b, "ltfsck before the repair: %s, %.1f s, %d indexes\n", c.Outcome, c.Seconds, c.Indexes)
		if m := r.Tape.Mount; m.Name != "" {
			mounted := "worked"
			if m.Error != "" {
				mounted = "failed"
			}
			fmt.Fprintf(&b, "mount before the repair: %s, %.1f s\n", mounted, m.Seconds)
		}
		if p := r.Tape.Repair; p != nil {
			outcome := "ok"
			if p.Error != "" {
				outcome = p.Error
			}
			fmt.Fprintf(&b, "repair (%s): %s, %.1f s\n", p.Mode, outcome, p.Seconds)
		}
		if c := r.Tape.Again; c.Outcome != "" {
			fmt.Fprintf(&b, "ltfsck on the good tape: %s, %.1f s, %d indexes\n", c.Outcome, c.Seconds, c.Indexes)
		}
		b.WriteString("\n")
	}
	if r.FileCounts == nil {
		b.WriteString("The files on the tape were not compared with the log, so this says nothing about them.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Files that were synced: %d, of them %d present and %d LOST.\n", r.SyncedFiles, r.SyncedPresent, r.SyncedLost)
	fmt.Fprintf(&b, "Files that were not synced: %d, of them %d present.\n", r.UnsyncedFiles, r.UnsyncedPresent)
	fmt.Fprintf(&b, "Read back and compared: %d, of them %d damaged.\n", r.Compared, r.Damaged)
	fmt.Fprintf(&b, "Lost: %s that LTFS had accepted.\n", formatSize(r.LostBytes))
	return b.String()
}
