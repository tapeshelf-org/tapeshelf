package lab

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// verifyResults says what a power cut left on the tape.
type verifyResults struct {
	Log logSummary `json:"log"`
	// Ends is what the drive says about the end of the data of each partition, before anything else
	// has looked at the tape. It is empty if the drive was not asked or gave no answer.
	Ends []string `json:"end_of_data,omitempty"`
	// Direct is what was found without LTFS, and nil until somebody has looked.
	Direct *directCounts `json:"without_ltfs,omitempty"`
	// Tape is what the programs of LTFS said.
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
	// SyncedLost breaks the promise of LTFS when it is not 0. It is nil if nobody has measured it; see
	// measured.
	SyncedLost      *int   `json:"synced_files_lost,omitempty"`
	UnsyncedFiles   int    `json:"unsynced_files"`
	UnsyncedPresent int    `json:"unsynced_files_present"`
	Compared        int    `json:"files_compared"`
	Damaged         *int   `json:"files_damaged,omitempty"`
	Unexpected      int    `json:"unexpected_files"`
	LostBytes       *int64 `json:"lost_bytes,omitempty"` // accepted by LTFS, but not on the tape
	// RecoveredBlocks are the files in _ltfs_lostandfound.
	RecoveredBlocks int `json:"recovered_blocks"`
}

// measured returns a number of things that are wrong, or nil if it is 0 only because no file was compared.
func measured[T int | int64](n T, compared int) *T {
	if n == 0 && compared == 0 {
		return nil
	}
	return &n
}

// directCounts compares the files of the logs with what the tape has without LTFS. That is the list of the
// last proper unmount, so only the files of sessions that ended with one must be there.
type directCounts struct {
	Seconds  float64 `json:"list_seconds"` // until the list of the files was read
	Sessions int     `json:"closed_sessions"`
	Files    int     `json:"files_of_closed_sessions"`
	Present  int     `json:"files_of_closed_sessions_present"`
	Lost     *int    `json:"files_of_closed_sessions_lost,omitempty"`
	// Interrupted are the files that were synced in a session without a proper unmount.
	Interrupted        int     `json:"synced_files_of_interrupted_sessions"`
	InterruptedPresent int     `json:"synced_files_of_interrupted_sessions_present"`
	Compared           int     `json:"files_compared"`
	Damaged            *int    `json:"files_damaged,omitempty"`
	Locates            int     `json:"locates"`
	Longest            float64 `json:"longest_locate_seconds"`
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
	Moment     string    `json:"moment_of_the_cut"`
	LastRecord time.Time `json:"last_record"`
	// IntoUnmount is how long after the beginning of the unmount the log ends, if it ends there.
	IntoUnmount    float64 `json:"seconds_from_unmount_to_last_record,omitempty"`
	Accepted       int64   `json:"accepted_bytes"`
	SyncedBytes    int64   `json:"synced_bytes"`
	SinceSync      float64 `json:"seconds_since_last_sync"`
	UnsyncedBytes  int64   `json:"accepted_bytes_since_last_sync"`
	Syncs          int     `json:"syncs"`
	SyncSeconds    spread  `json:"sync_seconds"`
	LastGeneration uint64  `json:"last_synced_generation"`
	LastLocation   string  `json:"last_synced_location"`
	Interval       float64 `json:"sync_interval_seconds"`
	During         string  `json:"during"`
	UUID           string  `json:"volume_uuid"`
	WriteError     string  `json:"write_error,omitempty"`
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
	// succeeded, "unsynced" if it was complete, and "unfinished" otherwise. Without
	// LTFS, it is "closed" if the session ended with a proper unmount.
	Promise string
	// Found is "complete", "partial", "missing" or notReadable.
	Found   string
	OnTape  int64
	Content string // "same", "damaged" or "not read"
}

// notReadable is about a file that is not in the index of the last proper unmount.
const notReadable = "not readable without the indexes of the data partition"

