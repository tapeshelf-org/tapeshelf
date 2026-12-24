package collections

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// large is a collection of 1,300 GB in which 30 GB change between two snapshots: the case that the owner has asked
// about, and that of the mockup.
type large struct {
	stored  int      // tapes for a chain
	tapes   []string // of the newest one, of which the last one is full
	full    int64    // in GB, 1,300 if it is 0
	new     tape.Generation
	unknown bool // how much changes
	room    bool // on the last tape
}

func (l large) outlook(set collection.Changes, more catalog.Amount) (*collection.ChainOutlook, error) {
	if l.full == 0 {
		l.full = 1300
	}
	each := &catalog.Amount{Files: 300, Bytes: 30 * gb}
	if l.unknown {
		each = nil
	}
	o, err := collection.OutlookOf(collection.SnapshotSettings{EveryMonths: 3, Mode: "incremental", ChainTapes: l.stored}, 1, set, l.new, catalog.Amount{Files: 40_000 + more.Files, Bytes: l.full*gb + more.Bytes}, each)
	if err != nil || len(l.tapes) == 0 {
		return o, err
	}
	next := func(tapes int) *collection.ChainNext {
		switch {
		case l.room && tapes >= len(l.tapes):
			return &collection.ChainNext{Amount: *each}
		case tapes > len(l.tapes):
			return &collection.ChainNext{Amount: *each, NewTape: true}
		}
		return &collection.ChainNext{Amount: o.Full, NewTape: true, NewChain: true}
	}
	o.Stored, o.Tapes, o.Next, o.NextStored = l.stored, l.tapes, next(o.Chosen.Tapes), next(l.stored)
	return o, nil
}

func (l large) app() *recorder {
	a := newRecorder()
	a.outlook = l.outlook
	a.change = func(c *collection.Collection) {
		if c.Settings.Snapshot != nil {
			s := *c.Settings.Snapshot
			s.ChainTapes = l.stored
			c.Settings.Snapshot = &s
		}
	}
	return a
}

func htmlOf(t *testing.T, c templ.Component) string {
	t.Helper()
	var html strings.Builder
	if err := c.Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	return html.String()
}

// chainWith returns the part of the settings with the number of tapes after a change of the form.
func chainWith(t *testing.T, a settingsApp, code int, v url.Values) string {
	t.Helper()
	rec := ask(settingsHandler(a).Chain, "GET", "/collections/{id}/chain", routes.CollectionChain("projects-docs")+"?"+v.Encode(), nil)
	if rec.Code != code {
		t.Errorf("%v: status %d, want %d: %s", v, rec.Code, code, rec.Body)
	}
	return rec.Body.String()
}

