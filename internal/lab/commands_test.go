package lab

import (
	"context"
	"encoding/csv"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// table reads a CSV file and returns a column of it.
func column(t *testing.T, dir, file, name string) []string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(readFile(t, dir, file))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(rows[0], name)
	if i < 0 {
		t.Fatalf("%s has no column %q but %q", file, name, rows[0])
	}
	var values []string
	for _, row := range rows[1:] {
		values = append(values, row[i])
	}
	return values
}

// erase is what every command that writes a tape needs.
var erase = []string{"--erase", cartridgeSerial}

// small makes the commands write little.
var smallThroughput = []string{"throughput", "--rates", "50,20", "--buffers", "4MB", "--case-size", "40MB"}

func TestThroughputOfATape(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	dir := f.must(append(slices.Clone(smallThroughput), erase...)...)
	noSecrets(t, dir)

	var results throughputResults
	r := readReport(t, dir, &results)
	if r.Status != finished || r.Finished == nil || r.Version != "test" || r.Target == nil || r.Target.Tape != "LTO-5" || r.Target.UUID == "" {
		t.Errorf("report = %+v, target = %+v", r, r.Target)
	}
	if results.Path != "ltfs" || results.Compression != "true" || !strings.Contains(results.Repositions, "34h") || len(results.Cases) != 2 {
		t.Fatalf("results = %+v", results)
	}
	c := results.Cases[1]
	if c.BytesOut != 40e6 || c.ToTapeMB < 18 || c.ToTapeMB > 25 || c.AfterEmpty < 18 || c.AfterEmpty > 21 {
		t.Errorf("case 2 = %+v, want 40 MB at about 20 MB/s", c)
	}
	// 4 MB at 20 MB/s.
	if c.Primed < 0.15 || c.Primed > 0.35 {
		t.Errorf("priming took %g s, want about 0.2", c.Primed)
	}
	if c.Repositions == nil || c.Repositions.Max != 7 || c.Before == nil || *c.Before.HostBytes != 2e9 {
		t.Errorf("counters = %+v %+v", c.Repositions, c.Before)
	}
	if got := column(t, dir, "cases.csv", "repositions_max"); !slices.Equal(got, []string{"7", "7"}) {
		t.Errorf("repositions in cases.csv = %q", got)
	}
	if got := column(t, dir, "samples.csv", "repositions_per_100mb"); len(got) < 2 || !slices.Contains(got, "7") {
		t.Errorf("repositions in samples.csv = %q", got)
	}
	// It is read with the counters, so in every other line.
	if got := column(t, dir, "samples.csv", "drive_temperature_c"); len(got) < 2 || !slices.Contains(got, "52") || slices.ContainsFunc(got, func(s string) bool { return s != "" && s != "52" }) {
		t.Errorf("temperatures in samples.csv = %q", got)
	}
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, "log page 34h") || !strings.Contains(text, "finished") {
		t.Errorf("summary.txt:\n%s", text)
	}
	if !strings.Contains(readFile(t, dir, "ltfs.log"), "Medium formatted successfully") {
		t.Error("ltfs.log does not have the messages of mkltfs")
	}
	if !strings.Contains(f.out.String(), "cartridge serial       "+cartridgeSerial) {
		t.Errorf("the terminal does not show the tape:\n%s", f.out)
	}
}

func TestThroughputWithoutCounter(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.drive.noCount = true
	dir := f.must(append(slices.Clone(smallThroughput), erase...)...)
	var results throughputResults
	r := readReport(t, dir, &results)
	if !strings.HasPrefix(results.Repositions, "the pauses") || len(r.Notes) == 0 || results.Cases[0].Repositions != nil {
		t.Errorf("repositions = %q, notes = %q", results.Repositions, r.Notes)
	}
}

