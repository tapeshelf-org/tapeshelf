package printing

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// What an insert says about the contents of a tape.

// Contents is what a tape has. Only one of the lists is filled, as the kind of the
// collection asks.
type Contents struct {
	Items     []catalog.TapeItem
	Months    []catalog.TapeMonth
	Snapshots []catalog.Snapshot // those on the tape, the oldest first
	// With are the numbers of the volumes with files that these snapshots need too, the first one first.
	With []int
}

// contentsOf reads what is on a tape.
func contentsOf(in catalog.Tx, tapes *library.Tx, t library.Tape, kind string) (c Contents, err error) {
	switch kind {
	case "snapshot":
		if c.Snapshots, err = in.SnapshotsOnTape(t.Row); err != nil {
			return c, err
		}
		c.With, err = needed(in, t.Row, c.Snapshots)
	case "photos":
		if c.Months, err = in.MonthsOnTape(t.Row); err != nil || len(c.Months) > 0 {
			return c, err
		}
		// A copy has the same photos as its original, where the catalog counts them.
		if original, err := tapes.Tape(tapes.Original(t)); err == nil {
			c.Months, err = in.MonthsOnTape(original.Row)
			return c, err
		}
	default:
		c.Items, err = in.ItemsOnTape(t.Row)
	}
	return c, err
}

// needed returns the volumes of the tapes, other than the tape itself, that some of its snapshots need.
func needed(in catalog.Tx, tape int64, snapshots []catalog.Snapshot) (volumes []int, err error) {
	chain, err := in.ChainUpTo(tape)
	if err != nil || len(chain) < 2 {
		return nil, err
	}
	needs := map[int64]bool{}
	for _, s := range snapshots {
		all, err := in.SnapshotNeeds(s.ID, tape)
		if err != nil {
			return nil, err
		}
		for _, n := range all {
			needs[n.Tape] = true
		}
	}
	for _, one := range chain[:len(chain)-1] {
		if needs[one.Row] {
			volumes = append(volumes, one.Volume)
		}
	}
	return volumes, nil
}

// Describe adds to a label what an insert says about the contents of its tape, and what a
// case label says about a full one: "168 items · 1.45 TB · 2025–2026". What is on
// a tape stays on it, so the list of a tape that is not full yet is right for the day that
// stands there, but not complete for long. Its years and its sums are not on the spine and
// the front, which have no room to say so.
//
// The sample data of demo mode has its inserts from here too.
func Describe(l *label.Label, t library.Tape, c Contents) {
	l.Contents, l.Inside = "", label.Inside{}
	if t.WrittenAt == nil {
		return
	}
	about := ""
	switch {
	case len(c.Snapshots) > 0:
		about = count(len(c.Snapshots), "snapshot", "snapshots")
		l.Inside.Lists = [][]label.Entry{snapshots(c.Snapshots)}
		l.Inside.Years = years(c.Snapshots[0].TakenAt, c.Snapshots[len(c.Snapshots)-1].TakenAt)
	case len(c.Months) > 0:
		files := int64(0)
		for _, m := range c.Months {
			files += m.Files
		}
		about = count(files, "photo or video", "photos and videos")
		l.Inside.Lists = [][]label.Entry{months(c.Months), yearsOf(c.Months)}
		l.Inside.Years = years(c.Months[0].Month, c.Months[len(c.Months)-1].Month)
	case len(c.Items) > 0:
		about = count(len(c.Items), "item", "items")
		l.Inside.Lists = [][]label.Entry{items(c.Items)}
		l.Inside.Years = years(t.FormattedAt, *t.WrittenAt)
	default:
		return
	}
	about += " · " + size(t.Usage.Used())
	with := ""
	if len(c.With) > 0 {
		with = " Belongs with " + volumes(c.With) + "."
	}
	if t.Full {
		l.Contents = about + " · " + l.Inside.Years
		if l.Inside.State = l.Contents; with != "" {
			l.Inside.State += "." + with
		}
		return
	}
	l.Inside.Years = ""
	l.Inside.State = fmt.Sprintf("On %s: %s.%s More can follow.", day(*t.WrittenAt), about, with)
}

// volumes writes numbers in their order such as "Vol. 1–3 and 5".
func volumes(all []int) string {
	var parts []string
	for from := 0; from < len(all); {
		to := from
		for to+1 < len(all) && all[to+1] == all[to]+1 {
			to++
		}
		part := strconv.Itoa(all[from])
		if to > from {
			part += "–" + strconv.Itoa(all[to])
		}
		parts, from = append(parts, part), to+1
	}
	text := strings.Join(parts, ", ")
	if i := strings.LastIndex(text, ", "); i >= 0 {
		text = text[:i] + " and " + text[i+2:]
	}
	return "Vol. " + text
}

// items are in the order of an index: without regard to case, and 2 before 10.
func items(all []catalog.TapeItem) []label.Entry {
	entries := make([]label.Entry, len(all))
	for i, one := range all {
		entries[i] = label.Entry{Name: one.Name, Note: size(one.Bytes)}
		if one.Edition != "" {
			entries[i].Name += " (" + one.Edition + ")"
		}
	}
	by := collate.New(language.Und, collate.IgnoreCase, collate.Numeric)
	slices.SortFunc(entries, func(a, b label.Entry) int {
		if c := by.CompareString(a.Name, b.Name); c != 0 {
			return c
		}
		// The same tape always gives the same document.
		return slices.Compare([]string{a.Name, a.Note}, []string{b.Name, b.Note})
	})
	return entries
}

func months(all []catalog.TapeMonth) []label.Entry {
	var entries []label.Entry
	for _, m := range all {
		entries = append(entries, label.Entry{Name: m.Month.Format("Jan 2006"), Note: label.Thousands(m.Files)})
	}
	return entries
}

func yearsOf(all []catalog.TapeMonth) []label.Entry {
	var entries []label.Entry
	files := int64(0)
	for i, m := range all {
		files += m.Files
		if i == len(all)-1 || all[i+1].Month.Year() != m.Month.Year() {
			entries = append(entries, label.Entry{Name: strconv.Itoa(m.Month.Year()), Note: label.Thousands(files)})
			files = 0
		}
	}
	return entries
}

func snapshots(all []catalog.Snapshot) []label.Entry {
	var entries []label.Entry
	for _, s := range all {
		one := label.Entry{Name: day(s.TakenAt), Note: size(s.Bytes)}
		if s.Full {
			one.Name += " · full copy"
		}
		entries = append(entries, one)
	}
	return entries
}

func years(from, to time.Time) string {
	first, last := from.Local().Year(), to.Local().Year()
	if first != last {
		return fmt.Sprintf("%d–%d", first, last)
	}
	return strconv.Itoa(last)
}

func day(t time.Time) string { return t.Local().Format("2 Jan 2006") }

func count[N int | int64](n N, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return label.Thousands(n) + " " + many
}

// size writes a size as the pages do: "1.47 TB", "96 GB", "4.2 GB".
func size(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value, unit := float64(n), 0
	for value >= 999.5 && unit < len(units)-1 {
		value, unit = value/1000, unit+1
	}
	places := 0
	switch {
	case unit == 0:
	case units[unit] == "TB" && value < 9.995:
		places = 2
	case units[unit] == "TB" && value < 99.95, value < 9.95:
		places = 1
	}
	return strconv.FormatFloat(value, 'f', places, 64) + " " + units[unit]
}
