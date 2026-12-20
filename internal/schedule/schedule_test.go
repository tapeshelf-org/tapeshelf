package schedule

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
	_ "time/tzdata"
)

func TestDue(t *testing.T) {
	four := Daily{Hour: 4}
	for _, tt := range []struct{ name, last, now, want string }{
		{"never", "", "2026-12-18 12:00", "2026-12-18 04:00"},
		{"never, before the first time", "", "2026-12-18 03:00", "2026-12-17 04:00"},
		{"today", "2026-12-18 04:00", "2026-12-18 12:00", "2026-12-19 04:00"},
		{"in the evening, then at night", "2026-12-18 22:00", "2026-12-19 03:59", "2026-12-19 04:00"},
		{"exactly now", "2026-12-18 04:00", "2026-12-19 04:00", "2026-12-19 04:00"},
		{"yesterday, because it was off", "2026-12-17 04:00", "2026-12-18 09:00", "2026-12-18 04:00"},
		{"weeks ago", "2026-11-01 04:00", "2026-12-18 03:00", "2026-12-17 04:00"},
		{"the clock went back a little", "2026-12-18 04:00", "2026-12-18 03:58", "2026-12-18 04:00"},
		{"the clock was years ahead", "2031-01-01 04:00", "2026-12-18 12:00", "2026-12-18 04:00"},
		{"the clock was years behind", "1970-01-01 04:00", "2026-12-18 12:00", "2026-12-18 04:00"},
		{"over the end of a year", "2026-12-31 04:00", "2026-12-31 05:00", "2027-01-01 04:00"},
		// In Warsaw, 02:00 becomes 03:00 on March 29, and 03:00 becomes 02:00 on
		// October 25.
		{"the short night", "2026-03-28 04:00", "2026-03-28 12:00", "2026-03-29 04:00"},
		{"after the short night", "2026-03-29 04:00", "2026-03-29 04:01", "2026-03-30 04:00"},
		{"the long night", "2026-10-24 04:00", "2026-10-25 02:30", "2026-10-25 04:00"},
	} {
		var last time.Time
		if tt.last != "" {
			last = warsaw(t, tt.last)
		}
		if got, want := four.Due(last, warsaw(t, tt.now)), warsaw(t, tt.want); !got.Equal(want) {
			t.Errorf("%s: due at %v, want %v", tt.name, got, want)
		}
	}
}

// A year has one run for each day, also at the times that a day can lack or have
// twice.
func TestOnceADay(t *testing.T) {
	for _, zone := range []string{"Europe/Warsaw", "America/Santiago", "Australia/Lord_Howe", "Antarctica/Troll"} {
		location, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for hour := range 4 {
			d := Daily{Hour: hour, Minute: 30}
			start := time.Date(2026, 1, 1, hour, 30, 0, 0, location)
			last, runs := start, 0
			for now := start; now.Before(start.AddDate(1, 0, 0)); now = now.Add(30 * time.Minute) {
				if d.Due(last, now).After(now) {
					continue
				}
				if gap := now.Sub(last); gap < 22*time.Hour || gap > 26*time.Hour {
					t.Errorf("%s at %d:30: %v after the last run, at %v", zone, hour, gap, now)
				}
				last = now
				runs++
			}
			if runs != 364 {
				t.Errorf("%s at %d:30: %d runs, want 364", zone, hour, runs)
			}
		}
	}
}

