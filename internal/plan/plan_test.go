package plan

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const gb = 1_000_000_000

// games are items with sizes in GB, the oldest first. A negative one is a single file.
func games(sizes ...int64) []Item {
	var items []Item
	for i, size := range sizes {
		items = append(items, Item{ID: int64(i + 1), Bytes: max(size, -size) * gb, Files: 1, Entries: 1, Single: size < 0})
	}
	return items
}

// show writes a plan in one line for each volume: "V2 new 3 1 4 (80 GB) starts enough".
func show(p Plan) string {
	var lines []string
	for _, v := range p.Volumes {
		line := fmt.Sprintf("V%d", v.Number)
		if v.New {
			line += " new"
		}
		if v.Part != nil {
			line += fmt.Sprintf(" part of %d", v.Part.Item)
			if v.Part.Last {
				line += " end"
			}
		}
		for _, id := range v.Items {
			line += fmt.Sprintf(" %d", id)
		}
		line += fmt.Sprintf(" | %d GB", v.Bytes/gb)
		if v.Closes {
			line += " closes"
		}
		lines = append(lines, line+" "+v.Decision.String())
	}
	for _, t := range p.TooLarge {
		lines = append(lines, fmt.Sprintf("too large: %d", t.Item))
	}
	for _, id := range p.Homeless {
		lines = append(lines, fmt.Sprintf("homeless: %d", id))
	}
	return strings.Join(append(lines, "job "+p.Decision.String()), "\n")
}

func (d Decision) String() string {
	if d.Missing > 0 {
		return fmt.Sprintf("%s, %d GB more", d.Reason, d.Missing/gb)
	}
	if d.Starts == (d.Reason == NoDrive || d.Reason == Nothing || d.Reason == TooLittle) {
		return fmt.Sprintf("%s, but starts is %t", d.Reason, d.Starts)
	}
	return string(d.Reason)
}

