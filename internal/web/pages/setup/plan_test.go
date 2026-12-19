package setup

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

const gb = int64(1_000_000_000)

// sample is the plan of the fresh install, with what newPlan needs.
func sample(t *testing.T) (app.FirstPlan, []collection.Collection, config.Settings) {
	t.Helper()
	a := fixture.Open(fixture.FreshInstall)
	p, err := a.FirstPlan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all, err := a.Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p, all, s
}

// putOff moves rows of the plan to Later.
func putOff(p app.FirstPlan, ids ...string) app.FirstPlan {
	var order []app.FirstPlanRow
	for _, r := range p.Order {
		if len(ids) == 0 || slices.Contains(ids, r.Collection) {
			p.Later = append(p.Later, r)
		} else {
			order = append(order, r)
		}
	}
	p.Order, p.Suggested = order, false
	return p
}

// What no scenario has.
func TestPlan(t *testing.T) {
	p, all, s := sample(t)
	golden.Check(t, "plan-none", Plan(newPlan(app.FirstPlan{Generation: 5, Blank: 6}, nil, s)))
	golden.Check(t, "plan-all-later", Plan(newPlan(putOff(p), all, s)))
	golden.Check(t, "plan-some-later", Plan(newPlan(putOff(p, "ps5", "photos"), all, s)))

	unknown := p
	unknown.Generation, unknown.FullWrite, unknown.FullRead = 0, 0, 0
	unknown.Order = slices.Clone(p.Order)
	for i, r := range unknown.Order {
		unknown.Order[i] = app.FirstPlanRow{Collection: r.Collection, Bytes: r.Bytes}
	}
	golden.Check(t, "plan-no-drive", Plan(newPlan(unknown, all, s)))
}

func TestTiles(t *testing.T) {
	row := func(tapes int) app.FirstPlanRow {
		return app.FirstPlanRow{Collection: "ps5", Bytes: int64(tapes) * 1000 * gb, Tapes: tapes, Write: time.Duration(tapes) * 3 * time.Hour, Read: time.Duration(tapes) * 2 * time.Hour}
	}
	for _, tt := range []struct {
		name         string
		blank        int
		order        []app.FirstPlanRow
		tapes, spare string
		hours, note  string
		warn         bool
	}{
		{"some are missing", 6, []app.FirstPlanRow{row(1), row(10)}, "11 × LTO-5", "plus 1 spare for new data", "about 55 h", "Enough for tapes 1–6. Buy 6 more: 5 to finish, 1 spare", true},
		{"the first collection alone is too big", 2, []app.FirstPlanRow{row(8)}, "8 × LTO-5", "plus 1 spare for new data", "about 40 h", "Enough for tapes 1–2. Buy 7 more: 6 to finish, 1 spare", true},
		{"one blank tape", 1, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "plus 1 spare for new data", "about 10 h", "Enough for tape 1. Buy 2 more: 1 to finish, 1 spare", true},
		{"no blank tape", 0, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "plus 1 spare for new data", "about 10 h", "Buy 3 more: 2 to finish, 1 spare", true},
		{"only the spare one is missing", 2, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "plus 1 spare for new data", "about 10 h", "Enough for the whole plan. Buy 1 more: to have a spare one", false},
		{"enough", 5, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "", "about 10 h", "Enough for the whole plan. 3 to spare.", false},
		{"everything is for later", 0, nil, "None", "", "Nothing", "The plan needs none yet.", false},
	} {
		p := app.FirstPlan{Order: tt.order, Generation: 5, Blank: tt.blank, Later: []app.FirstPlanRow{row(30)}}
		vm := newPlan(p, []collection.Collection{{ID: "ps5", Name: "PS5"}}, config.Settings{})
		if got := vm.Tiles[1]; got.Value != tt.tapes || got.Note != tt.spare {
			t.Errorf("%s: tapes needed: %+v", tt.name, got)
		}
		if got := vm.Tiles[2].Value; got != tt.hours {
			t.Errorf("%s: writing time %q, want %q", tt.name, got, tt.hours)
		}
		if vm.Blank.Note != tt.note || vm.Blank.Warn != tt.warn {
			t.Errorf("%s: blank tapes: %+v, want %q", tt.name, vm.Blank, tt.note)
		}
	}
}

