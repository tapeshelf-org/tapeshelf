package format

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata" // the test must not depend on the zones of the machine
)

func TestCount(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0", 7: "7", 999: "999", 1000: "1,000", 2046: "2,046",
		48211: "48,211", 412906: "412,906", 1234567: "1,234,567", -999: "-999", -1000: "-1,000",
	} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
	if got := Count(2046); got != "2,046" { // an int
		t.Errorf("Count(2046) = %q, want 2,046", got)
	}
}

func TestCountOf(t *testing.T) {
	for n, want := range map[int]string{0: "0 items", 1: "1 item", 2: "2 items", 2046: "2,046 items"} {
		if got := CountOf(n, "item", "items"); got != want {
			t.Errorf("CountOf(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestBytes(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{1, "1 B"},
		{999, "999 B"},
		{1000, "1.0 KB"},
		{1200, "1.2 KB"},
		{9_949, "9.9 KB"},
		{9_950, "10 KB"},
		{64_000, "64 KB"},
		{999_499, "999 KB"},
		{999_500, "1.0 MB"},
		{160_000_000, "160 MB"},
		{999_499_999, "999 MB"},
		{999_500_000, "1.0 GB"},
		{4_200_000_000, "4.2 GB"},
		{9_949_999_999, "9.9 GB"},
		{9_950_000_000, "10 GB"},
		{74_000_000_000, "74 GB"},
		{999_000_000_000, "999 GB"},
		{999_499_999_999, "999 GB"},
		{999_500_000_000, "1.00 TB"},
		{1_000_000_000_000, "1.00 TB"},
		{1_460_000_000_000, "1.46 TB"},
		{9_994_999_999_999, "9.99 TB"},
		{9_995_000_000_000, "10.0 TB"},
		{11_800_000_000_000, "11.8 TB"},
		{99_949_999_999_999, "99.9 TB"},
		{99_950_000_000_000, "100 TB"},
		{1_234_000_000_000_000, "1,234 TB"},
		{math.MaxInt64, "9,223,372 TB"},
	}
	for _, tt := range tests {
		if got := Bytes(tt.n); got != tt.want {
			t.Errorf("Bytes(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestRate(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B/s", 640_000: "640 KB/s", 4_200_000: "4.2 MB/s", 108_000_000: "108 MB/s",
		999_499_999: "999 MB/s", 999_500_000: "1000 MB/s", 1_850_000_000: "1850 MB/s",
	} {
		if got := Rate(n); got != want {
			t.Errorf("Rate(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestCelsius(t *testing.T) {
	for n, want := range map[int]string{0: "0 °C", 49: "49 °C"} {
		if got := Celsius(n); got != want {
			t.Errorf("Celsius(%d) = %q, want %q", n, got, want)
		}
	}
}

func duration(t *testing.T, s string) time.Duration {
	t.Helper()
	d, err := time.ParseDuration(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDuration(t *testing.T) {
	for d, want := range map[string]string{
		"-5s": "0 s", "0s": "0 s", "400ms": "0 s", "6s": "6 s", "59.4s": "59 s", "59.5s": "1 min",
		"1m29s": "1 min", "1m30s": "2 min", "59m29s": "59 min", "59m30s": "1 h",
		"1h": "1 h", "4h5m": "4 h 05 min", "8h40m": "8 h 40 min", "73h": "73 h",
	} {
		if got := Duration(duration(t, d)); got != want {
			t.Errorf("Duration(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestOrdinal(t *testing.T) {
	for n, want := range map[int]string{
		1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 10: "10th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd", 111: "111th", 1023: "1,023rd",
	} {
		if got := Ordinal(n); got != want {
			t.Errorf("Ordinal(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestAbout(t *testing.T) {
	for d, want := range map[string]string{
		"-5s": "about 10 s", "0s": "about 10 s", "18s": "about 20 s", "54.9s": "about 50 s", "55s": "about 1 min",
		"6m10s": "about 6 min", "9m29s": "about 9 min", "9m30s": "about 10 min", "33m": "about 35 min",
		"57m29s": "about 55 min", "57m30s": "about 1 h", "1h12m": "about 1 h 15 min", "1h30m": "about 1 h 30 min",
		"1h52m29s": "about 1 h 45 min", "1h52m30s": "about 2 h", "2h29m": "about 2 h", "8h45m": "about 9 h", "73h": "about 73 h",
	} {
		if got := About(duration(t, d)); got != want {
			t.Errorf("About(%s) = %q, want %q", d, got, want)
		}
	}
}

// warsaw has summer time from the end of March to the end of October.
func warsaw(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestDate(t *testing.T) {
	now := time.Date(2026, 12, 18, 21, 24, 0, 0, warsaw(t))
	tests := []struct {
		t    time.Time
		want string
	}{
		{now, "Dec 18"},
		{time.Date(2026, 1, 1, 0, 0, 0, 0, now.Location()), "Jan 1"},
		{time.Date(2025, 12, 31, 23, 59, 0, 0, now.Location()), "Dec 31, 2025"},
		{time.Date(2025, 12, 9, 12, 0, 0, 0, now.Location()), "Dec 9, 2025"},
		{time.Date(2027, 1, 9, 12, 0, 0, 0, now.Location()), "Jan 9, 2027"},
		// Midnight and the new year are those of the zone of now.
		{time.Date(2025, 12, 31, 23, 30, 0, 0, time.UTC), "Jan 1"},
		{time.Date(2026, 12, 12, 23, 30, 0, 0, time.UTC), "Dec 13"},
	}
	for _, tt := range tests {
		if got := Date(tt.t, now); got != tt.want {
			t.Errorf("Date(%v) = %q, want %q", tt.t, got, tt.want)
		}
	}
}

func TestRelDate(t *testing.T) {
	loc := warsaw(t)
	winter := time.Date(2026, 12, 18, 21, 24, 0, 0, loc)
	tests := []struct {
		now, t time.Time
		want   string
	}{
		{winter, winter, "just now"},
		{winter, winter.Add(-59 * time.Second), "just now"},
		{winter, winter.Add(-time.Minute), "1 min ago"},
		{winter, winter.Add(-59*time.Minute - 59*time.Second), "59 min ago"},
		{winter, winter.Add(-time.Hour), "today 20:24"},
		{winter, time.Date(2026, 12, 18, 2, 0, 0, 0, loc), "today 02:00"},
		{winter, time.Date(2026, 12, 18, 20, 5, 0, 0, time.UTC), "19 min ago"},
		{winter, time.Date(2026, 12, 17, 23, 30, 0, 0, time.UTC), "today 00:30"},
		{winter, time.Date(2026, 12, 17, 23, 59, 0, 0, loc), "yesterday 23:59"},
		{winter, time.Date(2026, 12, 16, 23, 59, 0, 0, loc), "2 days ago"},
		{winter, time.Date(2026, 11, 7, 8, 0, 0, 0, loc), "41 days ago"},
		{winter, time.Date(2026, 9, 19, 8, 0, 0, 0, loc), "90 days ago"},
		{winter, time.Date(2026, 9, 18, 8, 0, 0, 0, loc), "Sep 18"},
		{winter, time.Date(2025, 12, 9, 8, 0, 0, 0, loc), "Dec 9, 2025"},
		{winter, winter.Add(time.Second), "in 1 min"},
		{winter, winter.Add(15 * time.Minute), "in 15 min"},
		{winter, winter.Add(time.Hour), "today 22:24"},
		{winter, time.Date(2026, 12, 19, 7, 0, 0, 0, loc), "tomorrow 07:00"},
		{winter, time.Date(2026, 12, 30, 0, 0, 0, 0, loc), "in 12 days"},
		{winter, time.Date(2027, 3, 19, 0, 0, 0, 0, loc), "Mar 19, 2027"},
		// A few minutes count more than the midnight between them.
		{time.Date(2026, 12, 18, 0, 2, 0, 0, loc), time.Date(2026, 12, 17, 23, 59, 0, 0, loc), "3 min ago"},
		// The day before had 23 hours.
		{time.Date(2026, 3, 30, 0, 30, 0, 0, loc), time.Date(2026, 3, 28, 23, 30, 0, 0, loc), "2 days ago"},
	}
	for _, tt := range tests {
		if got := RelDate(tt.t, tt.now); got != tt.want {
			t.Errorf("RelDate(%v, %v) = %q, want %q", tt.t, tt.now, got, tt.want)
		}
	}
}

func TestBinaryBytes(t *testing.T) {
	for n, want := range map[int64]string{
		64 << 10: "64 KB", 1 << 20: "1 MB", 1536 << 10: "1536 KB", 16 << 20: "16 MB", 1 << 30: "1 GB", 4 << 30: "4 GB",
		0: "0 B", 1000: "1.0 KB", 1_000_001: "1.0 MB",
	} {
		if got := BinaryBytes(n); got != want {
			t.Errorf("BinaryBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

// The box of a tape says "1.5 TB / 3 TB", and the setup quotes it so (the decision of the
// owner of 2026-12-21).
func TestBoxed(t *testing.T) {
	for n, want := range map[int64]string{
		1_500_000_000_000: "1.5 TB", 3_000_000_000_000: "3 TB", 6_250_000_000_000: "6.25 TB", 2_500_000_000_000: "2.5 TB",
		45_000_000_000_000: "45 TB", 100_000_000_000_000: "100 TB", 1_464_999_999_999: "1.46 TB", 1_000_000_000_000: "1 TB",
		999_000_000_000: "999 GB",
	} {
		if got := Boxed(n); got != want {
			t.Errorf("Boxed(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestRoughly(t *testing.T) {
	for n, want := range map[int64]string{
		117_400_000_000: "120 GB", 1_535_000_000_000: "1.5 TB", 2_953_000_000_000: "3 TB", 996_000_000_000: "1 TB", 994_000_000_000: "990 GB",
		45_300_000_000: "45 GB", 8_440_000_000: "8.4 GB", 17_600_000_000_000: "18 TB", 0: "0 B", 99: "99 B",
	} {
		if got := Roughly(n); got != want {
			t.Errorf("Roughly(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestBytesOf(t *testing.T) {
	for want, n := range map[string][2]int64{
		"60 of 96 GB":       {60e9, 96e9},
		"0 of 96 GB":        {0, 96e9},
		"900 MB of 1.20 TB": {900e6, 1200e9},
		"3.0 of 3.0 KB":     {3000, 3000},
	} {
		if got := BytesOf(n[0], n[1]); got != want {
			t.Errorf("BytesOf(%d, %d) = %q, want %q", n[0], n[1], got, want)
		}
	}
}

func TestPercent(t *testing.T) {
	for _, tt := range []struct {
		done, total int64
		want        int
	}{{60e9, 96e9, 62}, {29, 100, 29}, {999, 1000, 99}, {7, 7, 100}, {0, 7, 0}, {5, 0, 0}, {-1, 7, 0}, {8, 7, 100}, {40e15, 80e15, 50}} {
		if got := Percent(tt.done, tt.total); got != tt.want {
			t.Errorf("Percent(%d, %d) = %d, want %d", tt.done, tt.total, got, tt.want)
		}
	}
}

func TestGeneration(t *testing.T) {
	if got := Generation(5); got != "LTO-5" {
		t.Errorf("Generation(5) = %q", got)
	}
}

func TestAboutAt(t *testing.T) {
	now := time.Date(2026, 12, 18, 21, 24, 40, 0, time.FixedZone("CET", 60*60))
	for in, want := range map[time.Duration]string{
		0: "about 21:25", 7*time.Minute + 10*time.Second: "about 21:32", 59 * time.Minute: "about 22:24",
		61 * time.Minute: "about 22:25", 64 * time.Minute: "about 22:30", 5 * time.Hour: "about Dec 19, 02:25",
	} {
		if got := AboutAt(now.Add(in), now); got != want {
			t.Errorf("in %v: %q, want %q", in, got, want)
		}
	}
}

func TestDateTime(t *testing.T) {
	zone := time.FixedZone("CET", 60*60)
	now := time.Date(2026, 12, 18, 21, 24, 0, 0, zone)
	for want, at := range map[string]time.Time{
		"Dec 18, 21:05":      now.Add(-19 * time.Minute),
		"Dec 30, 02:00":      time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC),
		"Dec 9, 2025, 08:03": time.Date(2025, 12, 9, 8, 3, 0, 0, zone),
	} {
		if got := DateTime(at, now); got != want {
			t.Errorf("DateTime(%v) = %q, want %q", at, got, want)
		}
	}
	for want, at := range map[string]time.Time{
		"at 21:54":         time.Date(2026, 12, 18, 20, 54, 0, 0, time.UTC),
		"on Dec 19, 00:10": time.Date(2026, 12, 18, 23, 10, 0, 0, time.UTC),
	} {
		if got := At(at, now); got != want {
			t.Errorf("At(%v) = %q, want %q", at, got, want)
		}
	}
}