// readLog works out from the log what must be on the tape.
func readLog(records []record) (logSummary, []fileResult) {
	first, last := records[0], records[len(records)-1]
	s := logSummary{Records: len(records), LastRecord: last.UTC, Accepted: last.Bytes, Interval: first.SyncInterval,
		During: first.During, UUID: first.UUID, Moment: "writing"}
	var files []fileResult
	var syncs []float64
	syncedAt, unmountAt, pending := first.Elapsed, 0.0, 0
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
			s.Moment, pending, pendingBytes, unmountAt = "unmounting", len(files), r.Bytes, r.Elapsed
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
	// After an error the power was gone before the unmount.
	if strings.HasPrefix(s.Moment, "unmounting") && s.WriteError == "" {
		s.IntoUnmount = round(last.Elapsed-unmountAt, 1)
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
	read := fs.String("read", "", "`how many` files to read back and compare, from the last one backwards: a number, all or none (default: all without LTFS, and 10 with it)")
	repair := fs.Bool("repair", false, "start the programs of LTFS, and let ltfsck repair the tape if it does not mount. ONLY FOR A TAPE THAT MAY BE LOST")
	keep := fs.Bool("keep-lost-blocks", false, "with --repair: save what was written after the last index into _ltfs_lostandfound. This can take long")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *keep && !*repair {
		return errors.New("--keep-lost-blocks needs --repair")
	}
	compare := 0
	switch *read {
	case "":
		if compare = 1 << 30; *repair || o.dir != "" || o.ltfsDir != "" {
			compare = 10
		}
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
	if t.Drive != nil && *repair {
		if err := allowAppend(t.id); err != nil {
			return err
		}
	}
	return (&verification{l: l, r: r, t: t, results: results, logDir: *logDir, compare: compare, repair: *repair, keep: *keep}).run(ctx)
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
	logDir  string
	compare int
	repair  bool
	keep    bool
}

func (v *verification) run(ctx context.Context) error {
	if v.t.ltfs == nil {
		return v.compareFiles(ctx, v.t.content())
	}
	if v.t.Drive != nil {
		// The programs of LTFS can write to a tape also while they check it or mount it read-only, so
		// they need the option.
		if err := v.askDrive(ctx); err != nil || !v.repair {
			return err
		}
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
		if !v.repair {
			return fmt.Errorf("%w. No repair was started, because that needs --repair", mountErr)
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

// askDrive asks for the end of the data, and compares the files without LTFS unless a repair is allowed.
func (v *verification) askDrive(ctx context.Context) (err error) {
	dev, err := openFree(ctx, v.r.say, v.l.openSCSI, v.t.Drive.SG)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	if err := waitReady(ctx, dev, v.r.say); err != nil {
		return err
	}
	ends, err := dev.EndOfData()
	if err != nil {
		v.r.note("The drive does not say whether the data has its end: %v", err)
	}
	for p, end := range ends {
		v.r.say("The end of the data on partition %d: %s", p, end)
	}
	v.r.change(func() { v.results.Ends = endNames(ends) })
	if err := v.r.save(); err != nil {
		return err
	}
	if v.repair {
		if slices.Contains(ends, scsi.EndMissing) {
			v.r.note("The tape has no end of data, and --repair was given. ltfsck has repaired neither of the two tapes on which this was tried.")
		}
		return nil
	}
	return v.withoutLTFS(ctx, dev)
}

func endNames(ends []scsi.End) (names []string) {
	for _, end := range ends {
		names = append(names, end.String())
	}
	return names
}

// everySession adds the files of the other logs about the same volume, which are beside the one of the last
// session, and returns how many sessions ended with a proper unmount.
func (v *verification) everySession() (closed int, err error) {
	dir, err := filepath.Abs(v.logDir)
	if err != nil {
		return 0, err
	}
	logs, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "*", logName))
	if err != nil {
		return 0, err
	}
	var all []fileResult
	for _, path := range logs {
		records, err := readJournal(path)
		if err != nil {
			v.r.note("The log of another session is left out: %v", err)
			continue
		}
		if records[0].UUID != v.t.UUID {
			continue
		}
		_, files := readLog(records)
		if last := records[len(records)-1]; last.Event == evUnmountEnd && last.Error == "" {
			closed++
			for i := range files {
				if files[i].Promise == "synced" {
					files[i].Promise = "closed"
				}
			}
		}
		all = append(all, files...)
	}
	v.results.Files = all
	return closed, nil
}

// withoutLTFS compares the files with the direct volume, which only reads. Whatever the logs do not know
// stays out of it.
func (v *verification) withoutLTFS(ctx context.Context, dev *scsi.Device) (err error) {
	table, err := v.r.table("locates.csv", locateColumns...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, table.close()) }()
	v.r.say("Reading the tape without LTFS. Nothing is written and nothing is repaired.")
	counts, number, start := &directCounts{}, 0, time.Now()
	vol, err := ltfs.OpenWithoutLTFS(ctx, dev, slog.New(v.r.messages), v.r.located(table, &number, &counts.Locates, &counts.Longest))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, vol.Unmount()) }()
	counts.Seconds = seconds(start)
	if name := vol.Info().Name; name != volumeName {
		v.r.redact.add(name)
		return fmt.Errorf("the volume is called %q, so no lab command has formatted it", name)
	}
	v.r.change(func() { v.t.UUID = vol.Info().UUID })
	if err := v.sameTape(); err != nil {
		return err
	}
	if counts.Sessions, err = v.everySession(); err != nil {
		return err
	}
	list, err := vol.List(ctx)
	if err != nil {
		return err
	}

	files := v.results.Files
	byName := map[string]int{}
	for i := range files {
		f := &files[i]
		byName[f.Name] = i
		f.Found, f.Content = "missing", "not read"
		if f.Promise == "synced" {
			f.Found = notReadable
		}
	}
	var complete []int // in the order of the tape
	for _, found := range list {
		i, ok := byName[found.Path]
		if !ok {
			continue
		}
		f := &files[i]
		f.OnTape, f.Found = found.Size, "partial"
		if f.OnTape == f.Size {
			f.Found, complete = "complete", append(complete, i)
		}
	}
	for _, f := range files {
		if f.Found != "complete" && f.Promise != "unsynced" && f.Promise != "unfinished" {
			v.r.say("%s: %s", f.Name, f.Found)
		}
	}

	// What was compared counts also if the drive goes away in the middle.
	var failure error
	for _, i := range complete[max(0, len(complete)-v.compare):] {
		f := &files[i]
		number++
		v.r.say("Reading file %d, %s", number, f.Name)
		err := compareDirectly(ctx, vol, f)
		switch {
		case err == nil:
			f.Content = "same"
		case ctx.Err() == nil && (errors.Is(err, errDiffers) || errors.Is(err, tape.ErrMedia)):
			f.Content = "damaged"
			v.r.note("%s is damaged: %v", f.Name, err)
		default:
			failure = err
		}
		if failure != nil {
			break
		}
	}

	v.r.change(func() {
		lost, damaged := 0, 0
		for _, f := range files {
			present := f.Found == "complete"
			switch f.Promise {
			case "closed":
				counts.Files++
				if present {
					counts.Present++
				} else {
					lost++
				}
			case "synced":
				counts.Interrupted++
				if present {
					counts.InterruptedPresent++
				}
			}
			if f.Content != "not read" {
				counts.Compared++
			}
			if f.Content == "damaged" {
				damaged++
			}
		}
		counts.Lost, counts.Damaged = measured(lost, counts.Compared), measured(damaged, counts.Compared)
		v.results.Direct = counts
	})
	return errors.Join(failure, v.writeFiles(), v.r.save())
}

