package recovery

import (
	"fmt"
	"html"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// withCopy adds a second chain on T109 and T110 that has everything.
func withCopy(p *app.RecoveryPlan) {
	one := func(id string) library.Tape {
		return library.Tape{ID: id, Collection: p.Tape.Collection, Copy: 2, Condition: library.OK, State: library.StateFull, Chain: "T109"}
	}
	c := *p.Snapshots.Chain
	c.Elsewhere, c.Snapshots = c.Lacks, slices.Clone(c.Snapshots)
	for i := range c.Snapshots {
		c.Snapshots[i].Elsewhere = c.Snapshots[i].Lacks
	}
	p.Snapshots.Chain, p.Snapshots.Also, p.Snapshots.Tapes = &c, p.Snapshots.On, []library.Tape{one("T109"), one("T110")}
	p.Snapshots.Newest = append(slices.Clone(p.Snapshots.Newest), library.SnapshotTape{Tape: one("T110")})
	p.Others = []library.OtherTape{{Tape: one("T109"), Amount: p.Nowhere}}
	p.OnTapes, p.Nowhere, p.Folders = p.Nowhere, catalog.Amount{}, nil
}

// plain is the text of some HTML in one line.
func plain(s string) string {
	var b strings.Builder
	in := false
	for _, r := range html.UnescapeString(s) {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
			b.WriteRune(' ')
		case !in:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Without a tape of a chain on several tapes, the page speaks about all of its snapshots, with the numbers of the
// library. The first tape is a case of its own.
func TestLostTapeOfAChain(t *testing.T) {
	const next = "The next snapshot is a full copy on a new tape, on Dec 30 or when you take one now. Until then, only your NAS is sure to have your folders."
	for _, tt := range []struct {
		name, tape string
		copy       bool
		kind       ui.BoxKind
		title      string
		says       []string // with those that are for "Lost"
		rows       string
	}{
		{"first", "T009", false, ui.BoxBad, "Without T009, 3 of the 9 snapshots are gone, and 6 lack most of their files.",
			[]string{"7,118 files (1.20 TB) exist nowhere else.", "Mar 31 to May 30, on T009.", "Keep T010 and T011. What is left of the older snapshots is on them.", next},
			"Whole none|Lack most of their files 6 snapshots|Gone 3 snapshots"},
		{"middle", "T010", false, ui.BoxBad, "Without T010, 6 of the 9 snapshots lack files.",
			[]string{"2,833 files (508 GB) exist nowhere else.", "tape 2 of 3 of its chain", "Jun 30 to Nov 30, on T010 and T011. The rest of each one still comes back.", "Keep T009 and T011. The older snapshots still need them.", "End this chain. " + next},
			"Whole 3 snapshots|Lack files 6 snapshots|Gone none"},
		{"last", "T011", false, ui.BoxBad, "Without T011, 1 of the 9 snapshots lacks files.",
			[]string{"411 files (70 GB) exist nowhere else.", "Nov 30, on T011.", "Keep T009 and T010.", next},
			"Whole 8 snapshots|Lack files 1 snapshot|Gone none"},
		{"first", "T009", true, ui.BoxOk, "Without T009, every snapshot is still whole.",
			[]string{"Every file also exists somewhere else. 9 come back only with the files of another chain.", "End this chain. The last snapshot is also on T110. The next one begins a new chain with a full copy on a new tape, on Dec 30 or when you take one now."},
			"Whole none|Whole on another chain 9 snapshots|Lack files none|Gone none"},
		{"middle", "T010", true, ui.BoxOk, "Without T010, every snapshot is still whole.",
			[]string{"6 come back only with the files of another chain."},
			"Whole 3 snapshots|Whole on another chain 6 snapshots|Lack files none|Gone none"},
		{"last", "T011", true, ui.BoxOk, "Without T011, every snapshot is still whole.",
			[]string{"1 comes back only with the files of another chain."},
			"Whole 8 snapshots|Whole on another chain 1 snapshot|Lack files none|Gone none"},
	} {
		name, d := tt.name, of(t, fixture.LongChain, tt.tape)
		if tt.copy {
			name, d = name+"-with-copy-2", of(t, fixture.LongChain, tt.tape, withCopy)
			d.collection.Copies = 2
		}
		vm := newLost(d, golden.Now)
		page := plain(text(t, Lost(vm)))
		if vm.Safe.Kind != tt.kind || vm.Safe.Title != tt.title {
			t.Errorf("%s: the box %q says %q, want %q", name, vm.Safe.Kind, vm.Safe.Title, tt.title)
		}
		for _, want := range tt.says {
			if !strings.Contains(page, want) {
				t.Errorf("%s: the page does not say %q: %s", name, want, page)
			}
		}
		for _, not := range []string{"do not need", "comes back if it turns up", "on no other tape"} {
			if strings.Contains(page, not) {
				t.Errorf("%s: the page says %q", name, not)
			}
		}
		if strings.Contains(page, "only your NAS") == tt.copy {
			t.Errorf("%s: the page says the wrong thing about the NAS: %s", name, page)
		}
		var rows []string
		for _, r := range vm.Chain.Rows {
			rows = append(rows, r.Title+" "+r.Amount)
		}
		if got := strings.Join(rows, "|"); got != tt.rows {
			t.Errorf("%s: the rows are %q, want %q", name, got, tt.rows)
		}
		golden.Check(t, "chain-"+name, Lost(vm))

		// What the page says now follows from the numbers of the library, with every other chain apart.
		c := d.plan.Snapshots.Chain
		whole, lacking, gone := c.Count()
		stop := newRebuild(of(t, fixture.LongChain, tt.tape, is(library.Lost)), golden.Now).Stop
		if tt.copy {
			stop = newRebuild(of(t, fixture.LongChain, tt.tape, is(library.Lost), withCopy), golden.Now).Stop
		}
		for n, are := range map[int]string{whole: "whole", lacking: "lack", gone: "gone"} {
			if n > 0 && !strings.Contains(stop.Text, fmt.Sprintf("%s on ", snapshots(n))) {
				t.Errorf("%s: %q does not say that %d are %s", name, stop.Text, n, are)
			}
		}
		if want := "This chain then lacks " + amount(c.Lacks) + "."; !strings.Contains(stop.Text, want) || strings.Contains(stop.Text, "Another chain has all of them.") != tt.copy {
			t.Errorf("%s: %q, want %q", name, stop.Text, want)
		}
		if safe := stop.Kind == ui.BoxInfo; safe != tt.copy || len(stop.Actions) != 1 || stop.Actions[0].Label != "Take a snapshot now" {
			t.Errorf("%s: %+v", name, stop)
		}
	}
}

// What else can be so with such a tape.
func TestTapeOfAChainInOtherStates(t *testing.T) {
	step := func(d data, is library.Condition) string {
		for _, r := range newLost(d, golden.Now).Ask.Reasons {
			if r.Value == string(is) {
				return strings.Join(r.Do.Steps, " ")
			}
		}
		return ""
	}
	ended := func(p *app.RecoveryPlan) { withCopy(p); p.Snapshots.Begins = false }
	taking := func(p *app.RecoveryPlan) {
		p.Again = &app.SnapshotAgain{Job: &job.Job{ID: 70}, Refused: "Job 70 takes one."}
	}
	refused := func(p *app.RecoveryPlan) { p.Again.Refused = "It is stopped." }
	noDate := func(p *app.RecoveryPlan) { p.Again = &app.SnapshotAgain{} }
	partly := func(p *app.RecoveryPlan) { // another chain lacks one file of each
		withCopy(p)
		for i := range p.Snapshots.Chain.Snapshots {
			p.Snapshots.Chain.Snapshots[i].Elsewhere = max(0, p.Snapshots.Chain.Snapshots[i].Elsewhere-1)
		}
		p.Snapshots.Chain.Elsewhere.Files--
	}
	doubtful := func(p *app.RecoveryPlan) { withCopy(p); p.Snapshots.Newest[len(p.Snapshots.Newest)-1].Doubtful = true }
	for _, tt := range []struct {
		name string
		is   library.Condition
		d    data
		want string
		not  string
	}{
		{"damaged", library.Damaged, of(t, fixture.LongChain, "T010"), "Only T010 has 2,833 files. If it still reads, restore what only it has before you mark it, while it still counts. End this chain.", ""},
		{"damaged, by hand", library.Damaged, of(t, fixture.LongChain, "T010"), "copied from it by hand", ""},
		{"destroyed", library.Destroyed, of(t, fixture.LongChain, "T010"), "What only this tape had is gone, as far as your NAS does not have it.", ""},
		{"destroyed, with a copy", library.Destroyed, of(t, fixture.LongChain, "T010", withCopy), "End this chain.", "What only this tape had is gone"},
		{"lost before", library.Destroyed, of(t, fixture.LongChain, "T010", is(library.Lost)), "This chain has ended. The next snapshot is a full copy", "End this chain"},
		{"a new chain has begun", library.Lost, of(t, fixture.LongChain, "T010", ended), "This chain had ended before, and a new one has begun. The next snapshots do not need T010.", "full copy"},
		{"a job takes one", library.Lost, of(t, fixture.LongChain, "T010", taking), "End this chain. Job #70 takes a new one.", "when you take one"},
		{"nobody can take one", library.Lost, of(t, fixture.LongChain, "T010", refused), "a full copy on a new tape, on Dec 30. Until then", "when you take one"},
		{"no date", library.Lost, of(t, fixture.LongChain, "T010", noDate), "a full copy on a new tape, when you take one. It has no date yet.", ""},
		{"packed for a trip", library.Lost, goesTo(of(t, fixture.LongChain, "T010", packed), "family-house"), "The trip to Family house does not wait for T010.", ""},
	} {
		if got := step(tt.d, tt.is); !strings.Contains(got, tt.want) || tt.not != "" && strings.Contains(got, tt.not) {
			t.Errorf("%s: the steps are %q, want %q and not %q", tt.name, got, tt.want, tt.not)
		}
	}

	vm := newLost(of(t, fixture.LongChain, "T010", partly), golden.Now)
	if vm.Safe.Kind != ui.BoxWarn || vm.Safe.Title != "Without T010, 6 of the 9 snapshots lack files." || !strings.Contains(vm.Chain.Rows[1].Note, "Another chain has some of what is missing.") {
		t.Errorf("if another chain lacks files too: %+v, %+v", vm.Safe, vm.Chain.Rows)
	}
	if vm = newLost(of(t, fixture.LongChain, "T010", doubtful), golden.Now); vm.Safe.Kind != ui.BoxWarn {
		t.Errorf("if nobody knows whether the other chain can be read: %+v", vm.Safe)
	}

	// All files of the first tape are on the NAS, but not the snapshots.
	onNAS := func(p *app.RecoveryPlan) { p.OnNAS, p.Nowhere, p.Folders = p.Files, catalog.Amount{}, nil }
	if safe := newLost(of(t, fixture.LongChain, "T010", onNAS), golden.Now).Safe; safe.Kind != ui.BoxWarn || safe.Text != "Every file also exists somewhere else." {
		t.Errorf("with all files on the NAS: %+v", safe)
	}

	// A check that has failed.
	stop := newRebuild(of(t, fixture.LongChain, "T010", suspect), golden.Now).Stop
	if stop.Kind != ui.BoxBad || stop.Title != "Your folders are not safe on a tape now" || !strings.Contains(stop.Text, "Restore what you need from T010 now, while it still reads.") || strings.Contains(stop.Text, "do not need") {
		t.Errorf("a suspect one: %+v", stop)
	}
	// There is a new chain, so nothing helps, and nothing has to.
	stop = newRebuild(of(t, fixture.LongChain, "T010", ended, is(library.Lost)), golden.Now).Stop
	if stop.Kind != ui.BoxInfo || len(stop.Actions) != 0 || !strings.Contains(stop.Text, "The next snapshots do not need T010.") {
		t.Errorf("after a new chain has begun: %+v", stop)
	}
}

// Snapshots that lack files can have whole ones between them.
func TestWhenSnapshotsWereTaken(t *testing.T) {
	c := of(t, fixture.LongChain, "T010").plan.Snapshots.Chain
	for want, of := range map[string][]library.SnapshotWithout{
		"Mar 31 to May 30, on T009":                    c.Snapshots[:3],
		"May 30 to Jun 30, on T009 and T010":           c.Snapshots[2:4],
		"Nov 30, on T011":                              c.Snapshots[8:],
		"Some from Mar 31 to Nov 30, on T009 and T011": {c.Snapshots[0], c.Snapshots[8]},
	} {
		if got := when(c, of, golden.Now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
