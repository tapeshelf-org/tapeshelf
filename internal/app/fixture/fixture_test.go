package fixture

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
)

// TestNothingRefersToWhatIsNotThere looks for tapes, collections, places, drives and
// jobs that are mentioned and do not exist.
func TestNothingRefersToWhatIsNotThere(t *testing.T) {
	for _, s := range Scenarios {
		for _, problem := range problems(t.Context(), Open(s)) {
			t.Errorf("%s: %s", s, problem)
		}
	}
}

func problems(ctx context.Context, a *App) (found []string) {
	report := func(format string, args ...any) { found = append(found, fmt.Sprintf(format, args...)) }
	tapes, promised, places, collections, jobs := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[int64]bool{}
	for _, p := range a.home.places {
		places[p.ID] = true
	}
	for _, c := range a.home.collections {
		collections[c.ID] = true
		if !slices.Contains(label.Colours(), c.Colour) {
			report("the collection %s has the colour %q, which does not exist", c.ID, c.Colour)
		}
		if sum := folderSizes(c.Collection); sum != c.Statistics.Bytes && c.Kind != collection.Snapshot {
			report("the folders of %s have %d bytes, but the collection has %d", c.ID, sum, c.Statistics.Bytes)
		}
	}
	for _, p := range a.home.promised {
		if promised[p.tape] {
			report("two jobs are going to write %s", p.tape)
		}
		promised[p.tape] = true
	}
	for _, t := range a.home.tapes {
		if tapes[t.ID] || promised[t.ID] {
			report("there are two tapes %s", t.ID)
		}
		tapes[t.ID] = true
		if !places[t.Place] {
			report("%s is at %q, which does not exist", t.ID, t.Place)
		}
		if !collections[t.Collection] {
			report("%s belongs to the collection %q, which does not exist", t.ID, t.Collection)
		}
		if t.Usage.Used() < 0 || t.Usage.Free < 0 {
			report("%s has more on it than it can hold: %+v", t.ID, t.Usage)
		}
	}
	exists := func(tape string) bool { return tapes[tape] || promised[tape] }

	last := 0
	for _, j := range a.home.jobs {
		jobs[j.ID] = true
		if j.Collection != "" && !collections[j.Collection] {
			report("job %d is for the collection %q, which does not exist", j.ID, j.Collection)
		}
		for _, id := range j.Tapes {
			if !exists(id) {
				report("job %d uses the tape %s, which does not exist", j.ID, id)
			}
		}
		if _, err := a.Drive(j.Drive); j.Drive != "" && err != nil {
			report("job %d uses the drive %s, which does not exist", j.ID, j.Drive)
		}
		if j.Position > 0 {
			if j.Position != last+1 {
				report("job %d has the position %d after %d", j.ID, j.Position, last)
			}
			last = j.Position
		}
	}
	for _, p := range a.home.promised {
		if !jobs[p.job] {
			report("%s is for job %d, which does not exist", p.tape, p.job)
		}
	}
	for _, d := range a.home.drives {
		if d.Job != 0 && !jobs[d.Job] {
			report("the drive %s works for job %d, which does not exist", d.Serial, d.Job)
		}
		if d.Loaded != nil && !d.Loaded.Foreign && !tapes[d.Loaded.Tape] {
			report("the drive %s has the tape %s, which does not exist", d.Serial, d.Loaded.Tape)
		}
	}
	for _, trip := range a.home.trips {
		if !places[trip.From] || !places[trip.To] {
			report("trip %d goes from %q to %q", trip.ID, trip.From, trip.To)
		}
		for _, one := range trip.Tapes {
			if !exists(one.Tape) {
				report("trip %d takes the tape %s, which does not exist", trip.ID, one.Tape)
			}
			if one.Ready != tapes[one.Tape] {
				report("trip %d says that ready is %t for %s", trip.ID, one.Ready, one.Tape)
			}
			if t, err := a.Tape(ctx, one.Tape); trip.State == library.TripArrived && err == nil && t.Place != trip.To {
				report("trip %d took %s to %s, but the tape is at %s", trip.ID, one.Tape, trip.To, t.Place)
			}
		}
	}

	// Every tape is in exactly one volume.
	for _, c := range a.home.collections {
		volumes, err := a.Volumes(ctx, c.ID)
		if err != nil {
			report("%v", err)
		}
		for _, v := range volumes {
			for _, one := range v.Copies {
				if one.Tape == "" {
					continue
				}
				if !exists(one.Tape) {
					report("%s Vol. %d has the tape %s a second time, or it does not exist", c.ID, v.Number, one.Tape)
				}
				delete(tapes, one.Tape)
				delete(promised, one.Tape)
			}
		}
	}
	for _, left := range []map[string]bool{tapes, promised} {
		for id := range left {
			report("%s is in no volume", id)
		}
	}
	return found
}