// TestLaterIsNotCounted compares a plan in which a collection is for later with one that
// does not have it.
func TestLaterIsNotCounted(t *testing.T) {
	p, all, s := sample(t)
	later := newPlan(putOff(p, "ps5"), all, s)
	without := putOff(p, "ps5")
	without.Later = nil
	want := newPlan(without, all, s)
	if !slices.Equal(later.Tiles, want.Tiles) || later.Blank != want.Blank || !slices.Equal(later.Reminders, want.Reminders) {
		t.Errorf("the numbers are %+v %+v, want %+v %+v", later.Tiles, later.Blank, want.Tiles, want.Blank)
	}
	if later.Tiles[0].Value != "8.80 TB" || later.Tiles[1].Value != "8 × LTO-5" || !strings.HasPrefix(later.Blank.Note, "Enough for tapes 1–6. Buy 3 more") {
		t.Errorf("without 4.10 TB on 3 tapes: %+v %+v", later.Tiles, later.Blank)
	}
	if n := len(later.Rows); n != 5 || len(later.Later) != 1 || later.Later[0].Tapes != "" || later.Later[0].Up.Label != "" {
		t.Errorf("%d rows, and for later %+v", n, later.Later)
	}
	if got := later.Rows[3]; got.Name != "PS4" || got.Number != "4" || got.Tapes != "tapes 5–6" {
		t.Errorf("PS4 does not move up: %+v", got)
	}
}

// A screen reader reads out the sentences that have changed.
func TestStatusAfterAMove(t *testing.T) {
	p, all, s := sample(t)
	before := newPlan(p, all, s)
	p.Order = slices.Clone(p.Order)
	p.Order[1], p.Order[2] = p.Order[2], p.Order[1]
	var changed []string
	for i, sentence := range newPlan(p, all, s).Status {
		if sentence != before.Status[i] {
			changed = append(changed, sentence)
		}
	}
	if want := []string{"2nd: Photos, tapes 2–3.", "3rd: Family archive, tape 4."}; !slices.Equal(changed, want) {
		t.Errorf("it reads out %q, want %q", changed, want)
	}
}

func TestMoves(t *testing.T) {
	p, all, s := sample(t)
	rows := newPlan(p, all, s).Rows
	for i, row := range rows {
		if row.Up.Disabled != (i == 0) || row.Down.Disabled != (i == len(rows)-1) {
			t.Errorf("%s is %d of %d: up %t, down %t", row.Name, i+1, len(rows), row.Up.Disabled, row.Down.Disabled)
		}
	}
}

func TestReminders(t *testing.T) {
	at := func(size int64) collection.Settings {
		return collection.Settings{Archive: &collection.ArchiveSettings{StartVolumeAt: size}}
	}
	ps5 := collection.Collection{Name: "PS5", Kind: collection.Archive, Settings: at(50 * gb)}
	retro := collection.Collection{Name: "Retro", Kind: collection.Archive, Settings: at(200 * gb)}
	docs := collection.Collection{Name: "Docs", Kind: collection.Snapshot, Settings: collection.Settings{Snapshot: &collection.SnapshotSettings{EveryMonths: 1}}}
	for _, tt := range []struct {
		planned []collection.Collection
		months  int
		want    []ReminderVM
	}{
		{nil, 0, nil},
		{nil, 24, []ReminderVM{{ui.FillGrey, "Check each tape", "every 24 months"}}},
		{[]collection.Collection{ps5}, 12, []ReminderVM{{ui.FillGreen, "Archive new items in PS5", "when 50 GB has piled up"}, {ui.FillGrey, "Check each tape", "once a year"}}},
		{[]collection.Collection{ps5, docs, retro}, 0, []ReminderVM{
			{ui.FillAccent, "Add a snapshot of Docs", "every month, only what changed, same tape"},
			{ui.FillGreen, "Archive new items in PS5 and Retro", "when 50 GB to 200 GB has piled up, as set per collection"},
		}},
	} {
		if got := newReminders(tt.planned, tt.months); !slices.Equal(got, tt.want) {
			t.Errorf("%+v, want %+v", got, tt.want)
		}
	}
}

func TestPhone(t *testing.T) {
	_, _, s := sample(t)
	if got := newPhone(s.Notify); got.Topic != "ntfy.sh/ts-7f3a" || !got.Locked || got.EnvVar != "TAPESHELF_NTFY_URL" || got.Title != "Reminders go to your phone" {
		t.Errorf("a topic from the environment: %+v", got)
	}
	off := s.Notify
	off.Rules = nil
	if got := newPhone(off); got.Title != "Reminders don't go to your phone" || got.Topic == "" {
		t.Errorf("a topic without a rule: %+v", got)
	}
	none := s.Notify
	none.NtfyURL.Value, none.NtfyURL.Source = "", config.FromDefault
	if got := newPhone(none); got.Title != "Reminders don't go to your phone" || got.Topic != "" || got.Locked {
		t.Errorf("no topic: %+v", got)
	}
}
