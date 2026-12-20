package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

func at(path string) catalog.SummaryEntry {
	return catalog.SummaryEntry{Entry: summary.Entry{Path: path}}
}

func TestVersionsInOrder(t *testing.T) {
	t.Parallel()
	const want = "Europe Rev 2, Europe Rev 10, europe rev 10 b, Europe Rev 99999999999999999999999, game (Italy).zip, game 01.zip, game 2.zip, Japan, Japan"
	var all []catalog.SummaryEntry
	for i, name := range strings.Split(want, ", ") {
		e := at("other/" + string(rune('a'+i)))
		e.Edition = name
		if strings.HasSuffix(name, ".zip") { // an entry without an edition
			e.Path, e.Edition = "games/"+name, ""
		}
		all = append(all, e)
	}
	sorted := slices.Clone(all)
	for range len(all) { // from each rotation, and back to front
		all = append(all[1:], all[0])
		for range 2 {
			slices.Reverse(all)
			mixed := slices.Clone(all)
			SortVersions(mixed)
			if !slices.EqualFunc(mixed, sorted, func(a, b catalog.SummaryEntry) bool { return a.Path == b.Path }) {
				t.Fatalf("the order is %+v", mixed)
			}
		}
	}
}

func TestFirstVersions(t *testing.T) {
	t.Parallel()
	all := []catalog.SummaryEntry{at("a"), at("b"), at("c"), at("d")}
	for _, c := range []struct {
		keep  string
		limit int
		want  string
		more  bool
	}{{"d", 4, "abcd", false}, {"a", 2, "ab", true}, {"b", 2, "ab", true}, {"d", 2, "ad", true}} {
		some, more := firstVersions(slices.Clone(all), c.keep, c.limit)
		got := ""
		for _, v := range some {
			got += v.Path
		}
		if got != c.want || more != c.more {
			t.Errorf("%d with %s: %s %t, want %s %t", c.limit, c.keep, got, more, c.want, c.more)
		}
	}
}