// The settings as in the mockup CollectionEditSnapshot: stored with two tapes, and changes of the number.
func TestSettingsOfAChain(t *testing.T) {
	one, two := large{stored: 1, tapes: []string{"T009"}, new: 5}, large{stored: 2, tapes: []string{"T009", "T010"}, new: 5}
	two.room = true
	golden.Check(t, "settings-chain", templ.Raw(settingsPage(t, two.app(), "projects-docs")))
	higher := chainWith(t, one.app(), 200, url.Values{fieldChain: {"2"}})
	golden.Check(t, "chain-higher", templ.Raw(higher))
	lower := chainWith(t, two.app(), 200, url.Values{fieldChain: {"1"}})
	golden.Check(t, "chain-lower", templ.Raw(lower))

	const (
		begins = "<b>The next snapshot begins a new chain</b> with a full copy, about 1.30 TB, on a new tape. The snapshots on "
		helps  = "What helps: "
	)
	full := two
	full.room = false
	long := large{stored: 4, tapes: []string{"T009", "T010", "T011"}, new: 5, room: true}
	for _, tt := range []struct {
		name  string
		l     large
		v     url.Values
		has   []string
		hasnt []string
	}{
		{"nothing is changed", one, nil, []string{"<td>every year</td><td>up to 4 snapshots</td>", helps + "more tapes for a chain, a longer time between snapshots, two collections or a larger tape.", "After 4 snapshots, the next one is a full copy on a new tape."}, []string{"The next snapshot"}},
		{"a higher number", one, url.Values{fieldChain: {"2"}}, []string{"The next snapshot, on Dec 30, continues the chain on a new tape: <b>about 30 GB instead of 1.30 TB.</b>", "<td>every 12 years</td><td>up to 51 snapshots</td>"}, []string{begins, helps}},
		{"a number with a row of its own", one, url.Values{fieldChain: {"12"}}, []string{">12 tapes", "3 tapes", "more than 100 snapshots"}, []string{"4 tapes"}},
		{"a higher number while there is room", two, url.Values{fieldChain: {"3"}}, []string{"The chain on T010 goes on on a new tape when T010 is full."}, []string{begins, "instead of"}},
		{"a lower number", two, url.Values{fieldChain: {"1"}}, []string{begins + "T009 and T010 stay as they are.", "box--warn"}, []string{helps}},
		{"a lower one, and the chain ends anyway", full, url.Values{fieldChain: {"1"}}, nil, []string{begins}},
		{"three tapes", long, url.Values{fieldChain: {"2"}}, []string{begins + "T009, T010 and T011 stay"}, nil},
		{"lower, and long enough", long, url.Values{fieldChain: {"5"}}, nil, []string{begins, "instead of"}},
		{"every month", one, url.Values{fieldEvery: {"1"}}, []string{"<td>every 4 months</td>"}, nil},
		{"every half a year", one, url.Values{fieldEvery: {"6"}}, []string{"<td>every 2 years</td>", helps + "more tapes for a chain, two collections or"}, nil},
		{"two copies", one, url.Values{fieldCopies: {"2"}}, []string{"<td>2 every year</td>", "LTO-5 tapes and 2 copies."}, nil},
		{"everything each time", one, url.Values{fieldMode: {"full"}}, []string{"Every snapshot is a full copy"}, []string{"<table", helps}},
		{"another tape", large{stored: 1, new: 7}, nil, []string{"LTO-7 tapes and 1 copy.", "more than 100 snapshots"}, []string{helps}},
		{"no drive", large{stored: 1}, nil, []string{"No drive writes new tapes yet, so this is counted with LTO-5 tapes of 1.5 TB, and 1 copy.", "every year"}, nil},
		{"nobody knows what changes", large{stored: 1, new: 5, unknown: true}, nil, []string{"is known after the first snapshots.", "<td>120 GB</td>", "<td>1.5 TB</td>", "leaves about 120 GB for changes on one LTO-5 tape. " + helps}, []string{"One lost tape damages", "every year", "added about"}},
		{"too large", large{stored: 1, new: 5, full: 5000}, nil, []string{"<b>A full copy doesn&#39;t fit on one tape, so no snapshot can be taken.</b> It is 5.00 TB, and one LTO-5 tape has room for about 1.42 TB. " + helps + "fewer folders, two collections or a larger tape, from LTO-7 on."}, []string{"<table", "Archive"}},
	} {
		html := chainWith(t, tt.l.app(), 200, tt.v)
		flat := strings.ReplaceAll(html, "</td> <td>", "</td><td>")
		for _, want := range tt.has {
			if !strings.Contains(flat, want) {
				t.Errorf("%s: want %q in\n%s", tt.name, want, flat)
			}
		}
		for _, wrong := range tt.hasnt {
			if strings.Contains(flat, wrong) {
				t.Errorf("%s: %q does not belong in\n%s", tt.name, wrong, flat)
			}
		}
	}
	for _, typed := range []string{"0", "33", "abc"} {
		html := chainWith(t, one.app(), http.StatusBadRequest, url.Values{fieldChain: {typed}})
		if !strings.Contains(html, "Tapes for a chain must be a whole number from 1 to 32.") || !strings.Contains(html, `value="`+typed+`"`) || strings.Contains(html, "<table") {
			t.Errorf("%q: %s", typed, html)
		}
	}
}

// A collection that is no snapshot collection has nothing to say about chains, and one that can still become one
// says it for that case.
func TestChainOfOtherKinds(t *testing.T) {
	a := newRecorder()
	a.outlook = func(collection.Changes, catalog.Amount) (*collection.ChainOutlook, error) {
		t.Error("a collection that stays an archive asks for its chains")
		return nil, nil
	}
	settingsPage(t, a, "ps5")
	a.App, a.outlook = fixture.Open(fixture.FreshInstall), large{stored: 1, new: 5, full: 5000}.outlook
	if page := settingsPage(t, a, "ps5"); !strings.Contains(page, "two collections, the kind Archive or a larger tape, from LTO-7 on.") {
		t.Errorf("the page is\n%s", page)
	}
}