func folderSizes(c collection.Collection) (sum int64) {
	for _, f := range c.Folders {
		if f.Size != nil { // otherwise a scan looks into it now
			sum += *f.Size
		}
	}
	return sum
}

func TestDeliberateContradictionsAreFound(t *testing.T) {
	tests := []struct {
		want string
		do   func(h *household)
	}{
		{"T099, which does not exist", func(h *household) { h.jobs[0].Tapes = []string{"T099"} }},
		{"two tapes T002", func(h *household) { h.tape("T001").ID = "T002" }},
		{`at "cellar"`, func(h *household) { h.tape("T001").Place = "cellar" }},
		{"T001 is in no volume", func(h *household) { h.tape("T001").Volume = 9 }},
		{"two jobs are going to write T010", func(h *household) { h.promised[1].tape = "T010" }},
		{"trip 2 takes the tape T107", func(h *household) { h.trips[0].Tapes[0].Tape = "T107" }},
		{"trip 1 took T101 to family-house, but", func(h *household) { h.tape("T101").Place = home }},
		{"works for job 58000", func(h *household) { h.drives[0].Job = 58000 }},
		{"position 2 after 0", func(h *household) { h.jobs = slices.Delete(h.jobs, 1, 2) }},
		{"the folders of ps5", func(h *household) { h.collection(ps5).Folders[0].Size = new(int64) }},
	}
	for _, tt := range tests {
		a := Open(Everyday)
		tt.do(a.home)
		if got := strings.Join(problems(t.Context(), a), "\n"); !strings.Contains(got, tt.want) {
			t.Errorf("found %q, want %q", got, tt.want)
		}
	}
}

// TestTotals has the numbers that the mockups of Overview show, 08-Home and
// 07-FirstDay.
func TestTotals(t *testing.T) {
	tests := map[Scenario]Totals{
		Everyday: {
			Volumes: 9, Copies: 2, OnTape: 11_801 * gb, Waiting: 1_305 * gb, WaitingIn: 5, NewVolumes: 2,
			OneCopy: 7, ShouldHaveMore: 3, BlankTapes: app.BlankTapes{Blank: 3, Planned: 3, ForCopies: 1, ToBuy: 1},
			OnlyAtHome: 8_891 * gb, OnlyAtHomeVolumes: 7, Later: 38 * gb,
		},
		FreshInstall: {
			Begun: 1, Waiting: 12_896 * gb, WaitingIn: 6, NewVolumes: 10, BlankTapes: app.BlankTapes{Blank: 5, Planned: 10, ToBuy: 5},
		},
	}
	first := tests[FreshInstall]
	first.Begun, first.NewVolumes, first.Blank, first.Planned = 0, 11, 6, 11
	tests[UsedTape] = first
	// A drive on another computer changes no number.
	tests[Migration], tests[AnotherComputer], tests[ComputerOff] = tests[Everyday], tests[Everyday], tests[Everyday]
	for s, want := range tests {
		if got := Open(s).Totals(); got != want {
			t.Errorf("%s: %+v\nwant %+v", s, got, want)
		}
	}
}

