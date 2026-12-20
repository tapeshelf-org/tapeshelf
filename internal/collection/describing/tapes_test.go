package describing_test

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// shelf gives the rig tapes with the numbers 1 to n in the catalog, as archive makes them.
func (r *rig) shelf(n int) {
	r.tapes = nil
	for i := range n {
		r.tapes = append(r.tapes, library.Tape{Row: int64(i + 1), ID: fmt.Sprintf("T%03d", i+1), Name: fmt.Sprint("Films Vol. ", i+1), Collection: "films", Condition: library.OK})
	}
}

func (r *rig) tapeView(tape string) *describing.View {
	r.t.Helper()
	v, err := r.TapeView(r.t.Context(), "films", tape)
	r.must(err)
	if v == nil {
		r.t.Fatalf("%s has no view", tape)
	}
	return v
}

// titlesOf returns the paths in data.js, each with its tapes.
func titlesOf(d viewData) string {
	var all []string
	for _, e := range d.Entries {
		text := strings.TrimPrefix(e.Path, "films/")
		for _, t := range e.Tapes {
			text += "+" + t.ID
		}
		all = append(all, text)
	}
	return strings.Join(all, " ")
}

// The page for a tape and the one on the tape have the same entries.
func TestTheViewOfATape(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		ctx := t.Context()
		p.files("films/a", "films/b", "films/c", "films/set/x", "films/set/y")
		p.archive("films/a", "films/b", "films/set/x")
		p.archive("films/b", "films/c", "films/set/y")
		p.archive("films/a", "films/b", "films/set/x") // a copy of the first
		p.shelf(4)
		p.tapes[0].Condition = library.Lost
		if v, err := p.TapeView(ctx, "films", "T001"); v != nil || err != nil {
			t.Errorf("before the first run there is the view %+v, %v", v, err)
		}
		p.sends("films/a=1", "films/b=2", "films/c=3", "films/set=4")
		p.asks()

		for _, tape := range p.tapes[:3] {
			v := p.tapeView(tape.ID)
			if !strings.HasPrefix(v.Key, fmt.Sprintf("%d.%s.3-", p.last().Run, tape.ID)) {
				t.Errorf("the key of %s is %s", tape.ID, v.Key)
			}
			opened, err := p.OpenView(ctx, "films", v.Key)
			p.must(err)
			d := p.dataOf(opened, describing.NamesOf(p.tapes))
			if d.Tape == nil || *d.Tape != (summary.Named{ID: tape.ID, Name: tape.Name}) {
				t.Errorf("the data of %s says that it is of %+v", tape.ID, d.Tape)
			}
			of, err := p.OnTape(ctx, "films", tape)
			p.must(err)
			entries, err := of.Entries(ctx, "", 100)
			p.must(err)
			var want []string
			for _, e := range entries {
				want = append(want, fmt.Sprint(e.Path, e.Tapes, e.OnNAS, e.Kept))
			}
			var got []string
			for _, e := range d.Entries {
				got = append(got, fmt.Sprint(e.Path, e.Tapes, e.OnNAS, e.Kept))
			}
			if len(got) != 3 || !slices.Equal(got, want) {
				t.Errorf("the page of %s has\n%q, and the tape gets\n%q", tape.ID, got, want)
			}
			// Only the pictures of its entries.
			pictures := p.shown(opened, "pictures-001.js")
			if len(pictures) != 3 {
				t.Errorf("the file of %s has %d pictures", tape.ID, len(pictures))
			}
			for _, e := range d.Entries {
				if e.Picture == nil || e.Picture.File != "pictures-001.js" || pictures[e.Picture.ID] == "" {
					t.Errorf("the picture of %s on the page of %s is %+v", e.Path, tape.ID, e.Picture)
				}
			}
			if err := opened.WritePictures(ctx, new(bytes.Buffer), "pictures-002.js"); !missing(err) {
				t.Errorf("the second file of %s: %v", tape.ID, err)
			}
		}
		// The catalog does not count on T001, which is lost. Only its own page names it.
		for tape, want := range map[string]string{"T001": "a+T001+T003 b+T001+T002+T003 set+T001+T002+T003", "T002": "b+T002+T003 c+T002 set+T002+T003", "T003": "a+T003 b+T002+T003 set+T002+T003"} {
			if got := titlesOf(p.dataOf(p.tapeView(tape), describing.NamesOf(p.tapes))); got != want {
				t.Errorf("the page of %s has %s, want %s", tape, got, want)
			}
		}
		if d := p.dataOf(p.view(), nil); d.Tape != nil || len(d.Entries) != 4 {
			t.Errorf("the page of the collection has %+v", d)
		}

		if v, err := p.TapeView(ctx, "films", "T004"); v != nil || err != nil {
			t.Errorf("a tape without an entry has the view %+v, %v", v, err)
		}
		p.tapes = append(p.tapes, library.Tape{Row: 9, ID: "T009", Collection: "other"})
		for _, tape := range []string{"T009", "T010", "t001", ""} {
			if _, err := p.TapeView(ctx, "films", tape); !missing(err) {
				t.Errorf("for the tape %q the error is %v", tape, err)
			}
		}
	})
}

