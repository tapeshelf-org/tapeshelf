package format

import (
	"testing"
	"time"
)

func TestDayAndPeriod(t *testing.T) {
	zone := time.FixedZone("CET", 60*60)
	now := time.Date(2026, time.December, 18, 21, 24, 0, 0, zone)
	day := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 12, 0, 0, 0, time.UTC)
	}
	for _, tt := range []struct {
		t    time.Time
		want string
	}{
		{now.Add(-time.Minute), "Today"},
		{time.Date(2026, time.December, 17, 23, 30, 0, 0, time.UTC), "Today"}, // already the 18th here
		{day(2026, time.December, 17), "Dec 17"},
		{day(2026, time.January, 14), "Jan 14"},
		{day(2025, time.December, 18), "Dec 2025"},
	} {
		if got := Day(tt.t, now); got != tt.want {
			t.Errorf("Day(%v) = %q, want %q", tt.t, got, tt.want)
		}
	}
	for _, tt := range []struct {
		from, to time.Time
		want     string
	}{
		{day(2021, 3, 1), day(2025, 11, 1), "2021–2025"},
		{day(2022, 3, 1), day(2026, 9, 1), "2022–Sep 2026"},
		{day(2026, 7, 1), day(2026, 12, 1), "Jul–Dec 2026"},
		{day(2026, 7, 1), day(2026, 7, 9), "Jul 2026"},
		{day(2024, 2, 1), day(2024, 7, 9), "2024"},
		{time.Date(2025, time.December, 31, 23, 30, 0, 0, time.UTC), day(2026, 1, 9), "Jan 2026"},
	} {
		if got := Period(tt.from, tt.to, now); got != tt.want {
			t.Errorf("Period(%v, %v) = %q, want %q", tt.from, tt.to, got, tt.want)
		}
	}
}