// A tape has 1000 GB here, of which 994 are for files.
func TestRules(t *testing.T) {
	t.Parallel()
	rules := Rules{StartAt: 200 * gb, KeepOpenAbove: 50 * gb, FillGaps: true}
	noGaps := rules
	noGaps.FillGaps = false
	open := func(number int, free int64) Open {
		return Open{Number: number, Capacity: 1000 * gb, Free: free * gb}
	}
	for _, test := range []struct {
		name string
		in   Input
		want string
	}{
		{"nothing waits", Input{Rules: rules, Open: []Open{open(1, 300)}}, `
V1 | 0 GB nothing
job nothing`},
		{"everything fits the open volume", Input{Rules: rules, Open: []Open{open(1, 600)}, Items: games(100, 200)}, `
V1 1 2 | 300 GB enough
job enough`},
		{"too little for an open volume", Input{Rules: rules, Open: []Open{open(1, 600)}, Items: games(100, 63)}, `
V1 1 2 | 163 GB too_little, 37 GB more
job too_little, 37 GB more`},
		{"too little for a new volume", Input{Rules: rules, Taken: []int{1, 2}, Items: games(74)}, `
V3 new 1 | 74 GB too_little, 126 GB more
job too_little, 126 GB more`},
		{"exactly the threshold", Input{Rules: rules, Items: games(150, 50)}, `
V1 new 1 2 | 200 GB enough
job enough`},
		{"started by hand", Input{Rules: rules, Force: true, Items: games(74)}, `
V1 new 1 | 74 GB forced
job forced`},
		{"any amount", Input{Rules: Rules{FillGaps: true}, Items: []Item{{ID: 1, Files: 1, Entries: 1}}}, `
V1 new 1 | 0 GB enough
job enough`},
		{"an empty file waits with the others", Input{Rules: rules, Items: append(games(199), Item{ID: 2, Files: 1, Entries: 1})}, `
V1 new 1 2 | 199 GB too_little, 1 GB more
job too_little, 1 GB more`},
		// The job begins, because enough waits. But the open volume takes most of it, and what
		// is left is too little for another tape.
		{"a new volume is judged by what is left", Input{Rules: rules, Open: []Open{open(1, 170)}, Taken: []int{1}, Items: games(150, 60)}, `
V1 1 | 150 GB closes enough
V2 new 2 | 60 GB too_little, 140 GB more
job enough`},
		{"gaps are filled with the next items that fit", Input{Rules: rules, Open: []Open{open(1, 400)}, Taken: []int{1}, Items: games(300, 500, 20, 90, 10)}, `
V1 1 3 5 | 330 GB enough
V2 new 2 4 | 590 GB enough
job enough`},
		{"gaps are not filled", Input{Rules: noGaps, Open: []Open{open(1, 400)}, Taken: []int{1}, Items: games(300, 500, 20, 90, 10)}, `
V1 1 | 300 GB closes enough
V2 new 2 3 4 5 | 620 GB enough
job enough`},
		{"without a successor, a volume with a gap stays open", Input{Rules: noGaps, Open: []Open{open(1, 120)}, Taken: []int{1}, Items: games(150, 10)}, `
V1 | 0 GB too_little, 40 GB more
V2 new 1 2 | 160 GB too_little, 40 GB more
job too_little, 40 GB more`},
		{"without gap filling, only the newest volume goes on", Input{Rules: noGaps, Open: []Open{open(4, 300), open(2, 900)}, Taken: []int{1, 2, 3, 4}, Items: games(210)}, `
V2 | 0 GB closes enough
V4 1 | 210 GB enough
job enough`},
		{"the oldest open volume is filled first", Input{Rules: rules, Open: []Open{open(4, 300), open(2, 200)}, Taken: []int{1, 2, 3, 4}, Items: games(90, 250)}, `
V2 1 | 90 GB enough
V4 2 | 250 GB closes enough
job enough`},
		{"nothing fits", Input{Rules: rules, Open: []Open{open(1, 60)}, Taken: []int{1}, Items: games(300, 300)}, `
V1 | 0 GB enough
V2 new 1 2 | 600 GB enough
job enough`},
		{"an empty volume is not closed, however small", Input{Rules: rules, Open: []Open{{Number: 1, Capacity: 50 * gb, Free: 50 * gb, Empty: true}}, Taken: []int{1}, Items: games(20)}, `
V1 1 | 20 GB closes too_little, 180 GB more
job too_little, 180 GB more`},
		{"a volume without enough space is closed", Input{Rules: rules, Open: []Open{open(1, 50)}, Taken: []int{1}, Items: games(1)}, `
V1 | 0 GB closes too_little, 199 GB more
V2 new 1 | 1 GB too_little, 199 GB more
job too_little, 199 GB more`},
		{"somebody has chosen to begin the next volume", Input{Rules: rules, Open: []Open{{Number: 1, Capacity: 1000 * gb, Free: 600 * gb, Leaving: true}}, Taken: []int{1}, Items: games(210)}, `
V1 | 0 GB closes enough
V2 new 1 | 210 GB enough
job enough`},
		{"only what was begun there is completed", Input{
			Rules: rules, Open: []Open{{Number: 1, Capacity: 1000 * gb, Free: 600 * gb, Leaving: true}}, Taken: []int{1}, Items: games(250, 210), Begun: map[int64]Begun{1: {Volume: 1, Left: &games(10)[0]}},
		}, `
V1 1 | 250 GB enough
V2 new 2 | 210 GB enough
job enough`},
		{"an addition goes to the tape of its item", Input{
			Rules: rules, Open: []Open{open(1, 100), open(2, 400)}, Taken: []int{1, 2}, Items: games(80, 30, 350), Begun: map[int64]Begun{2: {Volume: 2}, 3: {Volume: 2}},
		}, `
V1 1 | 80 GB closes enough
V2 2 3 | 380 GB closes enough
job enough`},
		{"an addition without room goes to the next tape as a whole", Input{
			Rules: rules, Open: []Open{open(1, 100)}, Taken: []int{1}, Items: games(250, 20), Begun: map[int64]Begun{1: {Volume: 1}},
		}, `
V1 2 | 20 GB enough
V2 new 1 | 250 GB enough
job enough`},
		{"what a cancelled job has written takes no room again", Input{
			Rules: rules, Open: []Open{open(1, 100)}, Taken: []int{1}, Items: games(250, 20, 300), Begun: map[int64]Begun{1: {Volume: 1, Left: &games(30)[0]}},
		}, `
V1 1 2 | 270 GB closes enough
V2 new 3 | 300 GB enough
job enough`},
		{"it is completed there, although the volume would be closed for anything else", Input{
			Rules: rules, Open: []Open{open(1, 40)}, Taken: []int{1}, Items: games(250, 20), Begun: map[int64]Begun{1: {Volume: 1, Left: &games(10)[0]}},
		}, `
V1 1 | 250 GB closes enough
V2 new 2 | 20 GB too_little, 180 GB more
job enough`},
		{"what is left of it has no room", Input{
			Rules: rules, Open: []Open{open(1, 100)}, Taken: []int{1}, Items: games(250, 20), Begun: map[int64]Begun{1: {Volume: 1, Left: &games(110)[0]}},
		}, `
V1 2 | 20 GB enough
V2 new 1 | 250 GB enough
job enough`},
		{"a full tape has all of an item, which nobody has read back", Input{
			Rules: noGaps, Open: []Open{open(1, 0), open(2, 400)}, Taken: []int{1, 2}, Items: games(250, 20), Begun: map[int64]Begun{1: {Volume: 1, Left: &Item{}}},
		}, `
V1 1 | 250 GB closes enough
V2 2 | 20 GB enough
job enough`},
		{"and the item is too large for another one", Input{
			Rules: rules, Force: true, Open: []Open{{Number: 1, Capacity: 2500 * gb}}, Taken: []int{1}, Items: games(1200), Begun: map[int64]Begun{1: {Volume: 1, Left: &Item{}}},
		}, `
V1 1 | 1200 GB closes enough
job enough`},
		{"a folder that is larger than a tape does not hold up the others", Input{
			Rules: rules, Open: []Open{open(1, 900)}, Taken: []int{1}, Items: games(1200, 300),
		}, `
V1 2 | 300 GB enough
too large: 1
job enough`},
		{"also without gap filling, and it does not count as waiting", Input{
			Rules: noGaps, Open: []Open{open(1, 900)}, Taken: []int{1}, Items: games(1200, 30),
		}, `
V1 2 | 30 GB too_little, 170 GB more
too large: 1
job too_little, 170 GB more`},
		{"only a folder that is too large", Input{Rules: rules, Force: true, Items: games(1200)}, `
too large: 1
job nothing`},
		{"a folder that fits a larger tape", Input{
			Rules: rules, Open: []Open{{Number: 1, Capacity: 6000 * gb, Free: 3000 * gb}}, Taken: []int{1}, Items: games(1200, 2500),
		}, `
V1 1 | 1200 GB enough
too large: 2
job enough`},
		{"a large file begins on a new tape, and others follow its last part", Input{
			Rules: rules, Open: []Open{open(1, 500)}, Taken: []int{1}, Items: games(-2200, 400, 300, 600),
		}, `
V1 2 | 400 GB enough
V2 new part of 1 | 994 GB closes enough
V3 new part of 1 | 994 GB closes enough
V4 new part of 1 end 3 | 510 GB enough
V5 new 4 | 600 GB enough
job enough`},
		{"a large file waits for its turn", Input{Rules: noGaps, Items: games(400, -1500, 300)}, `
V1 new 1 | 400 GB closes enough
V2 new part of 2 | 994 GB closes enough
V3 new part of 2 end 3 | 805 GB enough
job enough`},
		{"a large file ends although little is left of it", Input{Rules: rules, Items: games(-1000)}, `
V1 new part of 1 | 994 GB closes enough
V2 new part of 1 end | 5 GB continues
job enough`},
		{"a large file waits as a whole", Input{Rules: Rules{StartAt: 5000 * gb}, Items: games(-1500)}, `
V1 new part of 1 | 994 GB closes too_little, 3500 GB more
V2 new part of 1 end | 505 GB too_little, 4494 GB more
job too_little, 3500 GB more`},
		{"a large file goes on, on its open volume and before everything else", Input{
			Rules: rules, Open: []Open{open(1, 300)}, Taken: []int{1}, Items: games(20, -2500, 10), Begun: map[int64]Begun{2: {Volume: 1, From: 1000 * gb}},
		}, `
V1 part of 2 | 294 GB closes enough
V2 new part of 2 | 994 GB closes enough
V3 new part of 2 end 1 3 | 240 GB enough
job enough`},
		{"a large file does not go on, on a volume that closes", Input{
			Rules: rules, Open: []Open{open(1, 50)}, Taken: []int{1}, Items: games(-1500), Begun: map[int64]Begun{1: {Volume: 1, From: 1000 * gb}},
		}, `
V1 | 0 GB closes enough
V2 new part of 1 end | 500 GB enough
job enough`},
		{"the last part does not wait for the threshold", Input{
			Rules: rules, Taken: []int{1}, Items: games(20, -1000), Begun: map[int64]Begun{2: {Volume: 1, From: 990 * gb}},
		}, `
V2 new part of 2 end 1 | 30 GB continues
job continues`},
		{"what nobody has read back of a large file does not wait, although the tape is full", Input{
			Rules: rules, Open: []Open{open(1, 5)}, Taken: []int{1}, Items: games(-1500, 20), Begun: map[int64]Begun{1: {Volume: 1, From: 990 * gb, Unread: true}},
		}, `
V1 part of 1 | 0 GB closes enough
V2 new part of 1 end 2 | 530 GB enough
job enough`},
		{"and goes on there if there is room, before an older item of which the tape has something", Input{
			Rules: rules, Open: []Open{open(1, 400)}, Taken: []int{1}, Items: games(250, -1500), Begun: map[int64]Begun{1: {Volume: 1}, 2: {Volume: 1, From: 500 * gb, Unread: true}},
		}, `
V1 part of 2 | 394 GB closes enough
V2 new part of 2 end 1 | 855 GB enough
job enough`},
		{"a large file begins on a tape that was only formatted", Input{
			Rules: rules, Open: []Open{open(1, 500), {Number: 2, Capacity: 900 * gb, Free: 900 * gb, Empty: true}}, Taken: []int{1, 2}, Items: games(-1500, 600, 100),
		}, `
V1 3 | 100 GB enough
V2 part of 1 | 895 GB closes enough
V3 new part of 1 end | 604 GB enough
V4 new 2 | 600 GB enough
job enough`},
		{"a large file on a tape that was only formatted waits as a whole too", Input{
			Rules: Rules{StartAt: 2000 * gb}, Open: []Open{{Number: 1, Capacity: 900 * gb, Free: 900 * gb, Empty: true}}, Taken: []int{1}, Items: games(-1500),
		}, `
V1 part of 1 | 895 GB closes too_little, 500 GB more
V2 new part of 1 end | 604 GB too_little, 1395 GB more
job too_little, 500 GB more`},
		{"and goes on there", Input{
			Rules: rules, Open: []Open{{Number: 2, Capacity: 900 * gb, Free: 900 * gb, Empty: true}}, Taken: []int{1, 2}, Items: games(100, -1500), Begun: map[int64]Begun{2: {From: 994 * gb}},
		}, `
V2 part of 2 end 1 | 606 GB enough
job enough`},
		{"a folder is never split, also not on a smaller tape that was only formatted", Input{
			Rules: rules, Open: []Open{{Number: 1, Capacity: 500 * gb, Free: 500 * gb, Empty: true}}, Taken: []int{1}, Items: games(600, 100),
		}, `
V1 2 | 100 GB enough
V2 new 1 | 600 GB enough
job enough`},
		{"a large file that was changed begins again", Input{
			Rules: rules, Open: []Open{open(1, 60)}, Taken: []int{1}, Items: games(-300), Begun: map[int64]Begun{1: {Volume: 1, From: 990 * gb}},
		}, `
V1 | 0 GB enough
V2 new 1 | 300 GB enough
job enough`},
		{"a folder never goes on in the middle", Input{Rules: rules, Taken: []int{1}, Items: games(300), Begun: map[int64]Begun{1: {Volume: 1, From: 100 * gb}}}, `
V2 new 1 | 300 GB enough
job enough`},
		{"a gap in the numbers is used first", Input{Rules: rules, Taken: []int{3, 1}, Items: games(900, 900, 900)}, `
V2 new 1 | 900 GB enough
V4 new 2 | 900 GB enough
V5 new 3 | 900 GB enough
job enough`},
		{"a threshold above a tape counts for each volume", Input{Rules: Rules{StartAt: 1500 * gb}, Items: games(900, 900)}, `
V1 new 1 | 900 GB enough
V2 new 2 | 900 GB too_little, 600 GB more
job enough`},
		{"no drive writes a new tape", Input{Rules: rules, Capacity: -1, Open: []Open{open(1, 300)}, Taken: []int{1}, Items: games(200, 200)}, `
V1 1 | 200 GB enough
homeless: 2
job enough`},
		{"and the open volume has no room", Input{Rules: rules, Capacity: -1, Open: []Open{open(1, 100)}, Taken: []int{1}, Items: games(200)}, `
V1 | 0 GB no_drive
homeless: 1
job no_drive`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if test.in.Capacity == 0 {
				test.in.Capacity = 1000 * gb
			}
			test.in.Capacity = max(test.in.Capacity, 0)
			p := Make(test.in)
			if got := show(p); got != strings.TrimPrefix(test.want, "\n") {
				t.Errorf("got\n%s\nwant%s", got, test.want)
			}
			check(t, test.in, p)
		})
	}
}

