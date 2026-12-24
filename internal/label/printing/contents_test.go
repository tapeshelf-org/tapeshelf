package printing_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

var inserts = []label.Kind{label.Insert}

// lists writes what Describe has made, with "/" between the lists.
func lists(in label.Inside) string {
	var all []string
	for _, list := range in.Lists {
		var one []string
		for _, e := range list {
			one = append(one, e.Name+"="+e.Note)
		}
		all = append(all, strings.Join(one, ", "))
	}
	return strings.Join(all, " / ")
}

func TestWhatInsertsSay(t *testing.T) {
	t.Parallel()
	day := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 12, 0, 0, 0, time.Local)
	}
	made := library.Tape{FormattedAt: day(2025, 12, 30), WrittenAt: new(day(2026, 12, 18)), Usage: tape.Usage{Capacity: 1_500_000_000_000, Free: 30_000_000_000}}
	full := made
	full.Full = true
	games := printing.Contents{Items: []catalog.TapeItem{
		{Name: "game 10", Bytes: 98_400_000_000}, {Name: "Zelda", Edition: "USA", Bytes: 999}, {Name: "Game 2", Bytes: 1_470_000_000_000},
		{Name: "Ärger", Bytes: 4_300_000}, {Name: "Zelda", Edition: "Japan", Bytes: 1000},
	}}
	photos := printing.Contents{Months: []catalog.TapeMonth{
		{Month: day(2010, 11, 1), Files: 900}, {Month: day(2010, 12, 1), Files: 1200}, {Month: day(2012, 1, 1), Files: 7},
	}}
	docs := printing.Contents{Snapshots: []catalog.Snapshot{{TakenAt: day(2026, 3, 31), Full: true, Bytes: 322_000_000_000}, {TakenAt: day(2026, 6, 30), Bytes: 28_000_000_000}}}
	later, last := docs, docs
	later.With, last.With = []int{1}, []int{1, 2, 3, 5}
	for name, tt := range map[string]struct {
		tape                          library.Tape
		on                            printing.Contents
		contents, years, state, lists string
	}{
		"a full tape": {full, games, "5 items · 1.47 TB · 2025–2026", "2025–2026", "5 items · 1.47 TB · 2025–2026",
			"Ärger=4.3 MB, Game 2=1.47 TB, game 10=98 GB, Zelda (Japan)=1.0 KB, Zelda (USA)=999 B"},
		"an open tape": {made, printing.Contents{Items: games.Items[:1]}, "", "", "On 18 Dec 2026: 1 item · 1.47 TB. More can follow.", "game 10=98 GB"},
		"photos": {full, photos, "2,107 photos and videos · 1.47 TB · 2010–2012", "2010–2012", "2,107 photos and videos · 1.47 TB · 2010–2012",
			"Nov 2010=900, Dec 2010=1,200, Jan 2012=7 / 2010=2,100, 2012=7"},
		"snapshots":             {full, docs, "2 snapshots · 1.47 TB · 2026", "2026", "2 snapshots · 1.47 TB · 2026", "31 Mar 2026 · full copy=322 GB, 30 Jun 2026=28 GB"},
		"an open chain":         {made, docs, "", "", "On 18 Dec 2026: 2 snapshots · 1.47 TB. More can follow.", "31 Mar 2026 · full copy=322 GB, 30 Jun 2026=28 GB"},
		"a full second tape":    {full, later, "2 snapshots · 1.47 TB · 2026", "2026", "2 snapshots · 1.47 TB · 2026. Belongs with Vol. 1.", "31 Mar 2026 · full copy=322 GB, 30 Jun 2026=28 GB"},
		"an open sixth tape":    {made, last, "", "", "On 18 Dec 2026: 2 snapshots · 1.47 TB. Belongs with Vol. 1–3 and 5. More can follow.", "31 Mar 2026 · full copy=322 GB, 30 Jun 2026=28 GB"},
		"a tape without a file": {made, printing.Contents{}, "", "", "", ""},
		"a new tape":            {library.Tape{FormattedAt: day(2026, 1, 1)}, games, "", "", "", ""},
	} {
		l := label.Label{Number: "T001", Contents: "1,832 files · 2026"}
		printing.Describe(&l, tt.tape, tt.on)
		if l.Contents != tt.contents || l.Inside.Years != tt.years || l.Inside.State != tt.state || lists(l.Inside) != tt.lists {
			t.Errorf("%s: %q, %q, %q, %q\nwant %q, %q, %q, %q", name, l.Contents, l.Inside.Years, l.Inside.State, lists(l.Inside), tt.contents, tt.years, tt.state, tt.lists)
		}
	}
}