func TestThroughputRaw(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.blocks = [][]byte{[]byte("ustar")}
	dir := f.must("throughput", "--raw", "--erase", cartridgeSerial, "--rates", "50,40", "--buffers", "4MB", "--case-size", "8MB")
	noSecrets(t, dir)
	var results throughputResults
	readReport(t, dir, &results)
	if results.Path != "raw" || len(results.Cases) != 2 || results.Cases[1].BytesOut != 8e6 || results.Cases[1].Repositions == nil {
		t.Errorf("results = %+v", results)
	}
	if len(f.blocks) != 9 { // 8 blocks, and a file mark
		t.Errorf("the tape has %d blocks, want 9: the second case starts at the beginning", len(f.blocks))
	}
	for _, path := range f.opened {
		if path != "/dev/sg1" && path != "/dev/nst0" {
			t.Errorf("the command opened %s", path)
		}
	}
}

func TestThroughputFromARealDirectory(t *testing.T) {
	source := t.TempDir()
	for _, name := range []string{"holiday.mov", "sub/letter.txt"} {
		path := filepath.Join(source, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, make([]byte, 3e6), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	f := newFakeLab(t)
	dir := f.must("throughput", "--dir", filepath.Join(t.TempDir(), "trial"), "--source", source, "--rates", "20", "--buffers", "4MB", "--case-size", "10MB")
	var results throughputResults
	r := readReport(t, dir, &results)
	if results.Source != "directory" || results.Cases[0].BytesOut != 10e6 || results.SourceAlone == nil || results.SourceAlone.Bytes != 16e6 {
		t.Errorf("results = %+v, alone = %+v", results, results.SourceAlone)
	}
	if len(r.Notes) == 0 || !strings.Contains(r.Notes[0], "more than once") {
		t.Errorf("notes = %q, want one about files that are read twice", r.Notes)
	}
	for _, file := range []string{"report.json", "samples.csv", "cases.csv"} {
		if text := readFile(t, dir, file); strings.Contains(text, "holiday") || strings.Contains(text, "letter") {
			t.Errorf("%s contains the name of a file", file)
		}
	}
}

func TestCommandsInADirectory(t *testing.T) {
	for _, option := range []string{"--dir", "--ltfs-dir"} {
		t.Run(strings.TrimPrefix(option, "--"), func(t *testing.T) {
			f := newFakeLab(t)
			trial := filepath.Join(t.TempDir(), "trial")
			for _, tt := range []struct {
				args  []string
				files []string
			}{
				{[]string{"roundtrip", "--total", "3MB", "--file-size", "1MB"}, []string{"steps.csv"}},
				{append(slices.Clone(smallThroughput), "--append"), []string{"cases.csv", "samples.csv", "stalls.csv"}},
				{[]string{"powercut write", "--for", "5s", "--sync", "2s", "--rate", "5", "--file-size", "2MB"}, []string{logName}},
				{[]string{"powercut verify"}, []string{"files.csv"}},
				{[]string{"sgio", "--rate", "2", "--buffer", "4MB", "--file-size", "1MB"}, []string{"reads.csv", "samples.csv"}},
			} {
				args := append(strings.Fields(tt.args[0]), tt.args[1:]...)
				dir := f.must(append(args, option, trial)...)
				r := readReport(t, dir, &map[string]any{})
				if r.Status != finished || r.Command == "" || r.Environment.LTFS != "2.4.9.0" || r.Environment.Arch == "" || r.Target == nil || r.Target.Drive != nil {
					t.Errorf("%s: report = %+v", tt.args[0], r)
				}
				for _, name := range append(tt.files, "summary.txt", "ltfs.log") {
					if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
						t.Errorf("%s: %v", tt.args[0], err)
					}
				}
			}
			if f.opened != nil {
				t.Errorf("a command for a directory opened %q", f.opened)
			}
		})
	}
	f := newFakeLab(t)
	dir := f.must("probe", "--dir", filepath.Join(t.TempDir(), "trial"))
	if r := readReport(t, dir, nil); r.Status != finished {
		t.Errorf("probe: %+v", r)
	}
}

func TestProbe(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.blocks = [][]byte{[]byte("VOL1LAB001LLTFS")}
	f.drive.flags = 1 << (64 - 10)
	dir := f.must("probe")
	noSecrets(t, dir)
	var results []probed
	readReport(t, dir, &results)
	if len(results) != 1 {
		t.Fatalf("%d drives, want 1: sg0 is a disk", len(results))
	}
	p := results[0]
	if p.Model != "HP Ultrium 5-SCSI" || p.Generation != "LTO-5" || p.Ready != "ok" || !p.Serial || p.Beginning != "the label of an LTFS volume" {
		t.Errorf("drive = %+v", p)
	}
	if p.Drive.NST != "/dev/nst0" || p.Drive.BSG != "/dev/bsg/1:0:0:0" || p.Drive.Timeout != "900" {
		t.Errorf("device files = %+v", p.Drive)
	}
	if len(p.Alerts) != 1 || !strings.HasPrefix(p.Alerts[0], "10 ") || !slices.Contains(p.LogPages, "34h") || slices.Contains(p.LogPages, "2Eh") {
		t.Errorf("alerts = %q, pages = %q", p.Alerts, p.LogPages)
	}
	if f.drive.flags == 0 {
		t.Error("probe cleared the TapeAlert flags")
	}
	if p.Cartridge == nil || !p.Cartridge.HasBarcode || p.Cartridge.Kind != "data" || len(p.Cartridge.CapacityMiB) != 1 {
		t.Errorf("cartridge = %+v", p.Cartridge)
	}
	if p.Recordings < 10 {
		t.Errorf("%d recordings", p.Recordings)
	}
	if f.drive.written != nil || len(f.blocks) != 1 {
		t.Error("probe wrote something")
	}
	if text := readFile(t, dir, "summary.txt"); !strings.Contains(text, `device_cgroup_rules: ["c 250:3 rmw"]`) {
		t.Errorf("summary.txt has no rule for /dev/bsg:\n%s", text)
	}
	if got := column(t, dir, "log-pages.csv", "page"); !slices.Contains(got, "0Ch") {
		t.Errorf("log pages = %q", got)
	}
	if !strings.Contains(f.out.String(), cartridgeSerial) {
		t.Error("the terminal does not show the serial number for --erase")
	}
}

func TestSgio(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	f.drive.flags = 1 << (64 - 10)
	dir := f.must(append([]string{"sgio", "--rate", "2", "--buffer", "4MB", "--file-size", "1MB", "--phase", "5s"}, erase...)...)
	noSecrets(t, dir)
	var results sgioResults
	readReport(t, dir, &results)

	works := map[string]string{}
	for _, p := range results.Phases {
		works[p.State+" / "+p.Route] = p.works()
		if p.State == stateWriting && p.OpenErr == "" && (p.MBps < 1.5 || p.MBps > 2.5) {
			t.Errorf("phase %d: %g MB/s, want about 2", p.Number, p.MBps)
		}
	}
	for phase, want := range map[string]string{
		stateBefore + " / sg":          "works",
		stateBefore + " / bsg":         "works",
		stateBefore + " / nst":         "cannot be opened: operation not permitted",
		stateIdle + " / attributes":    "works",
		stateIdle + " / sg":            "cannot be opened",
		stateWriting + " / none":       "",
		stateWriting + " / attributes": "works",
		stateWriting + " / sg":         "cannot be opened",
		stateWriting + " / bsg":        "works",
		stateAfter + " / sg":           "works",
	} {
		if got, ok := works[phase]; !ok || !strings.HasPrefix(got, want) || want == "works" && got != want {
			t.Errorf("%s: %q, want %q", phase, got, want)
		}
	}
	if c := results.Clearing; c == nil || !strings.Contains(c.Verdict, "page 2Eh clears them") || len(c.FromPage2E) != 1 {
		t.Errorf("clearing = %+v", c)
	}
	if len(results.Labels) != 5 {
		t.Errorf("labels = %+v", results.Labels)
	}
	for _, l := range results.Labels {
		if !l.OK {
			t.Errorf("label = %+v", l)
		}
	}
	if results.Compared == 0 || results.Damaged != 0 {
		t.Errorf("%d files compared, %d damaged", results.Compared, results.Damaged)
	}
	if got := column(t, dir, "reads.csv", "ok"); !slices.Contains(got, "true") || !slices.Contains(got, "false") {
		t.Errorf("reads.csv has no successes or no failures")
	}
	later := f.must("probe")
	if text := readFile(t, later, "summary.txt"); !strings.Contains(text, "bar code LAB003L5") {
		t.Errorf("probe after sgio:\n%s", text)
	}
	recorded, err := filepath.Glob(filepath.Join(dir, "scsi-phase-*-attributes/*.json"))
	if err != nil || len(recorded) == 0 {
		t.Errorf("no recordings, %v", err)
	}
	for _, path := range recorded {
		if _, err := scsi.ReadExchange(path); err != nil {
			t.Error(err)
		}
	}
}

func TestVerdictAboutClearing(t *testing.T) {
	flag := []string{"10 No Removal"}
	for _, tt := range []struct {
		before, again, after []string
		want                 string
	}{
		{nil, nil, nil, "inconclusive"},
		{flag, nil, nil, "page 12h clears"},
		{flag, flag, nil, "page 2Eh clears"},
		{flag, flag, flag, "so does page 2Eh"},
	} {
		if got := clearingVerdict(tt.before, tt.again, tt.after); !strings.Contains(got, tt.want) {
			t.Errorf("clearingVerdict(%q, %q, %q) = %q", tt.before, tt.again, tt.after, got)
		}
	}
}

func TestComparedSpeed(t *testing.T) {
	phases := []*phase{{Route: routeNone, MBps: 100}, {Route: routeSG, OpenErr: "busy"}, {Route: routeNone, MBps: 120}, {Route: routeBSG, MBps: 55}, {Route: routeNone, MBps: 100}}
	compareSpeeds(phases)
	if phases[3].Compared != 50 || phases[1].Compared != 0 {
		t.Errorf("compared = %g and %g, want 50 and 0", phases[3].Compared, phases[1].Compared)
	}
}

func TestEveryCommandExplainsItself(t *testing.T) {
	f := newFakeLab(t)
	for _, c := range commands() {
		f.out.Reset()
		if _, err := f.do(append(strings.Fields(c.name), "--help")...); err != nil {
			t.Errorf("%s --help: %v", c.name, err)
		}
		text := f.out.String()
		for _, want := range []string{"Insert:", "The tape:", "Time:", "Send back:", "\nFiles: ", "report.json", "Examples:", "Options:", "-report", "lab " + c.name} {
			if !strings.Contains(text, want) {
				t.Errorf("%s --help does not say %q", c.name, want)
			}
		}
		for line := range strings.Lines(c.help) {
			if len(strings.TrimRight(line, "\n")) > 84 {
				t.Errorf("%s --help: the line %q is too long", c.name, line)
			}
		}
	}
	if files, _ := filepath.Glob(f.reports + "/*"); files != nil {
		t.Errorf("--help created %q", files)
	}
	f.out.Reset()
	if _, err := f.do(); err != nil || !strings.Contains(f.out.String(), "powercut verify") {
		t.Errorf("without arguments: %v\n%s", err, f.out)
	}
	if _, err := f.do("format"); err == nil || !strings.Contains(err.Error(), `unknown lab command "format"`) {
		t.Errorf("lab format = %v", err)
	}
	if _, err := f.do("probe", "/dev/sda"); err == nil {
		t.Error("lab probe /dev/sda = nil")
	}
}

// A wrong option is found before anything is created.
func TestWrongOptions(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	for _, args := range [][]string{
		{"sgio", "--phase", "bogus"}, {"sgio", "--routes", "disk"}, {"sgio", "--interval", "0s"},
		{"throughput", "--raw", "--append"}, {"throughput", "--source", "/missing"}, {"throughput", "--file-size", "0"},
		{"powercut", "write", "--during", "lunch"}, {"powercut", "verify", "--read", "some"}, {"powercut", "verify"},
		{"direct", "--files", "-1"}, {"direct", "--most", "0"}, {"direct", "--drive", "/dev/sg0"},
		{"previews"}, {"previews", "--source", "/missing"}, {"previews", "--source", "/", "--sizes", "100"}, {"previews", "--source", "/", "--workers", "0"},
	} {
		if dir, err := f.do(args...); err == nil || dir != "" {
			t.Errorf("lab %q = %v, report %q", args, err, dir)
		}
	}
	if _, err := f.do("roundtrip", "--dir", t.TempDir(), "--drive", "/dev/sg1"); err == nil || !strings.Contains(err.Error(), "only one of") {
		t.Errorf("two targets = %v", err)
	}
	if f.opened != nil {
		t.Errorf("the commands opened %q", f.opened)
	}
}

// Ctrl-C ends a run in order, and the report has what was measured until then.
func TestInterrupted(t *testing.T) {
	for _, command := range [][]string{
		{"throughput", "--rates", "10,10", "--buffers", "4MB", "--case-size", "20MB"},
		{"sgio", "--rate", "2", "--buffer", "4MB", "--file-size", "1MB"},
		{"powercut", "write", "--rate", "5", "--file-size", "1MB"},
	} {
		f := newFakeLab(t)
		f.connect()
		report := filepath.Join(t.TempDir(), "report")
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(3*time.Second, cancel)
			if err := f.run(ctx, slices.Concat(command, erase, []string{"--report", report})); !errors.Is(err, context.Canceled) {
				t.Errorf("%s = %v", command[0], err)
			}
		})
		if r := readReport(t, report, &map[string]any{}); r.Status != interrupted || r.Error == "" {
			t.Errorf("%s: %+v", command[0], r)
		}
		if f.drive.held {
			t.Errorf("%s left the tape mounted", command[0])
		}
		if command[0] == "throughput" {
			var results throughputResults
			readReport(t, report, &results)
			if len(results.Cases) != 2 || results.Cases[0].ToTapeMB == 0 || results.Cases[0].Error != "" || results.Cases[1].Error == "" {
				t.Errorf("cases = %+v", results.Cases)
			}
		}
	}
}

