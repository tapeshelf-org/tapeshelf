package catalog_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// listed is a version of a file in the list of a tape: its number there, its content, and the minute in which
// it was changed.
type listed struct {
	n      int64
	text   string
	minute int
}

// describes adds what the list of a tape says about a file, as ontape.Folder.Described does. It was written
// at a minute.
func (l *library) describes(tape int64, path string, unseen bool, written int, list ...listed) {
	l.t.Helper()
	at := func(minute int) time.Time { return catalogtest.Now.Add(time.Duration(minute) * time.Minute) }
	for _, v := range list {
		l.block++
		d := catalog.Described{
			WrittenContent: catalog.WrittenContent{Size: int64(len(v.text)), ModTime: at(v.minute), SHA256: *catalogtest.Hash(v.text)},
			Path:           path, Item: path, Version: v.n, Unseen: unseen, WrittenAt: at(written), VerifiedAt: at(written),
			Partition: "b", Block: l.block, Length: int64(len(v.text)),
		}
		for _, other := range list {
			if other.n != v.n {
				d.Others = append(d.Others, catalog.OtherVersion{SHA256: *catalogtest.Hash(other.text), Newer: other.n > v.n})
				d.Outdated = d.Outdated || other.n > v.n
			}
		}
		l.must(l.RecordDescribed(l.t.Context(), tape, l.collection, []catalog.Described{d}))
	}
}

// numbered returns the versions of a file with their numbers, such as "1 a, 2 b". texts are all contents that
// it can have.
func (l *library) numbered(path string, texts ...string) string {
	l.t.Helper()
	var all []string
	for _, v := range l.at(path).Versions {
		text := "unread"
		for _, t := range texts {
			if v.SHA256 != nil && *v.SHA256 == *catalogtest.Hash(t) {
				text = t
			}
		}
		all = append(all, fmt.Sprint(v.N, " ", text))
	}
	return strings.Join(all, ", ")
}

func orders(n int) (all [][]int) {
	if n == 0 {
		return [][]int{nil}
	}
	for _, order := range orders(n - 1) {
		for at := range n {
			all = append(all, slices.Insert(slices.Clone(order), at, n-1))
		}
	}
	return all
}

// Tapes are read in any order, and nothing but their lists says which version of a file is newer. The result
// has the numbers of the catalog that was lost, also if somebody has set the time of a file back.
func TestVersionsFromLists(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		tapes [][]listed
		want  string
	}{
		{"one tape", [][]listed{{{1, "a", 1}, {2, "b", 2}, {3, "c", 3}}}, "1 a, 2 b, 3 c"},
		{"one tape, in another order", [][]listed{{{3, "c", 3}, {1, "a", 1}, {4, "d", 4}, {2, "b", 2}}}, "1 a, 2 b, 3 c, 4 d"},
		{"one tape, with times that were set back", [][]listed{{{1, "a", 9}, {2, "b", 5}, {3, "c", 1}}}, "1 a, 2 b, 3 c"},
		{"a tape for each version", [][]listed{{{1, "a", 1}}, {{2, "b", 2}}, {{3, "c", 3}}, {{4, "d", 4}}}, "1 a, 2 b, 3 c, 4 d"},
		{"a tape for each version, with times that were set back", [][]listed{{{1, "a", 9}}, {{2, "b", 1}}, {{3, "c", 5}}, {{4, "d", 2}}}, "1 a, 2 b, 3 c, 4 d"},
		{"the same time and size", [][]listed{{{1, "a", 1}}, {{2, "b", 1}}, {{3, "c", 1}}}, "1 a, 2 b, 3 c"},
		{"copies", [][]listed{{{1, "a", 1}, {2, "b", 2}}, {{1, "a", 1}}, {{2, "b", 2}, {3, "c", 0}}}, "1 a, 2 b, 3 c"},
		{"nobody has the first ones", [][]listed{{{3, "c", 3}}, {{5, "e", 1}}}, "3 c, 5 e"},
		{"only one of several", [][]listed{{{3, "c", 3}}}, "3 c"},
		// The last time counts, as in every manifest.
		{"it is again as it was", [][]listed{{{3, "a", 3}}, {{2, "b", 2}}}, "2 b, 3 a"},
		// After an earlier recovery that did not have the first tape, the numbers began again.
		{"two catalogs", [][]listed{{{1, "a", 1}, {2, "b", 2}}, {{1, "c", 3}, {2, "d", 4}}}, "1 a, 2 b, 3 c, 4 d"},
		{"two catalogs that know one of the versions", [][]listed{{{1, "a", 1}, {2, "b", 2}}, {{1, "b", 2}, {2, "c", 3}}}, "1 a, 2 b, 3 c"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newLibrary(t)
			for i, order := range orders(len(tt.tapes)) {
				path := fmt.Sprintf("a/%d/file", i)
				for range 2 { // the second time changes nothing
					for _, at := range order {
						l.describes(int64(at+1), path, false, 100+at, tt.tapes[at]...)
					}
					if got := l.numbered(path, "a", "b", "c", "d", "e"); got != tt.want {
						t.Errorf("in the order %v: %s, want %s", order, got, tt.want)
					}
				}
			}
			l.checkTotals(true)
		})
	}
}

// If a file was the same again later, an older copy of a tape has an older number for that content. The
// content is the current one, whichever tape comes first. Whether the catalog also knows that the file had it
// before depends on that.
func TestTheSameAgainFromLists(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	tapes := [][]listed{{{1, "a", 1}}, {{2, "b", 2}}, {{3, "a", 1}}}
	for i, order := range orders(len(tapes)) {
		path := fmt.Sprintf("a/%d/file", i)
		for _, at := range order {
			l.describes(int64(at+1), path, false, 100+at, tapes[at]...)
		}
		if got := l.numbered(path, "a", "b"); got != "2 b, 3 a" && got != "1 a, 2 b, 3 a" {
			t.Errorf("in the order %v: %s", order, got)
		}
	}
	l.checkTotals(true)
}