// What fits exactly, fits, and one byte more does not.
func TestExactFit(t *testing.T) {
	t.Parallel()
	in := Input{Capacity: Capacity(5), Rules: Rules{KeepOpenAbove: 50 * gb}, CatalogFiles: 500_000, SummaryBytes: 30e6, SummaryPictures: 700e6}
	s := (&planner{Input: in}).newSpace(1)
	in.Items = []Item{{ID: 1, Bytes: s.room - 3*s.perFile - 2*s.perEntry - 7, Extra: 7, Files: 3, Entries: 2}}
	p := Make(in)
	if len(p.TooLarge) > 0 || p.Volumes[0].Free != endReserve(in.Capacity) || !p.Volumes[0].Closes {
		t.Errorf("an item that fits exactly: %+v", p)
	}
	in.Items[0].Extra++
	if p := Make(in); len(p.TooLarge) != 1 || p.TooLarge[0].Size != p.TooLarge[0].Room+1 {
		t.Errorf("an item that is one byte too large: %+v", p)
	}

	half := Item{Bytes: s.room/2 - s.perFile - s.perEntry, Files: 1, Entries: 1}
	in.Items = []Item{half, half}
	in.Items[1].ID, in.Items[1].Extra = 1, s.room%2
	if p := Make(in); len(p.Volumes) != 1 {
		t.Errorf("two items that fit exactly: %+v", p)
	}
	in.Items[1].Extra++
	if p := Make(in); len(p.Volumes) != 2 {
		t.Errorf("two items that are one byte too large: %+v", p)
	}

	in.Items = []Item{{ID: 1, Bytes: s.room - s.perFile - s.perEntry, Files: 1, Entries: 1, Single: true}}
	if p := Make(in); len(p.Volumes) != 1 || p.Volumes[0].Part != nil {
		t.Errorf("a file that fits exactly: %+v", p)
	}
	in.Items[0].Bytes++
	if p := Make(in); len(p.Volumes) != 2 || p.Volumes[0].Part.Length != s.longest() || p.Volumes[0].Free != endReserve(in.Capacity) ||
		*p.Volumes[1].Part != (Part{Item: 1, From: s.longest(), Length: in.Items[0].Bytes - s.longest(), Last: true}) {
		t.Errorf("a file that is one byte too large: %+v", p)
	}
}