func compareDirectly(ctx context.Context, vol tape.Volume, f *fileResult) error {
	content, err := vol.Open(ctx, f.Name, 0, f.Size)
	if err != nil {
		return err
	}
	return errors.Join(compareReader(ctx, content, f.Name, f.Size), content.Close())
}

// writeFiles writes files.csv.
func (v *verification) writeFiles() (err error) {
	table, err := v.r.table("files.csv", "file", "bytes", "promise", "found", "bytes_on_tape", "content")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, table.close()) }()
	for _, f := range v.results.Files {
		if err := table.add(f.Name, f.Size, f.Promise, f.Found, f.OnTape, f.Content); err != nil {
			return err
		}
	}
	return nil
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
func (v *verification) compareFiles(ctx context.Context, dir string) error {
	res := v.results
	var onTape int64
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
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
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
		lost, damaged := 0, 0
		for _, f := range res.Files {
			present := f.Found == "complete"
			switch f.Promise {
			case "synced":
				res.SyncedFiles++
				if present {
					res.SyncedPresent++
				} else {
					lost++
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
				damaged++
			}
			onTape += f.OnTape
		}
		res.SyncedLost, res.Damaged = measured(lost, res.Compared), measured(damaged, res.Compared)
		res.LostBytes = measured(max(0, res.Log.Accepted-onTape), res.Compared)
	})
	return errors.Join(v.writeFiles(), v.r.save())
}