// New collection says before anything is stored that no tape has room for a full copy, or hardly.
func TestChainOfANewCollection(t *testing.T) {
	a := freshApp()
	v := typed() // 300 GB
	for _, tt := range []struct {
		name  string
		l     large
		kind  string
		tapes string
		has   string
	}{
		{"nearly as large as a tape", large{stored: 1, new: 5, full: 1000, unknown: true}, "snapshot", "1", "<b>A full copy fills most of a tape.</b> It is 1.30 TB and leaves about 110 GB for changes on one LTO-5 tape. What helps: more tapes for a chain (in “More settings”),"},
		{"with a second tape", large{stored: 1, new: 5, full: 1000, unknown: true}, "snapshot", "2", "is known after the first snapshots"},
		{"too large", large{stored: 1, new: 5, full: 3000, unknown: true}, "snapshot", "1", "It is 3.30 TB, and one LTO-5 tape has room for about 1.42 TB. What helps: fewer folders, two collections, the kind Archive or"},
		{"too large without a drive", large{stored: 1, full: 3000, unknown: true}, "snapshot", "1", "No drive writes new tapes yet, so this is counted with LTO-5. What helps:"},
		{"an archive", large{stored: 1, new: 5, full: 3000, unknown: true}, "archive", "1", ""},
	} {
		a.outlook = tt.l.outlook
		v.Set(fieldKind, tt.kind)
		v.Set(fieldChain, tt.tapes)
		vm := chosenWith(t, a, v)
		html := htmlOf(t, Chosen(vm))
		if tt.has == "" && (vm.Warning != nil || strings.Contains(html, "What helps")) || !strings.Contains(html, tt.has) {
			t.Errorf("%s: want %q in\n%s", tt.name, tt.has, html)
		}
		if tt.has != "" && vm.Warning != nil && strings.Count(html, templ.EscapeString(vm.Warning.Strong)) != 2 {
			t.Errorf("%s: the warning is not above the button as well", tt.name)
		}
		if vm.Action.Disabled {
			t.Errorf("%s: the button does nothing", tt.name)
		}
	}
	v.Set(fieldKind, "snapshot")
	v.Set(fieldChain, "33")
	if vm := chosenWith(t, a, v); vm.Warning != nil || vm.New.Chain.Rows != nil || vm.New.Chain.Tapes.Value != "33" {
		t.Errorf("33 tapes: %+v", vm.New.Chain)
	}
	// A folder that nobody has counted is not nothing.
	v.Set(fieldChain, "1")
	v[fieldFolder] = append(v[fieldFolder], "/storage/cloud")
	a.outlook = large{stored: 1, new: 5, full: 1000, unknown: true}.outlook
	info, err := a.FoldersInfo(t.Context(), newFolders(foldersOf(v), true))
	if err != nil {
		t.Fatal(err)
	}
	for i := range info.Folders {
		if i > 0 {
			info.Folders[i].Amount = nil
		}
	}
	vm := newChosen(v, knownFolders{info: info, guesses: &collection.Suggestions{}}, problem{})
	if err := chooser(a).chainOfNew(t.Context(), &vm, knownFolders{info: info}); err != nil || vm.Warning != nil || vm.New.Chain.Text == "" || vm.New.Chain.Rows != nil {
		t.Errorf("with a folder that was not counted: %v, %+v", err, vm.New.Chain)
	}
}

// The same dialog adds folders to a collection of snapshots, which can become too large for a tape.
func TestChainOfMoreFolders(t *testing.T) {
	a := &chooserApp{recorder: large{stored: 1, new: 5, full: 1200}.app()}
	for to, want := range map[string]string{"projects-docs": "It is 1.50 TB, and one LTO-5 tape has room for about 1.42 TB. What helps: fewer folders, two collections or a larger tape, from LTO-6 on.", "ps5": ""} {
		vm := chosenWith(t, a, url.Values{fieldFor: {to}, fieldFolder: {"/storage/home/shared"}})
		html := htmlOf(t, Chosen(vm))
		if want == "" && vm.Warning != nil || !strings.Contains(html, want) {
			t.Errorf("%s: want %q in\n%s", to, want, html)
		}
	}
}