// A tape was formatted for an item that has just enough room there. It is as good as new, so it
// gets the item, although its first description has taken some room. The same goes for a large
// file that is not larger than a tape: it is not split.
func TestExactFitAfterTheFormat(t *testing.T) {
	t.Parallel()
	for _, single := range []bool{false, true} {
		in := Input{Capacity: Capacity(5), Rules: Rules{KeepOpenAbove: 50 * gb}, CatalogFiles: 500_000, SummaryBytes: 30e6, SummaryPictures: 700e6}
		s := (&planner{Input: in}).newSpace(1)
		in.Items = []Item{{ID: 1, Bytes: s.room - s.perFile - s.perEntry, Files: 1, Entries: 1, Single: single}}
		if p := Make(in); len(p.TooLarge) > 0 || len(p.Volumes) != 1 || p.Volumes[0].Part != nil {
			t.Fatalf("before the format: %+v", p)
		}
		first := newOverhead(in.Capacity, 0, in.CatalogFiles, in.SummaryBytes, in.SummaryPictures, 0).description
		in.Taken, in.Open = []int{1}, []Open{{Number: 1, Capacity: in.Capacity, Free: in.Capacity - first, Empty: true}}
		if p := Make(in); len(p.Volumes) != 1 || len(p.Volumes[0].Items) != 1 || p.Volumes[0].Part != nil || p.Volumes[0].Keeps < endReserve(in.Capacity)+first {
			t.Errorf("after the format, with single %v: %+v", single, p)
		}
	}
}