// An insert is offered once more when its tape is full, and a sticker is not.
func TestInsertsOfATapeThatBecomesFull(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)))
		d := newDesk(t)
		filled := catalogtest.Fill(t, d.store, 300) // T001 has all files, and T002 is a copy
		d.must(d.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return catalog.In(t.Context(), q).Set(catalog.Collection{ID: filled.Collection, Name: "All", LabelName: "All", Kind: "archive", State: "active", Copies: 1, Colour: "blue", Settings: "{}"})
		}))
		used := tape.Usage{Capacity: 100_000_000_000, Free: 4_000_000_000}
		d.change(func(t *library.Tx) error { return errors.Join(t.Written("T001", used), t.Retire("T002")) })
		unprinted := func(kinds ...label.Kind) string {
			t.Helper()
			numbers, err := d.Unprinted(t.Context(), kinds)
			d.must(err)
			return strings.Join(numbers, " ")
		}
		lines := func() string {
			t.Helper()
			sheets, err := d.Preview(t.Context(), printing.Request{Select: printing.All, Kinds: inserts})
			d.must(err)
			return strings.Join(sheets[0].Cells[0].Lines, " | ")
		}
		r := printing.Request{Select: printing.Unprinted, Kinds: []label.Kind{label.Case, label.Insert}}
		d.want("not printed yet", unprinted(r.Kinds...), "T001")
		if text := lines(); !strings.Contains(text, " | On 18 Dec 2026: ") || !strings.Contains(text, "items · 96 GB. More can follow.") {
			t.Errorf("the insert of an open tape says %s", text)
		}
		where, _ := d.print(r)
		d.want("the first time", where, "case 1:T001, insert 1:T001")
		d.want("after the print", unprinted(r.Kinds...), "")
		if _, err := d.PDF(t.Context(), r); err == nil {
			t.Error("there is a PDF without a label")
		}

		d.change(func(t *library.Tx) error { return t.Fill("T001") })
		d.want("after the tape is full", unprinted(label.Insert), "T001")
		d.want("stickers", unprinted(label.Case, label.Cartridge), "T001") // the one for the cartridge
		if text := lines(); strings.Contains(text, "More can follow") || !strings.Contains(text, "items · 96 GB · 2026") {
			t.Errorf("the insert of a full tape says %s", text)
		}
		where, _ = d.print(r)
		d.want("when it is full", where, "case, insert 1:T001")
		d.want("at the end", unprinted(r.Kinds...), "")
		if l, err := d.Layout(t.Context(), label.Insert); err != nil || l.NextFree != 1 {
			t.Errorf("after two prints, the layout is %+v, %v", l, err)
		}
	})
}

// A tape in the middle of a chain says which other ones somebody has to take from the shelf with it.
func TestInsertOfATapeOfAChain(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	ctx, c := t.Context(), catalog.New(d.store)
	docs, err := c.AddCollection(ctx, catalog.Collection{Slug: "docs", Name: "Docs", LabelName: "Docs", Kind: "snapshot", Colour: "green", CreatedAt: catalogtest.Now})
	d.must(err)
	first := catalogtest.ChainTape(t, d.store, docs, 1, 0)
	scan, err := c.StartScan(ctx, catalogtest.Now)
	d.must(err)
	_, err = c.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: docs})
	d.must(err)
	for i := range 2 {
		on := first
		if i > 0 {
			on = catalogtest.ChainTape(t, d.store, docs, 1, first)
		}
		d.must(d.store.WriteTx(ctx, func(q *gen.Queries) error {
			tx := catalog.In(ctx, q)
			id, err := tx.Freeze("docs", 1, catalogtest.Now.AddDate(0, i, 0))
			if err != nil {
				return err
			}
			if _, err = tx.PutSnapshotOnTape(id, on, 0, i == 0); err != nil || i == 0 {
				return errors.Join(err, tx.SnapshotDone(id))
			}
			return errors.Join(q.SetSnapshotNeed(ctx, gen.SetSnapshotNeedParams{SnapshotID: id, TapeID: on, Needs: first, Files: 5, Bytes: 50}), tx.SnapshotDone(id))
		}))
	}
	used := tape.Usage{Capacity: 100_000_000_000, Free: 4_000_000_000}
	d.change(func(t *library.Tx) error { return errors.Join(t.Written("T001", used), t.Written("T002", used)) })
	sheets, err := d.Preview(ctx, printing.Request{Select: printing.All, Kinds: []label.Kind{label.Insert}})
	d.must(err)
	for i, belongs := range []bool{false, true} {
		if text := strings.Join(sheets[i].Cells[0].Lines, " "); !strings.Contains(text, "1 snapshot · 96 GB.") || strings.Contains(text, "Belongs with Vol. 1. More can follow.") != belongs {
			t.Errorf("the insert of tape %d says %s", i+1, text)
		}
	}
}