func verifySummary(r *verifyResults) string {
	var b strings.Builder
	g := r.Log
	fmt.Fprintf(&b, "At the end of the log: %s. Last record at %s.\n", g.Moment, g.LastRecord.Format(time.RFC3339))
	switch {
	case g.IntoUnmount == 0:
	case g.Moment == "unmounting":
		fmt.Fprintf(&b, "The last heartbeat came %.1f s after the unmount began.\n", g.IntoUnmount)
	default:
		fmt.Fprintf(&b, "The unmount failed %.1f s after it began, so the power went before that.\n", g.IntoUnmount)
	}
	fmt.Fprintf(&b, "Since the last index sync: %.0f s and %s. Interval: %.0f s.\n", g.SinceSync, formatSize(g.UnsyncedBytes/1e6*1e6), g.Interval)
	fmt.Fprintf(&b, "%d syncs took %.1f s (median), %.1f to %.1f s.\n\n", g.Syncs, g.SyncSeconds.Median, g.SyncSeconds.Least, g.SyncSeconds.Most)
	if r.Ends != nil {
		fmt.Fprintf(&b, "end of the data, by partition: %v\n", r.Ends)
	}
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
	if r.Direct != nil {
		b.WriteString(directVerifySummary(r))
		return b.String()
	}
	if r.FileCounts == nil {
		b.WriteString("The files on the tape were not looked at, so nobody knows whether one is lost.\n")
		return b.String()
	}
	if r.SyncedLost == nil {
		fmt.Fprintf(&b, "Files that were synced: %d, of them %d in the list of the tape.\n", r.SyncedFiles, r.SyncedPresent)
	} else {
		fmt.Fprintf(&b, "Files that were synced: %d, of them %d present and %d LOST.\n", r.SyncedFiles, r.SyncedPresent, *r.SyncedLost)
	}
	fmt.Fprintf(&b, "Files that were not synced: %d, of them %d present.\n", r.UnsyncedFiles, r.UnsyncedPresent)
	b.WriteString(comparedSummary(r.Compared, r.Damaged))
	if r.LostBytes != nil {
		fmt.Fprintf(&b, "Lost: %s that LTFS had accepted.\n", formatSize(*r.LostBytes))
	}
	return b.String()
}

func comparedSummary(compared int, damaged *int) string {
	if damaged == nil {
		return "No file was read back and compared, so the content was not looked at.\n"
	}
	return fmt.Sprintf("Read back and compared: %d, of them %d damaged.\n", compared, *damaged)
}

func directVerifySummary(r *verifyResults) string {
	var b strings.Builder
	d := r.Direct
	fmt.Fprintf(&b, "Read without LTFS: the list in %.1f s, %d times LOCATE, the longest one %.1f s.\n", d.Seconds, d.Locates, d.Longest)
	switch {
	case d.Files == 0:
		b.WriteString("The logs know no file of a session that ended with a proper unmount.\n")
	case d.Lost == nil:
		fmt.Fprintf(&b, "Files of %d sessions with a proper unmount: %d, of them %d in the list of the tape.\n", d.Sessions, d.Files, d.Present)
	default:
		fmt.Fprintf(&b, "Files of %d sessions with a proper unmount: %d, of them %d present and %d LOST.\n", d.Sessions, d.Files, d.Present, *d.Lost)
	}
	if d.Interrupted > 0 {
		fmt.Fprintf(&b, "Files that were synced in an interrupted session: %d, of them %d in the list of the tape. The others are %s.\n",
			d.Interrupted, d.InterruptedPresent, notReadable)
	}
	b.WriteString(comparedSummary(d.Compared, d.Damaged))
	if d.Interrupted > d.InterruptedPresent && len(r.Ends) > 0 && !slices.Contains(r.Ends, scsi.EndMissing.String()) && !slices.Contains(r.Ends, scsi.EndUnknown.String()) {
		b.WriteString("Every partition has its end of data, so LTFS may be able to repair the tape: --repair starts that.\n")
	}
	return b.String()
}