// An item that is too large for the open volume is written, however many small ones come
// every day and fill the gap.
func TestNothingWaitsForEver(t *testing.T) {
	t.Parallel()
	in := Input{Capacity: 1000 * gb, Rules: Rules{StartAt: 200 * gb, KeepOpenAbove: 50 * gb, FillGaps: true}, Taken: []int{1}}
	in.Open = []Open{{Number: 1, Capacity: 1000 * gb, Free: 900 * gb}}
	in.Items = games(950)
	in.Rules.StartAt = 1000 * gb // so that the large item cannot begin a volume by itself
	for day := int64(1); day < 100; day++ {
		in.Items = append(in.Items, Item{ID: 1 + day, Bytes: 40 * gb, Files: 1, Entries: 1})
		p := Make(in)
		for _, v := range p.Volumes {
			if v.Starts && slices.Contains(v.Items, 1) {
				return
			}
		}
		// Somebody starts a job for the open volume every day.
		for _, v := range p.Volumes {
			if !v.New {
				in.Items = slices.DeleteFunc(in.Items, func(i Item) bool { return slices.Contains(v.Items, i.ID) })
				in.Open = []Open{{Number: 1, Capacity: v.Capacity, Free: v.Free}}
				if v.Closes {
					in.Open = nil
				}
			}
		}
	}
	t.Error("the large item still waits after 99 days")
}

