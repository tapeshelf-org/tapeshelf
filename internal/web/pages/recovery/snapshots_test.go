package recovery

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// alsoOn is a tape of the second chain that has the last snapshot, and all but the first one of T009.
func alsoOn(lacks int64) func(*app.RecoveryPlan) {
	return func(p *app.RecoveryPlan) {
		other := library.Tape{ID: "T109", Collection: p.Tape.Collection, Volume: p.Tape.Volume, Copy: 2, State: library.StateOpen}
		p.Snapshots.Newest = []library.SnapshotTape{{Tape: other, Lacks: lacks}}
		p.Snapshots.Also, p.Snapshots.Tapes = p.Snapshots.On-1, []library.Tape{other}
		if lacks > 0 {
			p.Snapshots.Also--
		}
	}
}

// Nothing rebuilds a tape of snapshots. The page says what is safe, and offers only what helps.
func TestSnapshotsInsteadOfARebuild(t *testing.T) {
	older := func(p *app.RecoveryPlan) { alsoOn(0)(p); p.Snapshots.Begins = false }
	all := func(p *app.RecoveryPlan) { alsoOn(0)(p); p.Snapshots.Also = p.Snapshots.On }
	otherSuspect := func(p *app.RecoveryPlan) { alsoOn(0)(p); p.Snapshots.Newest[0].Tape.Suspect = true }
	halfLost := func(p *app.RecoveryPlan) { alsoOn(2)(p); p.Snapshots.Newest[0].Lost = 2 }
	doubtful := func(p *app.RecoveryPlan) { alsoOn(0)(p); p.Snapshots.Newest[0].Doubtful = true }
	taking := func(p *app.RecoveryPlan) {
		p.Again = &app.SnapshotAgain{Job: &job.Job{ID: 70}, Refused: "Job 70 takes one."}
	}
	refused := func(p *app.RecoveryPlan) { p.Again = &app.SnapshotAgain{Refused: "Projects & docs is stopped."} }
	const (
		take  = "Take a snapshot now"
		check = "Add a check to the queue"
		next  = "The next one is a full copy on a new tape, on Dec 30."
		chain = "This chain goes on with a full copy on a new tape, on Dec 30."
		only  = "Until then, only your NAS is sure to have your folders."
	)
	for _, tt := range []struct {
		name   string
		d      data
		kind   ui.BoxKind
		offers string
		has    []string
		hasNot []string
	}{
		{"lost", of(t, fixture.Everyday, "T009", is(library.Lost)), ui.BoxBad, take, []string{"Your folders are not safe on a tape now", next, only, "The 3 snapshots on T009 are on no other tape.", "if it turns up"}, []string{"while it still reads", "is gone"}},
		{"destroyed", of(t, fixture.Everyday, "T009", is(library.Destroyed)), ui.BoxBad, take, []string{next, only, "What only this tape had is gone"}, []string{"turns up"}},
		{"damaged", of(t, fixture.Everyday, "T009", is(library.Damaged)), ui.BoxBad, take + "|" + check, []string{next, "copied from it by hand"}, []string{"while it still reads"}},
		{"failed", of(t, fixture.Everyday, "T009", reads(80, 24_000, 550)), ui.BoxBad, take, []string{"T009 · Projects & docs Vol. 1 failed its check", next, "Restore what you need from T009 now, while it still reads."}, []string{"by hand"}},
		{"suspect", of(t, fixture.Everyday, "T009", suspect), ui.BoxBad, take + "|" + check, []string{"Restore what you need from T009 now"}, nil},
		{"copy has the last", of(t, fixture.Everyday, "T009", is(library.Lost), alsoOn(0)), ui.BoxInfo, take, []string{"The last snapshot is safe", "The last snapshot is also on T109.", chain, "Of the 3 snapshots on T009, 2 are also on T109, with all of their files.", "if it turns up"}, []string{only}},
		{"copy has everything", of(t, fixture.Everyday, "T009", is(library.Lost), all), ui.BoxInfo, take, []string{"The 3 snapshots on T009 are also on T109, with all of their files.", "never writes an older snapshot again"}, []string{only, "comes back if"}},
		{"copy lacks files", of(t, fixture.Everyday, "T009", is(library.Lost), alsoOn(2)), ui.BoxWarn, take, []string{"The last snapshot may not be complete", "also on T109, without 2 files", "1 is also on T109"}, []string{"is safe"}},
		{"copy is suspect", of(t, fixture.Everyday, "T009", is(library.Lost), otherSuspect), ui.BoxWarn, take, []string{"T109 has to be checked itself"}, []string{"is safe"}},
		{"the chain of the copy has lost a tape", of(t, fixture.Everyday, "T009", is(library.Lost), halfLost), ui.BoxWarn, take, []string{"The last snapshot may not be complete", "also on T109, but without 2 files."}, []string{"is safe", "had changed"}},
		{"an earlier tape of the copy is suspect", of(t, fixture.Everyday, "T009", is(library.Lost), doubtful), ui.BoxWarn, take, []string{"The last snapshot may not be complete"}, []string{"is safe"}},
		{"older tape", of(t, fixture.Everyday, "T009", is(library.Lost), older), ui.BoxInfo, "", []string{"The next snapshots do not need T009."}, []string{"full copy"}},
		{"is taken", of(t, fixture.Everyday, "T009", is(library.Lost), taking), ui.BoxBad, "", []string{"Job #70 takes a new one.", "See the job"}, []string{"cannot be taken"}},
		{"refused", of(t, fixture.Everyday, "T009", is(library.Lost), refused), ui.BoxBad, "", []string{"It has no date yet.", "A snapshot cannot be taken now: Projects &amp; docs is stopped."}, nil},
	} {
		vm := newRebuild(tt.d, golden.Now)
		page := text(t, Rebuild(vm))
		if tt.name == "failed" || tt.name == "copy has the last" || tt.name == "older tape" {
			golden.Check(t, "snapshots-"+strings.ReplaceAll(tt.name, " ", "-"), Rebuild(vm))
		}
		var offers []string
		for _, a := range vm.Stop.Actions {
			offers = append(offers, a.Label)
			if a.Label == take && (a.URL != routes.CollectionSnapshot("projects-docs") || a.Target != "#recovery-rebuild-T009") {
				t.Errorf("%s: the button is %+v", tt.name, a)
			}
		}
		if got := strings.Join(offers, "|"); got != tt.offers || vm.Stop.Kind != tt.kind {
			t.Errorf("%s: the page offers %q in a box %q", tt.name, got, vm.Stop.Kind)
		}
		for _, want := range tt.has {
			if !strings.Contains(page, strings.ReplaceAll(want, " & ", " &amp; ")) {
				t.Errorf("%s: the page does not say %q", tt.name, want)
			}
		}
		for _, not := range append(tt.hasNot, "Rebuild now", "until the volume is rebuilt") {
			if strings.Contains(page, not) {
				t.Errorf("%s: the page says %q", tt.name, not)
			}
		}
	}
}