// TestCollections has the numbers on the mockup of Collections.
func TestCollections(t *testing.T) {
	type numbers struct{ items, files, gigabytes, waiting, later int64 }
	want := map[string]numbers{
		ps5: {214, 19_424, 4_196, 96, 0}, ps4: {341, 352, 2_938, 0, 38}, retro: {2046, 413_125, 2_100, 630, 0},
		photos: {217, 48_211, 3_024, 74, 0}, family: {6519, 6519, 474, 474, 0}, docs: {0, 22_240, 322, 31, 0},
	}
	all, err := Open(Everyday).Collections(t.Context())
	if err != nil || len(all) != len(want) {
		t.Fatalf("there are %d collections, %v", len(all), err)
	}
	for _, c := range all {
		s := c.Statistics
		if got := (numbers{s.Items, s.Files, s.Bytes / gb, s.WaitingBytes / gb, s.LaterBytes / gb}); got != want[c.ID] {
			t.Errorf("%s: %v, want %v", c.ID, got, want[c.ID])
		}
	}
	for _, s := range Scenarios {
		c, err := Open(s).Collection(t.Context(), ps4)
		if err != nil {
			t.Fatal(err)
		}
		items, later := int64(341), int64(1)
		if Open(s).fresh() {
			items, later = 340, 0
		}
		if got := c.Statistics.ItemCounts; got.Items != items || got.LaterItems != later || (c.Settings.Archive.NewItems == collection.ItemsLater) != (later > 0) {
			t.Errorf("%s: PS4 has %+v and new items are %s", s, got, c.Settings.Archive.NewItems)
		}
	}
	if catalog, err := Open(Everyday).Catalog(t.Context()); err != nil || catalog.Files != 509_871 {
		t.Errorf("the catalog has %d files, %v, want 509871", catalog.Files, err)
	}
}

func TestStatesOfTapes(t *testing.T) {
	a := Open(Everyday)
	want := map[string]library.State{"T001": library.StateCheckDue, "T002": library.StateFull, "T007": library.StateFull, "T008": library.StateOpen, "T009": library.StateOpen}
	for id, state := range want {
		if got, err := a.Tape(t.Context(), id); err != nil || got.State != state {
			t.Errorf("%s is %s, %v, want %s", id, got.State, err, state)
		}
	}
	volumes, err := a.Volumes(t.Context(), ps5)
	if err != nil || len(volumes) != 3 {
		t.Fatalf("PS5 has %d volumes, %v, want 3", len(volumes), err)
	}
	for i, want := range []library.CopyState{library.CopyWritten, library.CopyQueued, library.CopyPlanned} {
		if got := volumes[i].Copies[1].State; got != want {
			t.Errorf("copy 2 of PS5 Vol. %d is %s, want %s", i+1, got, want)
		}
	}
}

// TestEveryMethodWorksInEveryScenario calls all methods of App, also those that are
// added later. An action is a method whose name begins with a verb in actions. It must
// return Refused, whatever it gets.
func TestEveryMethodWorksInEveryScenario(t *testing.T) {
	ctx := access.With(t.Context(), access.Caller{Scope: access.Admin})
	arguments := map[reflect.Type]reflect.Value{
		reflect.TypeFor[context.Context]():      reflect.ValueOf(ctx),
		reflect.TypeFor[paging.Request]():       reflect.ValueOf(paging.Request{Limit: 10}),
		reflect.TypeFor[collection.NewFolder](): reflect.ValueOf(collection.NewFolder{Path: "/storage/games"}),
		reflect.TypeFor[json.RawMessage]():      reflect.ValueOf(json.RawMessage("{}")),
	}
	for _, s := range Scenarios {
		a := reflect.ValueOf(Open(s))
		for i := range a.NumMethod() {
			name, method := a.Type().Method(i).Name, a.Method(i)
			in := make([]reflect.Value, method.Type().NumIn())
			for j := range in {
				kind := method.Type().In(j)
				if in[j] = arguments[kind]; !in[j].IsValid() {
					in[j] = reflect.Zero(kind)
				}
			}
			call := method.Call
			if method.Type().IsVariadic() {
				call = method.CallSlice
			}
			out := call(in)
			var err error
			if len(out) > 0 { // DrivesUsed has no answer
				err, _ = out[len(out)-1].Interface().(error)
			}
			refused := err != nil && err.Error() == Refused().Error()
			if isAction(name) != refused {
				t.Errorf("%s: %s returns %v. An action, and nothing else, returns Refused(); add a verb that is new to actions", s, name, err)
			}
			if f, ok := errors.AsType[*fault.Error](err); err != nil && !refused && (!ok || f.Code != fault.NotFound) {
				t.Errorf("%s: %s returns %v, want an answer, or that there is no such thing", s, name, err)
			}
		}
	}
}