// No key opens what another tape has.
func TestTheKeyOfATape(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		ctx := t.Context()
		r.files("films/a", "films/b", "films/c")
		r.archive("films/a")
		r.archive("films/b")
		r.shelf(2)
		r.exporter.Says(entry("A", "films/a"), entry("B", "films/b"), entry("C", "films/c"))
		r.write()
		whole, one, two := r.view().Key, r.tapeView("T001").Key, r.tapeView("T002").Key
		mac := func(key string) string { _, mac, _ := strings.Cut(key, "-"); return mac }
		run := fmt.Sprint(r.last().Run)
		for _, key := range []string{run + ".T002.1-" + mac(one), run + ".T001.1-" + mac(two), run + ".T001.1-" + mac(whole), run + "-" + mac(one), run + ".T001.2-" + mac(one),
			run + ".T001.01-" + mac(one), run + ".T001.x-" + mac(one), run + ".T001-" + mac(one), run + ".T003.1-" + mac(one), run + "..1-" + mac(one), run + ".T001.1.1-" + mac(one)} {
			if v, err := r.OpenView(ctx, "films", key); !errors.Is(err, describing.ErrNoView) {
				t.Errorf("the key %q opens %+v, %v", key, v, err)
			}
		}

		// More is written to the tape. The page gets another key, and the old one still shows this
		// tape, as it is now.
		r.archiveOn(1, "films/c")
		if again := r.tapeView("T001").Key; again == one {
			t.Error("the key is the same with another entry")
		}
		if again := r.tapeView("T002").Key; again != two {
			t.Error("the other tape has got another key")
		}
		old, err := r.OpenView(ctx, "films", one)
		r.must(err)
		if got := titlesOf(r.dataOf(old, describing.NamesOf(r.tapes))); got != "a+T001 c+T001" {
			t.Errorf("the old key shows %s", got)
		}

		// After another run it shows nothing.
		r.exporter.Says(entry("A", "films/a"))
		r.write()
		if _, err := r.OpenView(ctx, "films", one); !errors.Is(err, describing.ErrNoView) {
			t.Errorf("after another run the old key opens: %v", err)
		}
		if err := old.WriteData(ctx, new(bytes.Buffer), nil); !errors.Is(err, describing.ErrNoView) {
			t.Errorf("after another run the old view has data: %v", err)
		}
	})
}

// The menu and the links follow what the tapes have.
func TestTapesWithEntries(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		ctx := t.Context()
		r.files("films/a", "films/b", "films/plain")
		r.archive("films/a")
		r.archive("films/plain")
		r.shelf(2)
		r.tapes = append(r.tapes, library.Tape{Row: 3, ID: "X001", Collection: "other"})
		want := func(when, tapes string, entries ...int64) {
			t.Helper()
			some, err := r.TapesWithEntries(ctx, "films")
			r.must(err)
			var got []string
			for _, t := range some {
				got = append(got, t.ID)
			}
			if strings.Join(got, " ") != tapes {
				t.Errorf("%s, the tapes are %q, want %q", when, got, tapes)
			}
			for i, n := range entries {
				tape := r.tapes[i]
				has, err := r.HasEntry(ctx, tape)
				r.must(err)
				of, err := r.OfTape(ctx, "films", tape.ID)
				r.must(err)
				if has != (n > 0) || of.Entries != n || of.Tape.ID != tape.ID {
					t.Errorf("%s, %s has an entry: %v, and it has %+v, want %d", when, tape.ID, has, of, n)
				}
			}
		}
		want("before the first run", "", 0, 0)
		r.exporter.Says(entry("A", "films/a"), entry("B", "films/b"))
		r.write()
		want("after it", "T001", 1, 0)
		r.archiveOn(2, "films/b")
		want("after a write", "T001 T002", 1, 1)
		r.archiveOn(2, "films/a")
		want("after another", "T001 T002", 1, 2)
		if has, err := r.HasEntry(ctx, r.tapes[2]); has || err != nil {
			t.Errorf("a tape of another collection has an entry: %v, %v", has, err)
		}

		// Without the exporter, what a tape has stays.
		r.files("-films/a")
		r.set(collection.ExporterChanges{Remove: true})
		want("without the exporter", "T001 T002", 1, 2)

		if _, err := r.OfTape(ctx, "films", "X001"); !missing(err) {
			t.Errorf("for a tape of another collection the error is %v", err)
		}
		if _, err := r.TapesWithEntries(ctx, "none"); !missing(err) {
			t.Errorf("for no collection the error is %v", err)
		}

		// What is on the tape itself can be another summary.
		at := time.Date(2026, 12, 12, 20, 14, 0, 0, time.UTC)
		r.must(r.catalog.SetTapeSummary(ctx, 1, &catalog.TapeSummary{GeneratedAt: at, Entries: 7}))
		for tape, want := range map[string]int64{"T001": 7, "T002": -1} {
			of, err := r.OfTape(ctx, "films", tape)
			r.must(err)
			if (of.Own == nil) != (want < 0) || of.Own != nil && (of.Own.Entries != want || !of.Own.GeneratedAt.Equal(at)) {
				t.Errorf("%s itself has %+v", tape, of.Own)
			}
		}
	})
}
