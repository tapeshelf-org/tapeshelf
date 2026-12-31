// Package format turns numbers, sizes and times into the text that the user
// sees. View models call it; templates get the finished strings.
//
// The functions are pure. One that depends on the current time takes it as the
// argument now, and shows every time in the zone of now. So a handler decides on
// the clock and the zone in one place, and a test passes a fixed time.
package format

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Dots puts a dot between texts, and leaves out the empty ones: "T001 · at Home".
func Dots(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

// Count writes a whole number with separators: "2,046".
func Count[N int | int64](n N) string {
	digits := strconv.FormatInt(int64(n), 10)
	sign := ""
	if digits[0] == '-' {
		sign, digits = "-", digits[1:]
	}
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return sign + digits
}

// CountOf writes a number with its noun: "1 tape", "2,046 items".
func CountOf[N int | int64](n N, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return Count(n) + " " + many
}

const (
	kB = 1000
	mB = 1000 * kB
	gB = 1000 * mB
	tB = 1000 * gB
)

// Ordinal writes the place in a row: "1st", "2nd", "13th", "1,021st".
func Ordinal(n int) string {
	ending := "th"
	if tens := n / 10 % 10; tens != 1 {
		switch n % 10 {
		case 1:
			ending = "st"
		case 2:
			ending = "nd"
		case 3:
			ending = "rd"
		}
	}
	return Count(n) + ending
}

// Bytes writes a size, which must not be negative, in decimal units like the
// capacity on a tape. Terabytes have three digits, because tapes are compared by
// them: "1.46 TB", "11.8 TB". Smaller sizes have fewer: "74 GB", "4.2 GB".
func Bytes(n int64) string {
	// A size that rounds up to 1000 of a unit is 1 of the next one.
	switch {
	case n < kB:
		return strconv.FormatInt(n, 10) + " B"
	case n < mB-kB/2:
		return twoDigits(n, kB) + " KB"
	case n < gB-mB/2:
		return twoDigits(n, mB) + " MB"
	case n < tB-gB/2:
		return twoDigits(n, gB) + " GB"
	case n < 10*tB-tB/200:
		return decimal(n, tB, 2) + " TB"
	case n < 100*tB-tB/20:
		return decimal(n, tB, 1) + " TB"
	default:
		return Count(round(n, tB)) + " TB"
	}
}

// Boxed writes a capacity as makers print it on the box of a tape, so that the user finds the
// same words there: "1.5 TB", "3 TB", "6.25 TB". Only whole hundredths of a terabyte are
// written; a smaller size looks as with Bytes.
func Boxed(n int64) string {
	if n < tB {
		return Bytes(n)
	}
	hundredths := round(n, tB/100)
	return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(float64(hundredths)/100, 'f', 2, 64), "0"), ".") + " TB"
}

// Roughly writes a size that is only a guess with two digits: "120 GB", "1.5 TB", "3 TB".
func Roughly(n int64) string {
	unit := int64(1)
	for round(n, unit) >= 100 {
		unit *= 10
	}
	return Boxed(round(n, unit) * unit)
}

// BinaryBytes writes a size that is set in units of 1024, such as the size of a pack, as
// the user knows it: "64 KB", "1 MB", "4 GB". Any other size looks as with Bytes.
func BinaryBytes(n int64) string {
	for i, unit := range []string{"GB", "MB", "KB"} {
		if size := int64(1) << (30 - 10*i); n > 0 && n%size == 0 {
			return strconv.FormatInt(n/size, 10) + " " + unit
		}
	}
	return Bytes(n)
}

// BytesOf writes how much of a size is done, with the unit once if it is the same:
// "60 of 96 GB", "900 MB of 1.20 TB".
func BytesOf(done, total int64) string {
	a, b := Bytes(done), Bytes(total)
	number, unit, _ := strings.Cut(a, " ")
	if _, other, _ := strings.Cut(b, " "); unit == other || done == 0 {
		a = number
	}
	return a + " of " + b
}

// Percent returns how much of total is done, from 0 to 100. It rounds down, so that
// 100 means that everything is done. Without a total it is 0.
func Percent(done, total int64) int {
	if total <= 0 {
		return 0
	}
	return int(100 * max(0, min(done, total)) / total)
}

// Share writes which part of a whole something is, exactly enough for a drawing: "12.34%".
func Share(part, whole int64) string {
	if whole <= 0 {
		return "0%"
	}
	return strconv.FormatFloat(100*float64(part)/float64(whole), 'f', 2, 64) + "%"
}

// Rate writes a speed in bytes per second. It stays in megabytes, the unit of
// tape drives: "108 MB/s", "1850 MB/s".
func Rate(bytesPerSecond int64) string {
	if bytesPerSecond >= gB-mB/2 {
		return strconv.FormatInt(round(bytesPerSecond, mB), 10) + " MB/s"
	}
	return Bytes(bytesPerSecond) + "/s"
}

// Celsius writes a temperature: "49 °C".
func Celsius(degrees int) string { return strconv.Itoa(degrees) + " °C" }

// twoDigits writes n in unit with one decimal below 10 and none above.
func twoDigits(n, unit int64) string {
	if n < 10*unit-unit/20 {
		return decimal(n, unit, 1)
	}
	return strconv.FormatInt(round(n, unit), 10)
}