// actions are the verbs with which the methods of app.App begin that change something.
var actions = []string{
	"Accept", "Add", "Adopt", "Answer", "Apply", "Archive", "Arrive", "BackUp", "Cancel", "Change", "Check", "Choose", "Clean", "Complete", "Confirm", "Copy", "Create", "Delete", "Dismiss", "Download", "Edit", "Eject", "Find", "GiveUp", "Hide", "Keep", "Load", "Mark", "Move", "Pack", "Pause", "PowerOff", "Print", "Queue", "Rebuild",
	"Remove", "Replace", "Reset", "Resolve", "Resume", "Retire", "Revoke", "RunJob", "Set", "Skip", "Snooze", "Start", "Stop", "Take", "Test", "Undo", "Update", "Write",
}

// notActions begin with such a verb and only answer a question.
var notActions = []string{"Settings", "SetupState", "Changes", "ChangedFiles", "ChangedFolders"}

func isAction(method string) bool {
	return !slices.Contains(notActions, method) && slices.ContainsFunc(actions, func(verb string) bool { return strings.HasPrefix(method, verb) })
}

// TestNothingIsShared changes what App has returned, which must not change what it
// returns to the next page.
func TestNothingIsShared(t *testing.T) {
	a := Open(Everyday)
	jobs, _ := a.Jobs(t.Context(), nil, paging.Request{})
	jobs.Items[0].State = job.Failed
	tapes, _ := a.Tapes(t.Context())
	tapes[0].ID = "T999"
	again, _ := a.Jobs(t.Context(), nil, paging.Request{})
	tapesAgain, _ := a.Tapes(t.Context())
	if again.Items[0].State != job.Running || tapesAgain[0].ID != "T001" {
		t.Error("a page can change the sample data of the others")
	}
}

// TestSummaries has the numbers of the summary of Retro Games on its mockups: 37 and 46 in
// Everyday, 38 in Migration, where the exporter has failed, and 42 for T007. Things are entries
// with the same group taken together, as the frame stacks them.
func TestSummaries(t *testing.T) {
	type numbers struct{ things, entries, thingsOnT007, entriesOnT007 int }
	count := func(entries []summary.ViewEntry) (things int) {
		seen := map[string]bool{}
		for _, e := range entries {
			if g := cmp.Or(e.Group, e.Path); !seen[g] {
				seen[g], things = true, things+1
			}
		}
		return things
	}
	want := map[Scenario]numbers{Everyday: {1594, 1790, 1501, 1671}, Migration: {1533, 1722, 0, 0}}
	for s, want := range want {
		a := Open(s)
		got := numbers{}
		all := a.home.entriesOf(retro)
		got.things, got.entries = count(all), len(all)
		if s == Everyday {
			on := a.home.entriesOnTape(*a.home.tape(t007))
			got.thingsOnT007, got.entriesOnT007 = count(on), len(on)
		}
		if got != want {
			t.Errorf("%s: %+v, want %+v", s, got, want)
		}
		last, err := a.Summary(t.Context(), retro)
		if err != nil || last.Last.Things != int64(want.things) {
			t.Errorf("%s: Summary counts %d games, %v", s, last.Last.Things, err)
		}
	}
}

// The page Summary is complete only when it has the files with the pictures in sight, so making them
// must cost next to nothing. All of them together have the same few pictures each time, and each
// of those is drawn once.
func TestTheCoversAreDrawnOnce(t *testing.T) {
	t.Parallel()
	a := Open(Everyday)
	entries := a.home.entriesOf(retro)
	drawn, pictures := map[*byte]bool{}, 0
	for range 2 {
		for file := 1; ; file++ {
			some := covers(entries, summary.PicturesFile(file))
			if len(some) == 0 {
				break
			}
			for _, p := range some {
				drawn[&p.JPEG[0]] = true
				pictures++
			}
		}
	}
	if pictures != 2*1716 || len(drawn) != drawnCovers {
		t.Errorf("%d pictures were drawn for %d, want %d for %d", len(drawn), pictures, drawnCovers, 2*1716)
	}
	for _, e := range entries {
		if e.Picture == nil {
			continue
		}
		p, err := a.EntryPicture(t.Context(), retro, hex.EncodeToString(pictureHash(e.Picture)[:]))
		if err != nil || !drawn[&p.Content[0]] {
			t.Fatalf("the panel of %s has another picture than the frame, %v", e.Path, err)
		}
		break
	}
}