// check finds what must never happen: an item that is split or written twice, a volume that
// is too full, something that is neither planned nor reported.
func check(t *testing.T, in Input, p Plan) {
	t.Helper()
	items := map[int64]Item{}
	for _, item := range in.Items {
		items[item.ID] = item
	}
	seen := map[int64]int{}
	parts := map[int64]int64{} // how far a file has got
	open := map[int]Open{}
	for _, o := range in.Open {
		open[o.Number] = o
	}
	numbers := map[int]bool{}
	var last, total int64
	for at, v := range p.Volumes {
		o, isOpen := open[v.Number]
		if numbers[v.Number] || v.New && slices.Contains(in.Taken, v.Number) || v.New == isOpen {
			t.Errorf("Vol. %d cannot be %+v", v.Number, v)
		}
		numbers[v.Number] = true
		capacity, free := in.Capacity, in.Capacity
		if !v.New {
			capacity, free = o.Capacity, o.Free
		}
		overhead := newOverhead(capacity, o.Files, in.CatalogFiles, in.SummaryBytes, in.SummaryPictures, in.PreviewBytes)
		if o.Empty {
			overhead.fixed -= overhead.description // it was written with the format
		}
		size, bytes, more := int64(0), int64(0), v.Part != nil
		if v.Used() {
			size = overhead.fixed
		}
		if v.Part != nil {
			item := items[v.Part.Item]
			from, begun := parts[item.ID]
			if !begun {
				from = in.Begun[item.ID].From
				if from >= item.Bytes {
					from = 0
				}
			} else if !p.Volumes[at-1].New && v.New || p.Volumes[at-1].Part == nil || p.Volumes[at-1].Part.Item != item.ID {
				if p.Volumes[at-1].New {
					t.Errorf("between two parts of %d is another volume", item.ID)
				}
			}
			unread := in.Begun[item.ID].Unread && in.Begun[item.ID].Volume == v.Number && !begun
			if !item.Single || v.Part.From != from || v.Part.Length < 0 || v.Part.Length == 0 && !unread || v.Part.Last != (from+v.Part.Length == item.Bytes) {
				t.Errorf("Vol. %d has the part %+v of %+v, which has got to %d", v.Number, *v.Part, item, from)
			}
			if v.New && !begun && from == 0 && item.Bytes+overhead.perFile+overhead.perEntry+item.Extra <= capacity-endReserve(capacity)-overhead.fixed {
				t.Errorf("%d is split although it fits a tape", item.ID)
			}
			parts[item.ID] = from + v.Part.Length
			if v.Part.Last {
				seen[item.ID]++
			}
			bytes += v.Part.Length
			pieces := int64(math.Ceil(float64(v.Part.Length) / float64(Piece(capacity))))
			size += v.Part.Length + pieces*(overhead.perFile+overhead.perEntry)
			more = v.Part.Length > 0
			if !v.Part.Last && slices.ContainsFunc(v.Items, func(id int64) bool { return in.Begun[id].Volume != v.Number }) {
				t.Errorf("Vol. %d has items behind the beginning of a file", v.Number)
			}
		}
		for _, id := range v.Items {
			item := items[id]
			seen[id]++
			bytes += item.Bytes
			if b := in.Begun[id]; b.Left != nil && b.Volume == v.Number {
				item = *b.Left
			}
			takes := item.Bytes + item.Extra + int64(item.Files)*overhead.perFile + int64(item.Entries)*overhead.perEntry
			size += takes
			more = more || takes > 0
		}
		if v.Bytes != bytes || v.Size != size || v.Free != max(free-size, 0) || v.Capacity != capacity {
			t.Errorf("Vol. %d has %d bytes in %d, and %d of %d free. That is wrong: %+v", v.Number, bytes, size, free-size, capacity, v)
		}
		if more && v.Free < endReserve(capacity) {
			t.Errorf("Vol. %d has only %d bytes free", v.Number, v.Free)
		}
		if closes := Closes(capacity, v.Free, in.Rules.KeepOpenAbove) && (!o.Empty || v.Used()) || o.Leaving && !v.Used(); closes && !v.Closes || !closes && v.Closes && in.Rules.FillGaps {
			t.Errorf("Vol. %d with %d bytes free: closes is %t", v.Number, v.Free, v.Closes)
		}
		if v.New && !v.Used() {
			t.Errorf("Vol. %d is empty", v.Number)
		}
		if v.Starts && v.Missing != 0 || v.New && v.Starts && !p.Starts || v.New && v.Starts && last > 0 {
			t.Errorf("Vol. %d starts: %+v, after %d waiting volumes, and the job %+v", v.Number, v.Decision, last, p.Decision)
		}
		if v.New && !v.Starts {
			last++
		}
		total += v.Bytes
	}
	for _, l := range p.TooLarge {
		seen[l.Item]++
		if l.Size <= l.Room {
			t.Errorf("%+v is not too large", l)
		}
	}
	for _, id := range p.Homeless {
		seen[id]++
	}
	for id, b := range in.Begun {
		// What nobody has read back yet is read by the job that writes the rest, or before.
		if item := items[id]; b.Unread && b.From < item.Bytes && item.Single {
			i := slices.IndexFunc(p.Volumes, func(v Volume) bool { return v.Part != nil && v.Part.Item == id })
			if _, there := open[b.Volume]; there && (i < 0 || p.Volumes[i].Number != b.Volume) {
				t.Errorf("Vol. %d has a part of %d that nobody reads back", b.Volume, id)
			}
		}
	}
	for _, item := range in.Items {
		if seen[item.ID] != 1 {
			t.Errorf("%+v is %d times in the plan", item, seen[item.ID])
		}
	}
	if len(seen) != len(in.Items) {
		t.Errorf("the plan has %d items, want %d", len(seen), len(in.Items))
	}
	if in.Capacity > 0 && len(p.TooLarge) == 0 && p.Waiting != total {
		t.Errorf("%d bytes wait, and %d are planned", p.Waiting, total)
	}
}

// Any input gives a valid plan, and the order of the items does not matter.
func TestProperties(t *testing.T) {
	t.Parallel()
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 7))
		capacity := []int64{0, 10_000_000, 1000 * gb, Capacity(5), Capacity(9)}[r.IntN(5)]
		base := max(capacity, 1_000_000)
		in := Input{
			Capacity: capacity, CatalogFiles: r.Int64N(5_000_000) * base / (1000 * gb), SummaryBytes: r.Int64N(2) * r.Int64N(capacity/100+1), SummaryPictures: r.Int64N(2) * r.Int64N(capacity/100+1), PreviewBytes: r.Int64N(2) * 12_000, Force: r.IntN(4) == 0, Begun: map[int64]Begun{},
			Rules: Rules{StartAt: r.Int64N(base * 3 / 2), KeepOpenAbove: r.Int64N(base / 5), FillGaps: r.IntN(3) > 0},
		}
		for number := range r.IntN(6) {
			in.Taken = append(in.Taken, number*2+1)
			if r.IntN(2) == 0 {
				size := []int64{base, base * 4}[r.IntN(2)]
				o := Open{Number: number*2 + 1, Capacity: size, Free: r.Int64N(size), Files: max(r.Int64N(60)-10, 0)}
				o.Empty, o.Leaving = Empty(o.Capacity, o.Free, o.Files), r.IntN(8) == 0
				in.Open = append(in.Open, o)
			}
		}
		for id := range r.Int64N(60) {
			item := Item{ID: id*3 + 1, Single: r.IntN(3) == 0, Files: 1, Entries: 1}
			switch r.IntN(10) {
			case 0: // an empty file
			case 1:
				item.Bytes = r.Int64N(base * 3)
			case 2:
				item.Bytes = r.Int64N(base)
			default:
				item.Bytes = r.Int64N(base / 8)
			}
			if !item.Single {
				item.Files = 1 + r.Int32N(40)
				item.Entries = 1 + r.Int32N(item.Files)
				item.Extra = int64(item.Files) * 2000 * base / (1000 * gb)
			}
			if len(in.Taken) > 0 && r.IntN(8) == 0 {
				b := Begun{Volume: in.Taken[r.IntN(len(in.Taken))]}
				if item.Single && r.IntN(2) == 0 && !slices.ContainsFunc(slices.Collect(maps.Values(in.Begun)), func(b Begun) bool { return b.From > 0 }) {
					b.From = r.Int64N(item.Bytes + 10)
					// An empty volume has no part of anything.
					b.Unread = r.IntN(2) == 0 && b.From > 0 && !slices.ContainsFunc(in.Open, func(o Open) bool { return o.Number == b.Volume && o.Empty })
				} else if part := r.Int64N(3); r.IntN(2) == 0 {
					b.Left = &Item{Bytes: item.Bytes * part / 2, Extra: item.Extra * part / 2, Files: item.Files * int32(part) / 2, Entries: item.Entries * int32(part) / 2}
				}
				in.Begun[item.ID] = b
			}
			in.Items = append(in.Items, item)
		}
		before := slices.Clone(in.Items)
		p := Make(in)
		check(t, in, p)
		if !slices.Equal(in.Items, before) {
			t.Error("the input has changed")
		}
		r.Shuffle(len(in.Items), func(a, b int) { in.Items[a], in.Items[b] = in.Items[b], in.Items[a] })
		slices.SortFunc(in.Open, func(a, b Open) int { return cmp.Compare(b.Number, a.Number) })
		slices.Reverse(in.Taken)
		if other := Make(in); !reflect.DeepEqual(p, other) {
			t.Errorf("another order gives\n%s\nand not\n%s", show(other), show(p))
		}
		if t.Failed() {
			t.Fatalf("seed %d: %+v\n%s", seed, in, show(p))
		}
	}
}

