package lab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// cut turns the report of a proper run into that of a run that a power cut ended
// before the record with this number, and returns the files that must be there.
func cut(t *testing.T, dir string, seq int) {
	t.Helper()
	lines := strings.SplitAfter(readFile(t, dir, logName), "\n")
	// The last line is half written, and some filesystems add zeros.
	content := strings.Join(lines[:seq-1], "") + lines[seq-1][:20]
	if err := os.WriteFile(filepath.Join(dir, logName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func is(n *int, want int) bool { return n != nil && *n == want }

func TestPowerCut(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	logDir := f.must(append([]string{"powercut", "write", "--for", "9s", "--sync", "2s", "--rate", "5", "--file-size", "2500KB"}, erase...)...)
	noSecrets(t, logDir)
	records, err := readJournal(filepath.Join(logDir, logName))
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range records {
		if r.Seq != i+1 || i > 0 && r.Elapsed < records[i-1].Elapsed || r.UTC.IsZero() {
			t.Fatalf("record %d = %+v", i, r)
		}
	}
	if r := records[0]; r.Event != evStart || r.UUID == "" || r.SyncInterval != 2 || r.During != "write" {
		t.Errorf("first record = %+v", r)
	}
	if r := records[len(records)-1]; r.Event != evUnmountEnd || r.Error != "" {
		t.Errorf("last record = %+v", r)
	}
	for _, event := range []string{evFileBegin, evFileEnd, evProgress, evSyncBegin, evSyncEnd, evUnmountBegin} {
		if !slices.ContainsFunc(records, func(r record) bool { return r.Event == event }) {
			t.Errorf("the log has no %s", event)
		}
	}

	// Without a cut everything is there.
	dir := f.must("powercut", "verify", "--repair")
	var whole verifyResults
	readReport(t, dir, &whole)
	if !is(whole.SyncedLost, 0) || whole.SyncedFiles < 10 || whole.Compared != 10 || !is(whole.Damaged, 0) || whole.Tape.Repair != nil || whole.Tape.Check.Indexes == 0 {
		t.Errorf("after a proper end: %+v", whole)
	}

	// Now the power goes in the middle of the last file before the last sync.
	last := 0
	for i, r := range records {
		if r.Event == evSyncBegin {
			last = i
		}
	}
	// On a busy computer, a record about the progress can come between that end and the sync.
	for last > 0 && records[last].Event != evFileEnd {
		last--
	}
	cutAt := records[last].Seq
	cut(t, logDir, cutAt)
	kept, err := readJournal(filepath.Join(logDir, logName))
	if err != nil || len(kept) != cutAt-1 {
		t.Fatalf("%d records, want %d, %v", len(kept), cutAt-1, err)
	}
	_, files := readLog(kept)
	lost := 0
	for _, file := range files {
		if file.Promise != "synced" {
			lost++
			if err := os.Remove(filepath.Join(f.content, file.Name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(f.programs, damagedFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dir = f.must("powercut", "verify", "--repair", "--read", "all", "--log", logDir)
	noSecrets(t, dir)
	var results verifyResults
	readReport(t, dir, &results)
	if results.Tape.Check.Outcome != "needs a repair" || results.Tape.Mount.Error == "" || results.Tape.Repair == nil || results.Tape.Repair.Error != "" || results.Tape.Again.Outcome != "good" {
		t.Errorf("tape = %+v, repair = %+v", results.Tape, results.Tape.Repair)
	}
	if !is(results.SyncedLost, 0) || results.SyncedFiles == 0 || results.Compared != results.SyncedFiles || results.UnsyncedFiles != lost || results.UnsyncedPresent != 0 {
		t.Errorf("files = %+v", results)
	}
	if results.Log.Moment != "writing" || results.LostBytes == nil || *results.LostBytes <= 0 || *results.LostBytes > results.Log.UnsyncedBytes || results.Log.SinceSync < 1 || results.Log.SyncSeconds.Most < 0 {
		t.Errorf("log = %+v, files = %+v", results.Log, results.FileCounts)
	}
	if got := column(t, dir, "files.csv", "promise"); len(got) != len(files) || !slices.Contains(got, "synced") || !slices.Contains(got, "unfinished") {
		t.Errorf("files.csv = %q", got)
	}

	// A tape that breaks the promise: one synced file is gone, one is damaged and
	// one is cut off.
	synced := files[:results.SyncedFiles]
	damage := filepath.Join(f.content, synced[1].Name)
	content := []byte(readFile(t, damage))
	content[len(content)/2] ^= 1
	if err := os.WriteFile(damage, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(f.content, synced[2].Name), 5); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.content, synced[0].Name)); err != nil {
		t.Fatal(err)
	}
	dir = f.must("powercut", "verify", "--repair", "--read", "all", "--log", logDir)
	readReport(t, dir, &results)
	if !is(results.SyncedLost, 2) || !is(results.Damaged, 1) {
		t.Errorf("after damage: %+v, want 2 lost and 1 damaged", results.FileCounts)
	}
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, "2 LOST") || !strings.Contains(text, "1 damaged") {
		t.Errorf("summary.txt:\n%s", text)
	}
}

// The lab may try what Drive never does, so it goes on to a repair also without an end of data.
func TestRepairable(t *testing.T) {
	for err, want := range map[error]bool{tape.ErrNeedsRepair: true, tape.ErrNoEnd: true, tape.ErrNoVolume: false, nil: false} {
		if got := repairable(err); got != want {
			t.Errorf("repairable(%v) = %t", err, got)
		}
	}
}

// The user switches the drive on and runs verify at once, as the command says. The drive needs
// about two minutes to start.
func TestVerifyWhileTheDriveStarts(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.must(append([]string{"powercut", "write", "--for", "4s", "--sync", "1s", "--rate", "5", "--file-size", "2500KB"}, erase...)...)
	starts := func(lasts time.Duration) {
		f.drive.failures = map[byte][][3]byte{0x00: slices.Repeat([][3]byte{{2, 0x3E, 0}}, int(lasts/(2*time.Second)))}
	}
	starts(2 * time.Minute)
	dir := f.must("powercut", "verify", "--repair")
	var results verifyResults
	readReport(t, dir, &results)
	if results.FileCounts == nil || results.SyncedFiles == 0 || !is(results.SyncedLost, 0) {
		t.Errorf("files = %+v", results.FileCounts)
	}
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, "0 LOST") {
		t.Errorf("summary.txt:\n%s", text)
	}

	// The list of the tape has the files, but nobody has read one.
	dir = f.must("powercut", "verify", "--repair", "--read", "none")
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, "was not looked at") || strings.Contains(text, "LOST") || strings.Contains(text, "Lost:") || strings.Contains(text, "damaged") {
		t.Errorf("summary.txt without a comparison:\n%s", text)
	}
	if text := readFile(t, dir, "report.json"); strings.Contains(text, "synced_files_lost") || strings.Contains(text, "lost_bytes") || strings.Contains(text, "files_damaged") {
		t.Errorf("report.json without a comparison:\n%s", text)
	}

	// It never becomes ready, so nobody has looked for the files.
	starts(time.Hour)
	dir, err := f.do("powercut", "verify", "--repair")
	if err == nil || !strings.Contains(err.Error(), "still not ready after 10m") || !strings.Contains(err.Error(), "2/3E00h") {
		t.Errorf("verify = %v", err)
	}
	if left := len(f.drive.failures[0x00]); left < 1400 {
		t.Errorf("the drive was asked until %d answers were left", left)
	}
	text := readFile(t, dir, "summary.txt")
	for _, number := range []string{"LOST", "present", "compared:", "Lost:", "ltfsck", "mount before"} {
		if strings.Contains(text, number) {
			t.Errorf("the summary has %q about a tape that nobody looked at:\n%s", number, text)
		}
	}
	if !strings.Contains(text, "were not looked at") || strings.Contains(readFile(t, dir, "report.json"), "synced_files") {
		t.Errorf("summary.txt:\n%s\nreport.json:\n%s", text, readFile(t, dir, "report.json"))
	}
}

func TestPowerCutOfAnotherTape(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	dir := f.must(append([]string{"powercut", "write", "--for", "2s", "--sync", "1s", "--rate", "10", "--file-size", "5MB"}, erase...)...)
	path := filepath.Join(dir, logName)
	if err := os.WriteFile(path, []byte(strings.Replace(readFile(t, path), "77a0f881", "00000000", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.do("powercut", "verify", "--repair"); err == nil || !strings.Contains(err.Error(), "another tape") {
		t.Errorf("verify = %v", err)
	}
	f.drive.remember(0x0803, "Photos", 160)
	if _, err := f.do("powercut", "verify", "--repair"); err == nil || !strings.Contains(err.Error(), "only for a tape that a lab command has formatted") {
		t.Errorf("verify of a tape that is not ours = %v", err)
	}
}

// A log inside the container would be gone with it.
func TestPowerCutNeedsADurableLog(t *testing.T) {
	for _, kind := range []string{"overlay", "tmpfs"} {
		f := newFakeLab(t)
		f.connect()
		f.filesystem = func(string) string { return kind }
		f.blocks = [][]byte{[]byte("old data")}
		if _, err := f.do(append([]string{"powercut", "write"}, erase...)...); err == nil || !strings.Contains(err.Error(), "only in the container") {
			t.Errorf("a log on %s = %v", kind, err)
		}
		f.untouched("powercut write")
	}
}

func TestReadLog(t *testing.T) {
	begin := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	seq := 0
	// The clock of the NAS jumps back an hour in the middle. Nothing may depend on
	// it.
	at := func(elapsed float64, event string, bytes int64) record {
		seq++
		utc := begin.Add(time.Duration(elapsed) * time.Second)
		if elapsed > 15 {
			utc = utc.Add(-time.Hour)
		}
		return record{Seq: seq, Elapsed: elapsed, UTC: utc, Event: event, Bytes: bytes, File: "f", Size: 100}
	}
	log := []record{
		at(0, evStart, 0),
		at(1, evFileBegin, 0), at(5, evFileEnd, 100),
		at(6, evFileBegin, 100), at(10, evFileEnd, 200),
		at(10, evSyncBegin, 200), at(12, evSyncEnd, 200),
		at(12, evFileBegin, 200), at(20, evFileEnd, 300),
		at(21, evFileBegin, 300), at(25, evProgress, 350),
	}
	log[6].Seconds, log[6].Generation = 2, 7
	promises := func(records []record) (logSummary, string) {
		s, files := readLog(records)
		var p []string
		for _, f := range files {
			p = append(p, f.Promise)
		}
		return s, strings.Join(p, " ")
	}
	s, p := promises(log)
	if p != "synced synced unsynced unfinished" || s.Moment != "writing" || s.SinceSync != 13 || s.UnsyncedBytes != 150 || s.LastGeneration != 7 || s.SyncSeconds.Median != 2 {
		t.Errorf("%q, %+v", p, s)
	}
	// In a sync. It did not end, so it promises nothing.
	s, p = promises(append(slices.Clone(log[:9]), at(21, evSyncBegin, 300)))
	if p != "synced synced unsynced" || s.Moment != "syncing the index" || s.UnsyncedBytes != 100 {
		t.Errorf("in a sync: %q, %+v", p, s)
	}
	// In the unmount, whose log goes on.
	s, p = promises(append(slices.Clone(log[:9]), at(21, evUnmountBegin, 300), at(21.4, evProgress, 300)))
	if p != "synced synced unsynced" || s.Moment != "unmounting" || s.IntoUnmount != 0.4 {
		t.Errorf("in the unmount: %q, %+v", p, s)
	}
	// The drive alone lost power: the program went on and failed.
	broken := append(slices.Clone(log), at(26, evError, 350), at(26, evUnmountBegin, 350), at(90, evUnmountEnd, 350))
	broken[11].Error, broken[13].Error = "input/output error", "no index"
	s, p = promises(broken)
	if p != "synced synced unsynced unfinished" || s.WriteError == "" || s.SinceSync != 14 || s.Moment != "unmounting, which failed" || s.IntoUnmount != 0 {
		t.Errorf("after an error: %q, %+v", p, s)
	}
	// A proper end makes the last file safe too.
	s, p = promises(append(slices.Clone(log[:9]), at(21, evUnmountBegin, 300), at(22, evUnmountEnd, 300)))
	if p != "synced synced synced" || s.UnsyncedBytes != 0 || !strings.HasPrefix(s.Moment, "nothing") {
		t.Errorf("after a proper end: %q, %+v", p, s)
	}
}

func TestDamagedJournal(t *testing.T) {
	line := func(r record) string {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	good := line(record{Seq: 1, Event: evStart}) + line(record{Seq: 2, Event: evProgress})
	for _, tt := range []struct {
		name, content string
		records       int // 0 for an error
	}{
		{"whole", good, 2},
		{"half a line", good + `{"seq":3,"ela`, 2},
		{"zeros", good + "\x00\x00\x00\x00", 2},
		{"damage in the middle", line(record{Seq: 1, Event: evStart}) + "{\"se\n" + line(record{Seq: 3}), 0},
		{"another file", "hello\n", 0},
		{"empty", "", 0},
	} {
		path := filepath.Join(t.TempDir(), logName)
		if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
			t.Fatal(err)
		}
		records, err := readJournal(path)
		if len(records) != tt.records || (err != nil) != (tt.records == 0) {
			t.Errorf("%s: %d records, %v, want %d", tt.name, len(records), err, tt.records)
		}
	}
}

// The record of a step is on the disk when the step begins.
func TestJournalComesFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), logName)
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	j := &journal{f: file, begin: time.Now()}
	for i := 1; i <= 3; i++ {
		if err := j.add(record{Event: evStart}); err != nil {
			t.Fatal(err)
		}
		if records, err := readJournal(path); err != nil || len(records) != i {
			t.Errorf("%d records after %d, %v", len(records), i, err)
		}
	}
	file.Close()
	if err := j.add(record{Event: evSyncBegin}); err == nil {
		t.Error("a record that cannot be written = nil, so the tape would be ahead of the log")
	}
}

// The log goes on during the unmount, so that it shows when the power went.
func TestPowerCutDuringTheUnmount(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.unmount = 3 * time.Second
	dir := f.must(append([]string{"powercut", "write", "--for", "3s", "--sync", "1s", "--rate", "5", "--file-size", "2500KB"}, erase...)...)
	records, err := readJournal(filepath.Join(dir, logName))
	if err != nil {
		t.Fatal(err)
	}
	begin := slices.IndexFunc(records, func(r record) bool { return r.Event == evUnmountBegin })
	if during := len(records) - begin - 2; begin < 0 || during < 10 {
		t.Fatalf("%d records during an unmount of 3 s", during)
	}
	if !strings.Contains(f.out.String(), "THE UNMOUNT BEGINS NOW") {
		t.Errorf("the terminal does not say when the unmount begins:\n%s", f.out)
	}
	s, _ := readLog(records[:begin+6])
	if text := verifySummary(&verifyResults{Log: s}); s.Moment != "unmounting" || !strings.Contains(text, "The last heartbeat came 1.0 s after the unmount began") {
		t.Errorf("%+v\n%s", s, text)
	}
}

// With --during idle, the tape stays mounted and nothing is written after the first sync.
func TestPowerCutOfAnIdleTape(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	dir := f.must(append([]string{"powercut", "write", "--during", "idle", "--for", "2m", "--sync", "2s", "--rate", "5", "--file-size", "2500KB"}, erase...)...)
	records, err := readJournal(filepath.Join(dir, logName))
	if err != nil {
		t.Fatal(err)
	}
	sync := slices.IndexFunc(records, func(r record) bool { return r.Event == evSyncEnd })
	last := records[len(records)-1]
	if sync < 0 || last.Bytes != records[sync].Bytes || last.Elapsed-records[sync].Elapsed < 60 {
		t.Errorf("record %d is the first sync, and the last one is %+v", sync, last)
	}
}

func TestVerifySummary(t *testing.T) {
	log := logSummary{Moment: "writing"}
	for name, tt := range map[string]struct {
		results verifyResults
		want    []string
		not     []string
	}{
		"compared": {
			verifyResults{Log: log, FileCounts: &FileCounts{SyncedFiles: 3, SyncedPresent: 3, SyncedLost: new(0), Compared: 3, Damaged: new(0), LostBytes: new(int64(0))}},
			[]string{"3 present and 0 LOST", "compared: 3, of them 0 damaged", "Lost: 0B"}, []string{"not looked at"},
		},
		"not compared": {
			verifyResults{Log: log, FileCounts: &FileCounts{SyncedFiles: 3, SyncedPresent: 3}},
			[]string{"3 in the list of the tape", "not looked at"}, []string{"LOST", "Lost", "damaged"},
		},
		"the repair failed": {
			func() verifyResults {
				r := verifyResults{Log: log}
				r.Tape.Check.Outcome, r.Tape.Repair = "needs a repair", &repairStep{Mode: "find the end of the data", Error: "ltfsck failed"}
				return r
			}(),
			[]string{"repair (find the end of the data): ltfsck failed", "not looked at"}, []string{"LOST", "Lost", "damaged", "present"},
		},
		"without LTFS, compared": {
			verifyResults{Log: log, Ends: []string{"marked", "missing"}, Direct: &directCounts{Sessions: 1, Files: 3, Present: 2, Lost: new(1), Interrupted: 4, Compared: 2, Damaged: new(0)}},
			[]string{"[marked missing]", "2 present and 1 LOST", "4, of them 0 in the list", notReadable, "0 damaged"}, []string{"not looked at", "--repair"},
		},
		"without LTFS, no closed session": {
			verifyResults{Log: log, Ends: []string{"marked", "marked"}, Direct: &directCounts{Interrupted: 4}},
			[]string{"no file of a session", "not looked at", "--repair"}, []string{"LOST", "damaged"},
		},
	} {
		text := verifySummary(&tt.results)
		for _, want := range tt.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s: no %q in\n%s", name, want, text)
			}
		}
		for _, not := range tt.not {
			if strings.Contains(text, not) {
				t.Errorf("%s: %q in\n%s", name, not, text)
			}
		}
	}
}