// LTFS says many times a minute that it uses the usual timeout. That is in ltfs.log, and no problem.
func TestTimeoutTableIsNoProblem(t *testing.T) {
	f := newFakeLab(t)
	_, r, err := f.newReport(t.Context(), "test", "", nil, func() string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if err := r.messages.shared.secretsKnown(); err != nil {
		t.Fatal(err)
	}
	log := slog.New(r.messages)
	d, err := ltfs.New(ltfs.Config{Backend: "file", Name: f.content, StateDir: t.TempDir(), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Format(t.Context(), ltfs.FormatOptions{Serial: "T00001", Existing: ltfs.Blank}); err != nil {
		t.Fatal(err)
	}
	log.Warn("another warning", "ltfs_message", "39802W")
	if text := readFile(t, r.dir, "ltfs.log"); !strings.Contains(text, "The timeout table is not configured") {
		t.Errorf("ltfs.log = %q", text)
	}
	if p := r.messages.shared.between(time.Time{}, time.Now().Add(time.Hour)); len(p) != 1 || p[0].ID != "39802W" {
		t.Errorf("problems = %+v, want only the other warning", p)
	}
	if err := r.finish(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
}

// What LTFS says before the serial numbers are known waits for them.
func TestMessagesWaitForTheSerialNumbers(t *testing.T) {
	f := newFakeLab(t)
	for _, learned := range []bool{true, false} {
		_, r, err := f.newReport(t.Context(), "test", "", nil, func() string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		log := slog.New(r.messages)
		log.Error("Drive serial: "+driveSerial, "ltfs_message", "30001E")
		if text := readFile(t, r.dir, "ltfs.log"); text != "" {
			t.Errorf("ltfs.log has %q too early", text)
		}
		if learned {
			r.redact.add(driveSerial)
			if err := r.messages.shared.secretsKnown(); err != nil {
				t.Fatal(err)
			}
			log.Info("again " + driveSerial)
		}
		if err := r.finish(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		text := readFile(t, r.dir, "ltfs.log")
		if strings.Contains(text, driveSerial) || strings.Contains(text, "Drive serial: XXXXXXXXXX") != learned || text == "" {
			t.Errorf("ltfs.log = %q", text)
		}
		if p := r.messages.shared.between(time.Time{}, time.Now().Add(time.Hour)); len(p) != 1 || p[0].ID != "30001E" {
			t.Errorf("problems = %+v", p)
		}
	}
}
