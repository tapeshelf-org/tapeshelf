package collection

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

func TestSuggest(t *testing.T) {
	t.Parallel()
	const gb = 1_000_000_000
	for name, want := range map[string][]struct {
		name string
		kind Kind
		gb   int64
	}{
		"the mockup": {
			{"docs", Snapshot, 322}, {"family", Archive, 474}, {"photos", Photos, 3000},
			{"ps5", Archive, 4100}, {"ps4", Archive, 2900}, {"retro", Archive, 2100},
		},
		// The kind says it, however large it is. An Archive counts as small up to 1 TB.
		"the limits": {
			{"small", Archive, 1000}, {"photos", Photos, 90_000}, {"docs", Snapshot, 95_000}, {"large", Archive, 1001},
		},
		"nothing to write": {
			{"films", Archive, 5000}, {"empty photos", Photos, 0}, {"empty", Archive, 0}, {"empty docs", Snapshot, 0},
		},
		"as large as each other": {
			{"a", Photos, 10}, {"b", Archive, 10}, {"c", Snapshot, 10}, {"d", Archive, 2000}, {"e", Archive, 2000},
		},
	} {
		var rows []catalog.Collection
		var names []string
		for i, c := range want {
			row := catalog.Collection{ID: int64(i + 1), Slug: c.name, Kind: string(c.kind)}
			row.Statistics.WaitingBytes = c.gb * gb
			rows, names = append(rows, row), append(names, c.name)
		}
		for range 20 {
			rand.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
			before := slices.Clone(rows)
			var got []string
			for _, row := range suggest(rows) {
				got = append(got, row.Slug)
			}
			if !slices.Equal(got, names) {
				t.Fatalf("%s: the order is %s, want %s", name, strings.Join(got, ", "), strings.Join(names, ", "))
			}
			if !slices.Equal(rows, before) {
				t.Fatal("suggest has changed what it got")
			}
		}
	}
}
