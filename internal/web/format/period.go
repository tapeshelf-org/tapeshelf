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

// Moments names each of some times by its day, always with the year, such as for snapshots, which
// are kept for many. Those of the same day also get the time, and as much more as it takes to tell
// them apart: in the night when the clocks go back, 02:30 comes twice. The keys are any numbers.
func Moments(times map[int64]time.Time, now time.Time) map[int64]string {
	labels := map[int64]string{}
	layouts := []string{"Jan 2, 2006", "Jan 2, 2006, 15:04", "Jan 2, 2006, 15:04 MST", "Jan 2, 2006, 15:04:05", "Jan 2, 2006, 15:04:05 MST"}
	for i, layout := range layouts {
		same := map[string][]int64{}
		for id, at := range times {
			if labels[id] == "" {
				text := at.In(now.Location()).Format(layout)
				same[text] = append(same[text], id)
			}
		}
		for text, all := range same {
			if len(all) > 1 && i < len(layouts)-1 {
				continue
			}
			for _, id := range all {
				labels[id] = text
			}
		}
	}
	return labels
}