func TestMonthly(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		every int
		last  string
		want  string
	}{
		{"one month", 1, "2026-11-12 02:00", "2026-12-12 02:00"},
		{"three months", 3, "2026-09-30 02:00", "2026-12-30 02:00"},
		{"six months", 6, "2026-09-01 02:00", "2027-03-01 02:00"},
		{"by hand in the evening", 3, "2026-12-18 23:59", "2027-03-18 02:00"},
		{"by hand right after midnight", 1, "2026-12-18 00:05", "2027-01-18 02:00"},
		{"to a shorter month", 3, "2026-03-31 02:00", "2026-06-30 02:00"},
		{"to February", 1, "2026-01-31 02:00", "2026-02-28 02:00"},
		{"to February in a leap year", 1, "2028-01-31 02:00", "2028-02-29 02:00"},
		{"from the end of February", 1, "2026-02-28 02:00", "2026-03-28 02:00"},
		{"from February 29", 6, "2028-02-29 02:00", "2028-08-29 02:00"},
		{"six months to February", 6, "2026-08-31 02:00", "2027-02-28 02:00"},
		{"over the end of a year", 3, "2026-11-30 02:00", "2027-02-28 02:00"},
		// 02:00 does not exist on March 29, and comes twice on October 25.
		{"to the short night", 3, "2025-12-29 02:00", "2026-03-29 03:00"},
		{"from the short night", 3, "2026-03-29 03:00", "2026-06-29 02:00"},
		{"to the long night", 1, "2026-09-25 02:00", "2026-10-25 02:00"},
	} {
		got := Monthly{tt.every, Daily{Hour: 2}}.After(warsaw(t, tt.last))
		if want := warsaw(t, tt.want); !got.Equal(want) {
			t.Errorf("%s: %v, want %v", tt.name, got, want)
		}
	}
}

func TestNextMonthly(t *testing.T) {
	t.Parallel()
	every := Monthly{3, Daily{Hour: 2}}
	for _, tt := range []struct{ name, last, now, want string }{
		{"not yet", "2026-09-30 02:00", "2026-12-18 12:00", "2026-12-30 02:00"},
		{"one second before", "2026-09-30 02:00", "2026-12-30 01:59", "2026-12-30 02:00"},
		{"exactly then", "2026-09-30 02:00", "2026-12-30 02:00", "2026-12-31 02:00"},
		{"late since last night", "2026-09-30 02:00", "2026-12-30 09:00", "2026-12-31 02:00"},
		{"late for years", "2022-09-30 02:00", "2026-12-18 00:30", "2026-12-18 02:00"},
	} {
		now := warsaw(t, tt.now)
		// What the database returns can be in another time zone.
		if got, want := every.Next(warsaw(t, tt.last).UTC(), now), warsaw(t, tt.want); !got.Equal(want) {
			t.Errorf("%s: %v, want %v", tt.name, got, want)
		}
	}
}

// Wherever the server is, a year has four times and each one is on the right day.
func TestMonthlyInEveryZone(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"Europe/Warsaw", "America/Santiago", "Australia/Lord_Howe", "Asia/Beirut", "Pacific/Apia"} {
		location, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for hour := range 4 {
			for day := range 366 {
				last := time.Date(2026, 1, 1+day, hour, 0, 0, 0, location)
				got := Monthly{3, Daily{Hour: hour}}.After(last)
				if got.Day() != last.Day() && got.AddDate(0, 0, 1).Day() != 1 || (int(got.Month())-int(last.Month())+12)%12 != 3 {
					t.Errorf("%s: %v follows %v", zone, got, last)
				}
			}
		}
	}
}

func warsaw(t *testing.T, s string) time.Time {
	t.Helper()
	location, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", s, location)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		wake := make(chan struct{}, 1)
		start := time.Now()
		in := func(d time.Duration) func(time.Time) time.Time {
			return func(time.Time) time.Time { return start.Add(d) }
		}
		check := func(what string, due func(time.Time) time.Time, want bool, after time.Duration) {
			t.Helper()
			if got := Wait(ctx, wake, due); got != want || time.Since(start) != after {
				t.Errorf("%s: %v after %v, want %v after %v", what, got, time.Since(start), want, after)
			}
		}
		check("late", in(-time.Hour), true, 0)
		check("in three hours", in(3*time.Hour), true, 3*time.Hour)
		wake <- struct{}{}
		check("woken", in(5*time.Hour), true, 3*time.Hour)

		// The clock is set forward: suddenly it is later than it seemed.
		calls := 0
		check("a change of the clock", func(now time.Time) time.Time {
			if calls++; calls > 2 {
				return now
			}
			return now.Add(8 * time.Hour)
		}, true, 3*time.Hour+2*lookAgain)

		time.AfterFunc(time.Minute, cancel)
		check("stopped", in(24*time.Hour), false, 3*time.Hour+2*lookAgain+time.Minute)
		check("after the end", in(0), false, 3*time.Hour+2*lookAgain+time.Minute)
	})
}
