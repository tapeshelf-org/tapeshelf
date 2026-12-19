package lab

import (
	"strings"
	"testing"
	"time"
)

func TestSizes(t *testing.T) {
	for text, want := range map[string]int64{"500MB": 5e8, "2GB": 2e9, "1.5TB": 15e11, "256KiB": 256 << 10, "1MiB": 1 << 20, "4 GiB": 4 << 30, "100B": 100} {
		got, err := parseSize(text)
		if err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v, want %d", text, got, err, want)
		}
		if again, err := parseSize(formatSize(want)); err != nil || again != want {
			t.Errorf("formatSize(%d) = %s, which is %d, %v", want, formatSize(want), again, err)
		}
	}
	for _, text := range []string{"", "5", "GB", "-1GB", "0GB", "1 2GB", "NaNGB", "+InfGB", "9999999TB", "0.1B", "1e3"} {
		if n, err := parseSize(text); err == nil {
			t.Errorf("parseSize(%q) = %d, want an error", text, n)
		}
	}
}

func TestPreparedMatrices(t *testing.T) {
	for _, tt := range []struct {
		name  string
		cases int
		least time.Duration
		most  time.Duration
		gb    int64 // at most
	}{
		{"quick", 6, 25 * time.Minute, 40 * time.Minute, 140},
		{"standard", 23, 2 * time.Hour, 150 * time.Minute, 480},
		{"source", 4, 20 * time.Minute, 25 * time.Minute, 170},
		{"raw", 4, 20 * time.Minute, 30 * time.Minute, 80},
		{"tiny", 2, time.Second, 2 * time.Minute, 1},
	} {
		m, err := chooseMatrix(tt.name, dimensions{}, false, false, false)
		if err != nil {
			t.Fatal(err)
		}
		// The numbers in the help text and in docs/hardware-runs.md.
		if d := m.duration(); len(m) != tt.cases || d < tt.least || d > tt.most || m.bytes() > tt.gb*1e9 {
			t.Errorf("%s: %d cases, %s, %s", tt.name, len(m), d, formatSize(m.bytes()))
		}
		for _, c := range m {
			if c.Bytes%c.File != 0 || c.Bytes < 3*c.Buffer {
				t.Errorf("%s: %+v", tt.name, c)
			}
		}
	}
	for options, want := range map[[3]bool]string{{}: "quick", {true}: "raw", {false, true}: "source", {true, true, true}: "tiny"} {
		got, err := chooseMatrix("", dimensions{}, options[0], options[1], options[2])
		named, _ := chooseMatrix(want, dimensions{}, false, false, false)
		if err != nil || got.plan(false) != named.plan(false) {
			t.Errorf("the default for %v is not %s, %v", options, want, err)
		}
	}
}

// Every case must go on long enough with an empty buffer: that is what it is for.
func TestCasesOutliveTheBuffer(t *testing.T) {
	for _, rate := range []float64{20, 40, 60, 80, 100, 120} {
		for _, buffer := range []int64{1 * gb, 2 * gb, 4 * gb} {
			mb := float64(bytesFor(rate, buffer)) / 1e6
			full := float64(buffer) / 1e6
			drained := full / (driveRate - rate)
			rest := (mb - full) / rate // the source needs this long after the priming
			if left := rest - drained; left < afterEmpty.Seconds()-1 {
				t.Errorf("%g MB/s, %s: %.0f s with an empty buffer", rate, formatSize(buffer), left)
			}
		}
	}
}

func TestOwnMatrix(t *testing.T) {
	m, err := chooseMatrix("", dimensions{rates: "20,unlimited", buffers: "1GB, 2GB", blocks: "256KiB", caseSize: 5e9, fileSize: 2e9, refill: true}, false, false, false)
	if err != nil || len(m) != 4 {
		t.Fatalf("%d cases, %v", len(m), err)
	}
	if c := m[1]; c.Number != 2 || c.Rate != 20 || c.Buffer != 2e9 || c.Block != 256<<10 || c.Bytes != 6e9 || c.File != 2e9 || !c.Refill || m[2].Rate != 0 {
		t.Errorf("case 2 = %+v", c)
	}
	for name, d := range map[string]dimensions{
		"rate":          {rates: "fast"},
		"buffer":        {buffers: "2"},
		"write":         {blocks: "1MiB,"},
		"small buffer":  {buffers: "1MB"},
		"large write":   {blocks: "1GB", buffers: "4GB"},
		"negative rate": {rates: "-5"},
	} {
		if _, err := chooseMatrix("", d, false, false, false); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := chooseMatrix("quick", dimensions{rates: "20"}, false, false, false); err == nil {
		t.Error("--matrix and --rates together: no error")
	}
	if _, err := chooseMatrix("huge", dimensions{}, false, false, false); err == nil {
		t.Error("an unknown matrix: no error")
	}
}

func TestMatrixFitsTheTapeAndTheMemory(t *testing.T) {
	m := matrix{{Number: 1, Buffer: 2e9, Bytes: 40e9, File: 40e9}, {Number: 2, Buffer: 4e9, Bytes: 10e9, File: 10e9}, {Number: 3, Buffer: 1e9, Bytes: 30e9, File: 1e8}}
	fitting, notes := m.fit(60e9, 3e9, false)
	if len(fitting) != 1 || fitting[0].Number != 1 || len(notes) != 2 || !strings.Contains(notes[0], "memory") || !strings.Contains(notes[1], "20GB") {
		t.Errorf("fit = %+v, %q", fitting, notes)
	}
	fitting, notes = m.fit(30e9, 0, true)
	if len(fitting) != 3 || fitting[0].Bytes != 30e9 || fitting[0].File != 30e9 || len(notes) != 1 {
		t.Errorf("raw: fit = %+v, %q", fitting, notes)
	}
	if m[0].Bytes != 40e9 {
		t.Error("fit changed the plan")
	}
}

func TestPlanWritesNothing(t *testing.T) {
	f := newFakeLab(t)
	f.connect()
	if dir := f.must("throughput", "--plan", "--matrix", "standard"); dir != "" || f.opened != nil {
		t.Errorf("--plan created %q and opened %q", dir, f.opened)
	}
	if !strings.Contains(f.out.String(), "Together about 2 h") {
		t.Errorf("the plan has no time:\n%s", f.out)
	}
}