// The volumes of the mockup Overview come out of the numbers on it. The tapes there have
// 1.5 TB for files, as on the data sheet, and are up to 99.5 % full.
func TestCanonicalSample(t *testing.T) {
	t.Parallel()
	const tb = 1000 * gb
	// of returns n items of about the same size, without a common divisor.
	of := func(bytes int64, n int) []Item {
		var items []Item
		for i := range int64(n) {
			size := bytes / int64(n)
			size += size / 10 * (i%7 - 3) / 3
			items = append(items, Item{ID: i + 1, Bytes: size, Files: 5, Entries: 2})
		}
		return items
	}
	const start = 200 * gb
	for _, test := range []struct {
		name     string
		capacity int64
		items    []Item
		taken    []int
		open     []Open
		want     []float64 // the content of each volume in TB
		starting int       // new tapes
		missing  int64     // GB, until the last volume begins
	}{
		// From nothing, as on the first day: 10 tapes, and one for the snapshots.
		{"PS5", 1.5 * tb, of(4.2*tb, 214), nil, nil, []float64{1.46, 1.49, 1.25}, 3, 0},
		{"PS4", 1.5 * tb, of(2.9*tb, 340), nil, nil, []float64{1.45, 1.45}, 2, 0},
		{"Retro Games", 1.5 * tb, of(2.1*tb, 2046), nil, nil, []float64{1.47, 0.63}, 2, 0},
		{"Photos", 1.5 * tb, of(3.03*tb, 217), nil, nil, []float64{1.47, 1.48, 0.07}, 2, 141},
		{"Family archive", 1.5 * tb, of(0.47*tb, 6519), nil, nil, []float64{0.47}, 1, 0},
		// On December 18.
		{"PS5 today", 1.5 * tb, games(150, 60), []int{1, 2, 3}, []Open{{Number: 3, Capacity: 1.5 * tb, Free: 0.35 * tb}}, []float64{0.21}, 0, 0},
		{"Retro Games today", 1.5 * tb, of(0.63*tb, 214), []int{1}, nil, []float64{0.63}, 1, 0},
		{"Photos today", 1.5 * tb, of(74*gb, 14), []int{1, 2}, nil, []float64{0.07}, 0, 126},
		// A real LTO-5 tape has 1.425 TB for files, so PS4 has something left.
		{"PS5 on real tapes", Capacity(5), of(4.2*tb, 214), nil, nil, []float64{1.4, 1.4, 1.4}, 3, 0},
		{"PS4 on real tapes", Capacity(5), of(2.9*tb, 340), nil, nil, []float64{1.4, 1.4, 0.07}, 2, 131},
	} {
		p := Make(Input{
			Items: test.items, Taken: test.taken, Open: test.open, Capacity: test.capacity, CatalogFiles: 509_871,
			Rules: Rules{StartAt: start, KeepOpenAbove: 50 * gb, FillGaps: true},
		})
		// The mockup has tapes that were filled over a year. Each was closed with less than
		// 50 GB free, so that is how far they can be from one that is filled at once.
		same := func(v Volume, want float64) bool { return math.Abs(float64(v.Bytes)/tb-want) <= 0.05 }
		starting, _ := p.NewTapes()
		last := p.Volumes[len(p.Volumes)-1]
		if !slices.EqualFunc(p.Volumes, test.want, same) || starting != test.starting || last.Missing/gb != test.missing {
			t.Errorf("%s: want %v TB, %d tapes that start and %d GB missing, got %d and\n%s", test.name, test.want, test.starting, test.missing, starting, show(p))
		}
	}
	// "About 2 h" for Family archive at the speed of the share, and an hour less to read it.
	v := Make(Input{Items: of(0.47*tb, 6519), Capacity: 1.5 * tb}).Volumes[0]
	if write, read := v.Times(108e6, 140e6); write.Round(time.Minute) != 73*time.Minute || read.Round(time.Minute) != 56*time.Minute {
		t.Errorf("Family archive takes %v to write and %v to read back", write, read)
	}
	if write, _ := v.Times(0, 1); write != 0 {
		t.Errorf("without a speed, writing takes %v", write)
	}
}