func decimal(n, unit int64, places int) string {
	return strconv.FormatFloat(float64(n)/float64(unit), 'f', places, 64)
}

// round divides and rounds half up. It does not overflow for any n.
func round(n, unit int64) int64 {
	q, rest := n/unit, n%unit
	if rest >= unit-rest {
		q++
	}
	return q
}

// Generation writes the generation of a tape or a drive as it is printed on a
// cartridge: "LTO-5".
func Generation[N ~int](n N) string {
	if n <= 0 {
		return "unknown generation"
	}
	return "LTO-" + strconv.Itoa(int(n))
}

// Duration writes a measured time: "20 s", "6 min", "4 h 05 min", "3 h". A
// negative one counts as zero.
func Duration(d time.Duration) string {
	d = max(d, 0)
	if d < time.Minute-time.Second/2 {
		return strconv.FormatInt(int64(d.Round(time.Second)/time.Second), 10) + " s"
	}
	minutes := int64(d.Round(time.Minute) / time.Minute)
	h, min := minutes/60, minutes%60
	switch {
	case h == 0:
		return strconv.FormatInt(min, 10) + " min"
	case min == 0:
		return strconv.FormatInt(h, 10) + " h"
	case min < 10:
		return strconv.FormatInt(h, 10) + " h 0" + strconv.FormatInt(min, 10) + " min"
	default:
		return strconv.FormatInt(h, 10) + " h " + strconv.FormatInt(min, 10) + " min"
	}
}

// About writes an estimate, no more exact than an estimate can be: "about 20 s",
// "about 35 min", "about 1 h 15 min", "about 9 h".
func About(d time.Duration) string {
	step := 10 * time.Second
	// Each limit is where rounding with the smaller step reaches the next unit.
	switch {
	case d >= 2*time.Hour-15*time.Minute/2:
		step = time.Hour
	case d >= time.Hour-5*time.Minute/2:
		step = 15 * time.Minute
	case d >= 10*time.Minute-time.Minute/2:
		step = 5 * time.Minute
	case d >= time.Minute-5*time.Second:
		step = time.Minute
	}
	return "about " + Duration(max(d.Round(step), step))
}

// Date writes a day, with the year only when it is not the current one:
// "Dec 12", "Dec 9, 2025".
func Date(t, now time.Time) string {
	t = t.In(now.Location())
	if t.Year() == now.Year() {
		return t.Format("Jan 2")
	}
	return t.Format("Jan 2, 2006")
}

// DateTime writes a moment in a form that stays right however long it is on the page:
// "Dec 18, 21:05", "Dec 9, 2025, 21:05".
func DateTime(t, now time.Time) string {
	return Date(t, now) + t.In(now.Location()).Format(", 15:04")
}

// Clock writes the time of something that has just happened: "21:02".
func Clock(now time.Time) string { return now.Format("15:04") }

// At is DateTime in the middle of a sentence, without the day if that is today: "at 21:54",
// "on Dec 19, 02:10".
func At(t, now time.Time) string {
	if t = t.In(now.Location()); calendarDays(now, t) == 0 {
		return t.Format("at 15:04")
	}
	return "on " + DateTime(t, now)
}

// AboutAt writes when something is going to happen, no more exact than an estimate can be: "about 21:54",
// "about Dec 19, 02:10". What is more than an hour away is told in steps of five minutes, so that the
// text does not change all the time.
func AboutAt(t, now time.Time) string {
	if t = t.In(now.Location()); t.Sub(now) > time.Hour {
		t = t.Round(5 * time.Minute)
	} else {
		t = t.Round(time.Minute)
	}
	if calendarDays(now, t) == 0 {
		return t.Format("about 15:04")
	}
	return "about " + DateTime(t, now)
}

// relDays is how far RelDate counts days before it falls back to the date.
const relDays = 90

// RelDate writes a time as seen from now: "3 min ago", "today 21:05",
// "yesterday 02:00", "41 days ago", "in 12 days", and a date when it is far
// away.
func RelDate(t, now time.Time) string {
	t = t.In(now.Location())
	minutes := int64(t.Sub(now).Abs() / time.Minute)
	past := !t.After(now)
	switch {
	case past && minutes == 0:
		return "just now"
	case past && minutes < 60:
		return strconv.FormatInt(minutes, 10) + " min ago"
	case minutes < 60:
		return "in " + strconv.FormatInt(max(minutes, 1), 10) + " min"
	}
	switch days := calendarDays(now, t); {
	case days == 0:
		return t.Format("today 15:04")
	case days == -1:
		return t.Format("yesterday 15:04")
	case days == 1:
		return t.Format("tomorrow 15:04")
	case -relDays <= days && days < 0:
		return strconv.Itoa(-days) + " days ago"
	case 0 < days && days <= relDays:
		return "in " + strconv.Itoa(days) + " days"
	}
	return Date(t, now)
}

// calendarDays counts the midnights between two times in the same zone. It
// ignores that a day can have 23 or 25 hours.
func calendarDays(from, to time.Time) int {
	midnight := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(midnight(to).Sub(midnight(from)) / (24 * time.Hour))
}
