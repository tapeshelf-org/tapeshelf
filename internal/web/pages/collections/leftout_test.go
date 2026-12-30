package collections

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
)

// The box says what the last scan has counted, and which patterns it has not counted yet.
func TestPatternsBox(t *testing.T) {
	t.Parallel()
	evening := time.Date(2026, 12, 18, 21, 5, 0, 0, time.UTC)
	yesterday := evening.AddDate(0, 0, -1)
	counted := []scan.LeftOut{
		{Pattern: "node_modules/", Amount: catalog.Amount{Files: 9, Bytes: 2_100_000_000}},
		{Pattern: "*.tmp", Amount: catalog.Amount{Files: 1, Bytes: 1_100_000_000}},
	}
	for _, tt := range []struct {
		name                string
		e                   app.Exclusions
		amount, later, none string
		skipped, unread     string
	}{
		{name: "no pattern", e: app.Exclusions{Patterns: []string{}}, none: "Nothing is left out by its name."},
		{name: "no scan yet", e: app.Exclusions{Patterns: []string{"*.tmp"}}, amount: "The next scan counts what they leave out."},
		{name: "counted", e: app.Exclusions{Patterns: []string{"node_modules/", "*.tmp"}, Counted: counted, CountedAt: &yesterday},
			amount: "3.2 GB left out this way, counted on Dec 17, 21:05."},
		{name: "one is new", e: app.Exclusions{Patterns: []string{"node_modules/", "*.iso"}, Counted: counted[:1], CountedAt: &evening},
			amount: "2.1 GB left out this way, counted at 21:05.", later: "*.iso is counted at the next scan."},
		{name: "two are new", e: app.Exclusions{Patterns: []string{"*.iso", "cache/"}, Counted: []scan.LeftOut{}, CountedAt: &evening},
			amount: "0 B left out this way, counted at 21:05.", later: "*.iso, cache/ are counted at the next scan."},
		{name: "snapshots", e: app.Exclusions{Patterns: []string{".zfs/", "*.tmp"}, Counted: counted[1:], Skipped: []string{".zfs/"}, CountedAt: &evening},
			amount: "1.1 GB left out this way, counted at 21:05.", skipped: ".zfs/ has the snapshots of a NAS. No scan looks into it, so its size is not known."},
		{name: "two with snapshots", e: app.Exclusions{Patterns: []string{".zfs/", "#snapshot/", "*.tmp", "*.iso"}, Counted: counted[1:], Skipped: []string{".zfs/", "#snapshot/"}, CountedAt: &evening},
			amount: "1.1 GB left out this way, counted at 21:05.", later: "*.iso is counted at the next scan.",
			skipped: ".zfs/, #snapshot/ have the snapshots of a NAS. No scan looks into them, so their size is not known."},
		{name: "a part could not be read", e: app.Exclusions{Patterns: []string{"node_modules/", "*.tmp"}, Counted: counted, Unread: []string{"node_modules/"}, CountedAt: &evening},
			amount: "3.2 GB left out this way, counted at 21:05.",
			unread: "Not everything that is left out by node_modules/ could be read, so its size is not known. That is no problem, because it goes on no tape."},
	} {
		vm := NewPatterns(&tt.e, evening)
		if vm.Amount != tt.amount || vm.Later != tt.later || vm.None != tt.none || vm.Skipped != tt.skipped || vm.Unread != tt.unread || len(vm.Patterns) != len(tt.e.Patterns) {
			t.Errorf("%s: %+v", tt.name, vm)
		}
		for i, p := range vm.Patterns {
			if p.Pattern != tt.e.Patterns[i] || p.Remove.Value != p.Pattern || p.Remove.Name != fieldRemovePattern || p.Remove.Target != "#"+LeftOutID {
				t.Errorf("%s: the chip %+v", tt.name, p)
			}
		}
	}
}