// The catalog counts a photo only on the first tape that has it, so the list of the copy
// comes from there.
func TestInsertOfACopyWithPhotos(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	ctx, c := t.Context(), catalog.New(d.store)
	d.must(d.store.WriteTx(ctx, func(q *gen.Queries) error {
		return catalog.In(ctx, q).Set(catalog.Collection{ID: 1, Name: "Photos", LabelName: "Photos", Kind: "photos", State: "active", Copies: 2, Colour: "green", Settings: "{}"})
	}))
	d.tapes(1, 0, 1)
	d.tapes(1, 1, 2)
	scan, err := c.StartScan(ctx, catalogtest.Now)
	d.must(err)
	batch := catalog.Batch{Scan: scan, Collection: 1}
	for i := range 5 {
		path := fmt.Sprintf("2019/%d.jpg", i)
		batch.Found = append(batch.Found, catalog.Found{Path: path, Item: "2019", Size: 1000, ModTime: time.Date(2019, 7, 1+i, 12, 0, 0, 0, time.UTC), SHA256: catalogtest.Hash(path)})
	}
	_, err = c.RecordScan(ctx, batch)
	d.must(err)
	for i, f := range batch.Found {
		var id int64
		d.must(d.store.ReadTx(ctx, func(q *gen.Queries) error {
			file, err := catalog.In(ctx, q).FileAt(1, f.Path)
			id = file.ID
			return err
		}))
		content := catalog.WrittenContent{File: id, Size: f.Size, ModTime: f.ModTime, SHA256: *f.SHA256}
		first, err := c.RecordWritten(ctx, 1, 1, catalogtest.Now, []catalog.Written{{Partition: "b", Block: int64(i), Size: f.Size, Content: &content}})
		d.must(err)
		d.must(c.Verified(ctx, first, catalogtest.Now))
		second, err := c.RecordWritten(ctx, 2, 2, catalogtest.Now, []catalog.Written{{Partition: "b", Block: int64(i), CopyOf: first[0]}})
		d.must(err)
		d.must(c.Verified(ctx, second, catalogtest.Now))
	}
	used := tape.Usage{Capacity: 100, Free: 5}
	d.change(func(t *library.Tx) error {
		return errors.Join(t.Written("T001", used), t.Written("T101", used), t.Fill("T001"), t.Fill("T101"))
	})
	sheets, err := d.Preview(ctx, printing.Request{Select: printing.All, Kinds: inserts})
	d.must(err)
	for i, number := range []string{"T001", "T101"} {
		if c := sheets[i].Cells[0]; c.Tape != number || !slices.Contains(c.Lines, "5 photos and videos · 95 B · 2019") || !slices.Contains(c.Lines, "Jul 2019") {
			t.Errorf("the insert of %s says %q", c.Tape, c.Lines)
		}
	}
}