// The numbers of two catalogs say nothing about each other, but the versions on one tape keep their order, also
// if somebody has set their times back.
func TestTheOrderOnATapeIsKept(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 60 {
		path := fmt.Sprintf("a/%d/file", i)
		var tapes [][]listed
		var texts []string
		for tape := range 3 {
			var list []listed
			for n := range 1 + r.IntN(4) {
				texts = append(texts, fmt.Sprintf("t%dv%d", tape, n))
				list = append(list, listed{int64(1 + n), texts[len(texts)-1], r.IntN(9)})
			}
			r.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
			tapes = append(tapes, list)
		}
		for _, at := range r.Perm(len(tapes)) {
			l.describes(int64(at+1), path, false, 100, tapes[at]...)
		}
		got := l.numbered(path, texts...)
		is, number := map[string]int{}, int64(0)
		for at, one := range strings.Split(got, ", ") {
			var n int64
			var text string
			if _, err := fmt.Sscan(one, &n, &text); err != nil || n <= number {
				t.Fatalf("the versions are %s, %v", got, err)
			}
			number, is[text] = n, at
		}
		for tape, list := range tapes {
			for n := range list {
				if n > 0 && is[fmt.Sprintf("t%dv%d", tape, n)] < is[fmt.Sprintf("t%dv%d", tape, n-1)] || len(is) != len(texts) {
					t.Errorf("the versions are %s, and the tapes %v", got, tapes)
				}
			}
		}
	}
	l.checkTotals(true)
}

// What the catalog has already keeps its order, and what the NAS has stays the current version.
func TestVersionsBesideWhatIsKnown(t *testing.T) {
	t.Parallel()
	const path = "a/file"
	scanned := func(l *library, finished bool) {
		var source int64
		l.must(l.store.WriteTx(l.t.Context(), func(q *gen.Queries) (err error) {
			source, err = catalog.In(l.t.Context(), q).AddSource(l.collection, "a", true)
			return err
		}))
		if finished {
			l.must(l.FinishScan(l.t.Context(), l.scan, catalogtest.Now, []int64{source}))
		}
	}
	on := func(minute int, text string) catalog.Found {
		f := found(path, text, minute)
		f.Item = path
		return f
	}
	for _, tt := range []struct {
		name string
		do   func(l *library)
		want string
	}{
		{"a check learns older ones", func(l *library) {
			l.record(on(5, "now"))
			l.describes(1, path, true, 0, listed{3, "c", 9}, listed{1, "a", 1}, listed{2, "b", 2})
		}, "1 a, 2 b, 3 c, 4 now"},
		{"a check learns the one that the NAS has", func(l *library) {
			l.record(on(3, "c"))
			l.describes(1, path, true, 0, listed{1, "a", 1}, listed{3, "c", 3}, listed{2, "b", 2})
		}, "1 a, 2 b, 3 c"},
		{"nobody has read what the NAS has", func(l *library) {
			l.record(unread(on(3, "c")))
			l.describes(1, path, true, 0, listed{1, "a", 1}, listed{3, "c", 3}, listed{2, "b", 2})
		}, "1 a, 2 b, 3 c"},
		{"a scan has looked after the tape was written", func(l *library) {
			scanned(l, true)
			l.record(on(5, "now"))
			l.archive(1, path, "now")
			l.describes(2, path, false, -10, listed{3, "c", 3}, listed{2, "b", 4})
		}, "2 b, 3 c, 4 now"},
		{"the tape was written after the scan", func(l *library) {
			scanned(l, true)
			l.record(on(5, "a"))
			l.archive(1, path, "a")
			l.describes(2, path, false, 10, listed{3, "c", 3}, listed{2, "b", 4})
		}, "1 a, 2 b, 3 c"},
		{"no scan has looked", func(l *library) {
			scanned(l, false)
			l.record(on(5, "a"))
			l.archive(1, path, "a")
			l.describes(2, path, false, -10, listed{2, "b", 3})
		}, "1 a, 2 b"},
		{"no tape has what was there before", func(l *library) {
			l.record(on(5, "a"))
			l.archive(1, path, "a")
			l.record(on(6, "never written"))
			l.describes(2, path, false, 10, listed{2, "b", 3})
		}, "1 a, 2 b"},
		{"the numbers go on behind the only one that is known", func(l *library) {
			l.describes(1, path, false, 0, listed{3, "c", 3})
			l.record(on(7, "d"))
			l.archive(2, path, "d")
			l.record(on(8, "e"))
			l.record(on(7, "d"))
		}, "3 c, 4 d"},
		{"a number is free for an older one of another catalog", func(l *library) {
			l.describes(1, path, false, 0, listed{3, "c", 3}, listed{5, "e", 5})
			l.describes(2, path, false, 0, listed{3, "b", 2})
		}, "2 b, 3 c, 5 e"},
		{"nobody knows the numbers", func(l *library) { // as in packs on a tape without a list
			l.describes(1, path, false, 0, listed{2, "b", 2}, listed{4, "d", 4})
			for _, v := range []listed{{0, "c", 3}, {0, "e", 5}, {0, "a", 1}} {
				l.describes(2, path, false, 0, v)
			}
		}, "1 a, 2 b, 3 c, 4 d, 5 e"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newLibrary(t)
			tt.do(l)
			if got := l.numbered(path, "a", "b", "c", "d", "e", "now", "never written"); got != tt.want {
				t.Errorf("the versions are %s, want %s", got, tt.want)
			}
			l.checkTotals(true)
		})
	}
}
