package recovery

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// A rebuild reads a tape without an end of data at the end, and only for what nothing else has. So the page lists it
// after the other sources, and not at all if they have everything or if nobody has the tape.
func TestRebuildReadsATapeWithoutAnEndLast(t *testing.T) {
	t.Parallel()
	noEnd := func(only catalog.Amount) func(*app.RecoveryPlan) {
		return func(p *app.RecoveryPlan) { p.Tape.NoEndAt, p.Nowhere = new(golden.Now.Add(-time.Hour)), only }
	}
	titles := func(change ...func(*app.RecoveryPlan)) (all []string) {
		for _, s := range newRebuild(of(t, fixture.Everyday, "T001", change...), golden.Now).Sources {
			all = append(all, s.Number+" "+s.Title)
		}
		return all
	}
	three := catalog.Amount{Files: 3, Bytes: 3e9}
	if got := titles(is(library.Damaged), noEnd(three)); len(got) < 2 || !strings.HasSuffix(got[len(got)-1], " T001, read last") || strings.Contains(strings.Join(got[:len(got)-1], " "), "T001") {
		t.Errorf("with files that only T001 has, the sources are %q", got)
	}
	if got := titles(is(library.Damaged), noEnd(catalog.Amount{})); len(got) == 0 || strings.Contains(strings.Join(got, " "), "T001") {
		t.Errorf("if other sources have everything, they are %q", got)
	}
	if got := titles(is(library.Lost), noEnd(three)); strings.Contains(strings.Join(got, " "), "read last") {
		t.Errorf("the sources of a lost tape are %q", got)
	}
	// The same three files could not be read there by a check, so nothing is left to read.
	checked := func(p *app.RecoveryPlan) { p.Damage = &library.Damage{Reading: catalog.Reading{Nowhere: three}} }
	if got := titles(is(library.Damaged), noEnd(three), checked); strings.Contains(strings.Join(got, " "), "read last") {
		t.Errorf("after a check that could not read them, the sources are %q", got)
	}
}