func TestChoiceBetweenStickerAndInsert(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.changed()
	want := func(when string, kind label.Kind) {
		t.Helper()
		if got, err := d.CaseForm(t.Context()); err != nil || got != kind {
			t.Errorf("%s: %s, %v, want %s", when, got, err, kind)
		}
	}
	want("before anybody has chosen", label.Case)
	sticker, err := d.Layout(t.Context(), label.Case)
	d.must(err)
	sticker.ShiftX = 1
	_, err = d.SetLayout(t.Context(), sticker)
	d.must(err)
	insert, err := d.Layout(t.Context(), label.Insert)
	d.must(err)
	if want := label.Default(label.Insert); insert.Width != 225 || insert.Height != 108 || insert.Spine != 22 || insert.Left != want.Left {
		t.Errorf("the insert is %+v", insert)
	}

	// Its place on the sheet follows from its size, whatever the request says.
	insert.Width, insert.Spine, insert.SpineUp, insert.Left, insert.Columns, insert.NextFree = 230, 25, true, 1, 7, 3
	set, err := d.SetLayout(t.Context(), insert)
	d.must(err)
	stored, err := d.Layout(t.Context(), label.Insert)
	if err != nil || stored != set || stored.Left != 33.5 || stored.Columns != 1 || !stored.SpineUp || stored.Spine != 25 || stored.Version != 2 {
		t.Errorf("the insert is %+v and then %+v, %v", set, stored, err)
	}

	d.changed()
	d.must(d.SetCaseForm(t.Context(), label.Insert))
	want("after the choice", label.Insert)
	d.want("events", d.changed(), "insert")
	d.must(d.SetCaseForm(t.Context(), label.Insert))
	d.want("events without a change", d.changed(), "")
	for _, kind := range []label.Kind{"", "box", label.Cartridge} {
		if f, ok := errors.AsType[*fault.Error](d.SetCaseForm(t.Context(), kind)); !ok || f.Details["field"] != "form" {
			t.Errorf("the form %q gives %v", kind, f)
		}
	}
	d.must(d.SetCaseForm(t.Context(), label.Case))
	want("back again", label.Case)
	if l, err := d.Layout(t.Context(), label.Case); err != nil || l.ShiftX != 1 {
		t.Errorf("the sticker is %+v, %v", l, err)
	}
}

// Switching case forms keeps the record of each form, including across reloads.
func TestCaseFormsCountByThemselves(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.tapes(2, 0, 1)
	printForm := func(want label.Kind, places string) {
		t.Helper()
		kind, err := d.CaseForm(t.Context())
		d.must(err)
		if kind != want {
			t.Fatalf("case form = %s, want %s", kind, want)
		}
		r := printing.Request{Select: printing.Unprinted, Kinds: []label.Kind{kind}}
		got, _ := d.print(r)
		d.want("printed", got, places)
	}
	printForm(label.Case, "case 1:T001 2:T002")
	d.must(d.SetCaseForm(t.Context(), label.Insert))
	d.Printing = printing.New(d.store, events.New(), d.library, d.settings)
	numbers, err := d.Unprinted(t.Context(), inserts)
	d.must(err)
	d.want("after switching to inserts", strings.Join(numbers, " "), "T001 T002")
	printForm(label.Insert, "insert 1:T001 / 1:T002")
	d.must(d.SetCaseForm(t.Context(), label.Case))
	d.Printing = printing.New(d.store, events.New(), d.library, d.settings)
	numbers, err = d.Unprinted(t.Context(), []label.Kind{label.Case})
	d.must(err)
	d.want("back to stickers", strings.Join(numbers, " "), "")
	numbers, err = d.Unprinted(t.Context(), inserts)
	d.must(err)
	d.want("inserts were printed too", strings.Join(numbers, " "), "")
}

func TestInsertsInAdvance(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	r := printing.Request{Select: printing.NextBlank, Count: 1, Kinds: inserts}
	sheets, err := d.Preview(t.Context(), r)
	d.must(err)
	if c := sheets[0].Cells[0]; !slices.Equal(c.Lines, []string{"T001", "T001", "T001"}) || c.URL != baseURL+"/tapes/T001" {
		t.Errorf("the insert in advance is %+v, want only the number and QR code", c)
	}
	where, _ := d.print(r)
	d.want("in advance", where, "insert 1:T001")
	d.tapes(1, 0, 1)
	unprinted := func(when, want string) {
		t.Helper()
		numbers, err := d.Unprinted(t.Context(), inserts)
		d.must(err)
		d.want(when, strings.Join(numbers, " "), want)
	}
	unprinted("after formatting", "")
	d.change(func(tx *library.Tx) error { return tx.Written("T001", tape.Usage{Capacity: 100, Free: 10}) })
	unprinted("while it is open", "")
	d.change(func(tx *library.Tx) error { return tx.Fill("T001") })
	unprinted("when it becomes full", "T001")
	where, _ = d.print(printing.Request{Select: printing.Unprinted, Kinds: inserts})
	d.want("with its final contents", where, "insert 1:T001")
	unprinted("offered only once more", "")
}
