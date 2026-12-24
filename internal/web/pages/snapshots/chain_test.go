package snapshots

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// dataOf is what the page has in a scenario.
func dataOf(t *testing.T, s fixture.Scenario) pageData {
	t.Helper()
	a := fixture.Open(s)
	c, err := a.Collection(t.Context(), "projects-docs")
	if err != nil {
		t.Fatal(err)
	}
	d := pageData{collection: c, root: a.RestoreFolders().Original, now: golden.Now}
	var errs [4]error
	d.all, errs[0] = a.Snapshots(t.Context(), c.ID)
	d.tapes, errs[1] = a.Tapes(t.Context())
	d.places, errs[2] = a.Places(t.Context())
	d.trips, errs[3] = a.Trips(t.Context())
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func (d pageData) change(id string, do func(*library.Tape)) {
	do(&d.tapes[slices.IndexFunc(d.tapes, func(t library.Tape) bool { return t.ID == id })])
}

// after is what the page says about the time after the last tape.
func after(vm ChainVM) string {
	return strings.TrimSpace(vm.Pace + " " + vm.NextVolume + " " + vm.Then + " " + vm.Rest)
}

// A chain that has all tapes that it may have.
func TestChainOnThreeTapes(t *testing.T) {
	d := dataOf(t, fixture.LongChain)
	vm := newPage(d)
	if len(vm.Chains) != 1 {
		t.Fatalf("there are %d chains, want one with three tapes", len(vm.Chains))
	}
	chain := vm.Chains[0]
	if chain.Name != "Chain since Mar 31" || chain.Of != "3 of 3 tapes" || len(chain.Tapes) != 3 || chain.Tapes[1].Volume != "Vol. 2 · 5 snapshots" {
		t.Errorf("the chain is %+v", chain)
	}
	if got, want := after(chain), "T011 has room for about 4 more snapshots, roughly 4 months. After that, Vol. 4 begins a new chain with a full copy."; got != want {
		t.Errorf("the page says %q, want %q", got, want)
	}
	var groups []string
	full := 0
	for _, g := range chain.Groups {
		groups = append(groups, g.Tape+" "+g.Needs)
		for _, row := range g.Rows {
			if row.Full {
				full++
			}
		}
	}
	if got, want := strings.Join(groups, "; "), "T011 also needs T009 and T010; T010 also needs T009; T009 needs no other tape"; got != want || full != 1 {
		t.Errorf("the table has %q with %d full copies, want %q with one", got, full, want)
	}
	want := []RiskTapeVM{
		{"T009", "/tapes/T009/lost", "3 of 9 are gone, 6 lack most files"}, {"T010", "/tapes/T010/lost", "6 of 9 lack files"}, {"T011", "/tapes/T011/lost", "1 of 9 lacks files"},
	}
	if vm.Risk.Title != "If one tape is lost" || !slices.Equal(vm.Risk.Tapes, want) {
		t.Errorf("the risk is %+v, want %+v", vm.Risk, want)
	}
	golden.Check(t, "content-chain-on-three-tapes", Content(vm))

	// Without the numbers, nobody knows whether it is most of the files.
	for i := range d.all.Taken {
		d.all.Taken[i].FilesFrom = nil
	}
	if got := newPage(d).Risk.Tapes[0].Text; got != "3 of 9 are gone, 6 lack files" {
		t.Errorf("without the numbers: %q", got)
	}
}

// What comes after the last tape of a chain, in every state of it.
func TestAfterTheLastTape(t *testing.T) {
	set := func(tapes int) func(*pageData) {
		return func(d *pageData) { d.collection.Settings.Snapshot.ChainTapes = tapes }
	}
	for _, tt := range []struct {
		name     string
		do       func(*pageData)
		of, want string
	}{
		{"it goes on", func(d *pageData) {
			set(5)(d)
			d.all.GoesOn, d.all.RoomInChain = true, 14
		}, "3 of 5 tapes", "T011 has room for about 4 more snapshots, roughly 4 months. After that, Vol. 4 goes on with only what changed. Until the next full copy, there is room for about 14 more snapshots, roughly 1 year."},
		{"much room", func(d *pageData) { d.all.Room = 200 }, "3 of 3 tapes", "T011 has room for more than 100 more snapshots. After that, Vol. 4 begins a new chain with a full copy."},
		{"no room", func(d *pageData) { d.all.Room = 0 }, "3 of 3 tapes", "The next snapshot does not fit on T011 any more. For it, Vol. 4 begins a new chain with a full copy."},
		{"full", func(d *pageData) { d.change("T011", func(t *library.Tape) { t.Full = true }) }, "3 of 3 tapes", "Nothing more is written to T011. For the next snapshot, Vol. 4 begins a new chain with a full copy."},
		{"nobody knows", func(d *pageData) { d.all.EachBytes = 0 }, "3 of 3 tapes", ""},
		{"a tape is lost", func(d *pageData) {
			d.change("T010", func(t *library.Tape) { t.Condition = library.Lost })
			d.all.Room, d.all.RoomInChain = 0, 0
		}, "3 of 3 tapes", "This chain has ended, because nobody can rely on T010. For the next snapshot, Vol. 4 begins a new chain with a full copy."},
		{"a check has failed", func(d *pageData) { d.change("T009", func(t *library.Tape) { t.CheckFailedAt = &d.now }) }, "3 of 3 tapes", "This chain has ended, because nobody can rely on T009. For the next snapshot, Vol. 4 begins a new chain with a full copy."},
		{"fewer tapes now", func(d *pageData) {
			set(1)(d)
			d.all.Room, d.all.RoomInChain = 0, 0
		}, "3 tapes", "The settings allow fewer tapes for a chain than this one has. For the next snapshot, Vol. 4 begins a new chain with a full copy."},
	} {
		d := dataOf(t, fixture.LongChain)
		tt.do(&d)
		vm := newPage(d)
		if got := vm.Chains[0]; len(vm.Chains) != 1 || got.Of != tt.of || after(got) != tt.want {
			t.Errorf("%s: %q, and %q, want %q and %q", tt.name, got.Of, after(got), tt.of, tt.want)
		}
		if lost := tt.name == "a tape is lost"; lost != (vm.Chains[0].Tapes[1].Pill == "Lost") || lost != (vm.Risk.Text == "") {
			t.Errorf("%s: the tape says %q, and the risk is %+v", tt.name, vm.Chains[0].Tapes[1].Pill, vm.Risk)
		}
	}

	// One tape so far, of several.
	d := dataOf(t, fixture.Everyday)
	set(2)(&d)
	d.all.GoesOn = true
	if vm := newPage(d); vm.Chains[0].Of != "1 of 2 tapes" || !strings.Contains(after(vm.Chains[0]), "Vol. 2 goes on with only what changed.") || vm.Risk.Title != "One tape holds the whole chain" {
		t.Errorf("a chain that has begun: %+v, %+v", vm.Chains[0], vm.Risk)
	}
}

// The second copy is written later and with other files, so its tapes end at other snapshots.
func TestCopyWithOtherTapes(t *testing.T) {
	c := docs(collection.SnapshotSettings{EveryMonths: 1, Mode: "incremental", ChainTapes: 3})
	c.Copies, c.CopyPlaces = 2, []string{"office"}
	on := func(id string, volume, copy int, used int64, first string) library.Tape {
		tape := tapeWith(id, volume, used, "home")
		if tape.Copy, tape.Chain = copy, first; copy > 1 {
			tape.Place = "office"
		}
		return tape
	}
	in := func(first string, needs ...string) app.InChain { return app.InChain{Chain: first, Needs: needs} }
	taken := func(id int64, tape string, month time.Month, gb int64, full bool, own app.InChain, second app.SnapshotCopy) app.Snapshot {
		s := snapshot(id, tape, month, gb, full)
		s.InChain, s.Copies = own, []app.SnapshotCopy{second}
		return s
	}
	all := app.Snapshots{
		Taken: []app.Snapshot{
			taken(4, "T002", time.November, 300, false, in("T001", "T001"), app.SnapshotCopy{Copy: 2, Tape: "T103", InChain: in("T101", "T101"), SizeBytes: 300e9}),
			taken(3, "T002", time.October, 300, false, in("T001", "T001"), app.SnapshotCopy{Copy: 2, Tape: "T101", InChain: in("T101"), SizeBytes: 90e9}),
			taken(2, "T001", time.September, 300, false, in("T001"), app.SnapshotCopy{Copy: 2, Tape: "T101", InChain: in("T101"), SizeBytes: 300e9, Lacks: 4}),
			taken(1, "T001", time.August, 600, true, in("T001"), app.SnapshotCopy{Copy: 2, Tape: "T101", InChain: in("T101"), Full: true, SizeBytes: 600e9}),
		},
		EachBytes: 300e9, Room: 1, RoomInChain: 4, GoesOn: true,
	}
	tapes := []library.Tape{on("T001", 1, 1, 900, "T001"), on("T002", 2, 1, 600, "T001"), on("T101", 1, 2, 990, "T101"), on("T103", 3, 2, 300, "T101")}
	vm := page(c, all, tapes, "")
	var got []string
	for _, chain := range vm.Chains {
		for _, g := range chain.Groups {
			got = append(got, strings.TrimSpace(chain.Copy+" "+g.Tape+" "+g.Needs+" "+strings.Repeat("|", len(g.Rows))))
		}
	}
	want := "T002 also needs T001 ||; T001 needs no other tape ||; copy 2 T103 also needs T101 |; copy 2 T101 needs no other tape |||"
	if strings.Join(got, "; ") != want {
		t.Errorf("the chains are %q, want %q", strings.Join(got, "; "), want)
	}
	if vm.Chains[0].Pace == "" || vm.Chains[1].Pace != "" || vm.Chains[1].Of != "2 tapes" || vm.Risk.Text != "" {
		t.Errorf("only the first chain gets the next snapshot: %+v, %+v", vm.Chains, vm.Risk)
	}
	golden.Check(t, "content-copy-with-other-tapes", Content(vm))

	// The first copy of two snapshots is not whole any more, and so not that of the others on this chain.
	tapes[0].Condition = library.Lost
	if vm := page(c, all, tapes, ""); vm.Risk.Title != "Some snapshots have only one copy" || !strings.HasPrefix(vm.Risk.Text, "This is true for 4 snapshots, on T101, T103.") {
		t.Errorf("without T001: %+v", vm.Risk)
	}
}

func TestNeedsOf(t *testing.T) {
	for want, needs := range map[string][][]string{
		"needs no other tape":            {nil, nil},
		"also needs T001 and T002":       {{"T001", "T002"}, {"T001", "T002"}},
		"also needs T001, and some T002": {{"T001", "T002"}, {"T001"}},
		"some also need T001":            {{"T001"}, nil},
		"also needs T001, T002 and T003": {{"T001", "T002", "T003"}},
	} {
		var on []onTape
		for _, n := range needs {
			on = append(on, onTape{Snapshot: app.Snapshot{InChain: app.InChain{Needs: n}}})
		}
		if got := needsOf(on); got != want {
			t.Errorf("%v: %q, want %q", needs, got, want)
		}
	}
}

// The form names the tapes that the restore asks for, and those that it does not need.
func TestRestoreFromAChain(t *testing.T) {
	const film = "&path=%2Fstorage%2Fprojects%2Fholiday-film"
	for query, want := range map[string][]string{
		"as_of=2026-11-30T01:00:00Z" + film: {"Restore · insert T009, then T011", "Nothing in it is on T010."},
		"as_of=2026-11-30T01:00:00Z":        {"Restore · insert 3 tapes"},
		"as_of=2026-05-30T00:00:00Z" + film: {"Restore · insert T009"},
	} {
		rec := get(t, fixture.Open(fixture.LongChain), "projects-docs/snapshots/restore?"+query)
		body := rec.Body.String()
		for _, w := range want {
			if rec.Code != http.StatusOK || !strings.Contains(body, w) {
				t.Errorf("%s: %d, without %q: %s", query, rec.Code, w, body)
			}
		}
		if len(want) == 1 && strings.Contains(body, "Nothing in it") {
			t.Errorf("%s names tapes that the snapshot does not need, or all: %s", query, body)
		}
	}
	// Part of it is on a tape of another chain, which can have the files of T010 too.
	s := app.Snapshot{Tape: "T011", InChain: app.InChain{Needs: []string{"T009", "T010"}}}
	if got := without(s, []collection.OnTapes{{Tape: library.Tape{ID: "T009"}}, {Tape: library.Tape{ID: "T111"}}}); got != "" {
		t.Errorf("with another chain: %q", got)
	}
}
