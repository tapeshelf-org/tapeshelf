package format

import "time"

// Day writes when something was done, as short as a column of a table needs it:
// "Today", "Dec 12", and "Dec 2025" for another year.
func Day(t, now time.Time) string {
	t = t.In(now.Location())
	switch {
	case calendarDays(t, now) == 0:
		return "Today"
	case t.Year() == now.Year():
		return Date(t, now)
	}
	return t.Format("Jan 2006")
}

// Period writes from when to when something is, by years. Only the current year has the
// month, because it is not over: "2021–2025", "2022–Sep 2026", "Jul–Dec 2026".
func Period(from, to, now time.Time) string {
	from, to = from.In(now.Location()), to.In(now.Location())
	end := to.Format("2006")
	if to.Year() == now.Year() {
		end = to.Format("Jan 2006")
	}
	begin := from.Format("2006")
	if from.Year() == to.Year() {
		begin = ""
		if to.Year() == now.Year() && from.Month() != to.Month() {
			begin = from.Format("Jan")
		}
	}
	if begin == "" {
		return end
	}
	return begin + "–" + end
}
