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