// The rules in the comment of the package are in the document, word for word.
func TestRulesAreDocumented(t *testing.T) {
	t.Parallel()
	source, err1 := os.ReadFile("plan.go")
	product, err2 := os.ReadFile("../../docs/product.md")
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	comment, _, _ := strings.Cut(string(source), "\npackage plan")
	_, rules, _ := strings.Cut(strings.Join(strings.Fields(strings.ReplaceAll(comment, "\n//", " ")), " "), "which is quoted.")
	for i, part := range strings.Split(rules, `"`) {
		if i%2 == 1 && !strings.Contains(string(product), part) {
			t.Errorf("docs/product.md has not %q", part)
		}
	}
	if n := strings.Count(rules, `"`); n < 20 || n%2 == 1 {
		t.Errorf("the comment has %d quotation marks", n)
	}
}

func TestCapacity(t *testing.T) {
	t.Parallel()
	for g := tape.Generation(5); g <= 9; g++ {
		native, _ := g.Native()
		if c := Capacity(g); c >= native || c < native*95/100 {
			t.Errorf("%s has %d bytes for files, and %d on the data sheet", g, c, native)
		}
	}
	if c := Capacity(4); c != 0 {
		t.Errorf("a tape without LTFS has room for %d bytes", c)
	}
	// LTO-10 has two tapes, of 30 and of 40 TB. A plan counts the smaller one until the larger one
	// is in the drive, because nobody knows before which one comes.
	ordinary, large := &tape.Tape{Generation: 10}, &tape.Tape{Generation: 10, Variant: tape.VariantP}
	if c := Capacity(10); c >= 30e12 || c < 27e12 || CapacityOf(ordinary) != c {
		t.Errorf("an LTO-10 tape of 30 TB has %d bytes for files, or %d in the drive", c, CapacityOf(ordinary))
	}
	if c := CapacityOf(large); c >= 40e12 || c < 36e12 {
		t.Errorf("an LTO-10 tape of 40 TB in the drive has %d bytes for files", c)
	}
	if native, _ := tape.Generation(10).Native(); native != 30e12 {
		t.Errorf("the data sheet of LTO-10 is taken as %d bytes", native)
	}
	for g := tape.Generation(5); g <= 9; g++ { // only LTO-10 has a larger tape
		if c := CapacityOf(&tape.Tape{Generation: g, Variant: tape.VariantP}); c != Capacity(g) {
			t.Errorf("a tape of %s has %d bytes for files in the drive, and %d before", g, c, Capacity(g))
		}
	}
	// Small files under their own names cost much more than in packs.
	in := Input{Capacity: Capacity(5)}
	loose := newOverhead(in.Capacity, 0, 0, 0, 0, 0)
	if files := int64(1_000_000); files*loose.perEntry < 40*gb || files*loose.perEntry > 60*gb {
		t.Errorf("a million files take %d bytes in the indexes", files*loose.perEntry)
	}
	if n := in.TapesFor(1400 * gb); n != 1 {
		t.Errorf("1.4 TB take %d tapes", n)
	}
	if n := in.TapesFor(1425 * gb); n != 2 {
		t.Errorf("1.425 TB take %d tapes", n)
	}
	if n := (&Input{}).TapesFor(1); n != 0 {
		t.Errorf("without a drive, there are %d tapes", n)
	}
}

func TestSyncEvery(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ capacity, setting, want int64 }{
		{1_425 * gb, 1 * gb, 14_250_000_000}, // not more than 100 times
		{1_425 * gb, 40 * gb, 40 * gb},
		{1_425 * gb, 1000 * gb, 71_250_000_000}, // not less than 20 times
		{2_000_000, 10 * gb, 100_000},           // a simulated tape
		{0, 10 * gb, 1},
	} {
		if got := SyncEvery(tt.capacity, tt.setting); got != tt.want {
			t.Errorf("SyncEvery(%d, %d) = %d, want %d", tt.capacity, tt.setting, got, tt.want)
		}
	}
}

// The plan of a large collection. The scale tier has a million items.
func TestManyItems(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 1))
	in := Input{Capacity: Capacity(5), Rules: Rules{StartAt: 50 * gb, KeepOpenAbove: 50 * gb, FillGaps: true}}
	for id := range int64(200_000) {
		in.Items = append(in.Items, Item{ID: id, Bytes: r.Int64N(300_000_000), Files: 1, Entries: 1, Single: true})
	}
	started := time.Now()
	p := Make(in)
	_, tapes := p.NewTapes()
	t.Logf("a plan for %d items and %d tapes took %v", len(in.Items), tapes, time.Since(started))
	check(t, in, p)
}