// The same files on the NAS are not the same as the snapshots.
func TestLostSnapshots(t *testing.T) {
	onNAS := func(p *app.RecoveryPlan) { p.OnNAS, p.Nowhere, p.Folders = p.Files, catalog.Amount{}, nil }
	all := func(p *app.RecoveryPlan) { alsoOn(0)(p); p.Snapshots.Also = p.Snapshots.On }
	if safe := newLost(of(t, fixture.Everyday, "T009", onNAS), golden.Now).Safe; safe.Kind != ui.BoxWarn || !strings.Contains(safe.Text, "The 3 snapshots on T009 are on no other tape.") {
		t.Errorf("%+v", safe)
	}
	if safe := newLost(of(t, fixture.Everyday, "T009", onNAS, all), golden.Now).Safe; safe.Kind != ui.BoxOk {
		t.Errorf("with another chain: %+v", safe)
	}
	for elsewhere, want := range map[int64]ui.BoxKind{1: ui.BoxWarn, 2: ui.BoxOk} { // of what later tapes of the chain lack
		needed := func(p *app.RecoveryPlan) {
			p.Snapshots.Chain = &library.ChainWithout{Lacks: catalog.Amount{Files: 2}, Elsewhere: catalog.Amount{Files: elsewhere}}
		}
		if safe := newLost(of(t, fixture.Everyday, "T009", onNAS, all, needed), golden.Now).Safe; safe.Kind != want {
			t.Errorf("if another chain has %d of 2 files that the chain lacks: %+v", elsewhere, safe)
		}
	}
	vm := newLost(of(t, fixture.Everyday, "T009"), golden.Now)
	for _, r := range vm.Ask.Reasons {
		if steps := strings.Join(r.Do.Steps, " "); strings.Contains(steps, "rebuil") || strings.Contains(steps, "new tape is") || r.Do.RebuildURL != "" ||
			strings.Contains(steps, "restore what only it has before you mark it, while it still counts.") != (r.Value == "damaged") {
			t.Errorf("%s: %s", r.Value, steps)
		}
	}
	now := newLost(of(t, fixture.Everyday, "T009", is(library.Damaged)), golden.Now).Now
	if strings.Contains(now.Text, "rebuilt") || !slices.Equal(now.Links, []ui.Link{{Label: "What to do now", Href: routes.TapeRebuild("T009")}}) {
		t.Errorf("%+v", now)
	}
}

func TestPageOfSnapshots(t *testing.T) {
	h := handler(&fake{App: fixture.Open(fixture.Everyday)})
	for id, snapshots := range map[string]bool{"T009": true, "T001": false} {
		page := send(h.RebuildPage, http.MethodGet, routes.TapeRebuild(id), id, "").Body.String()
		if strings.Contains(page, "A tape of snapshots is lost or damaged") != snapshots || strings.Contains(page, "puts the volume back together") == snapshots {
			t.Errorf("the title for %s is wrong", id)
		}
	}
}
