package tapecase

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// sample returns the case of T101, which is in its place, after a change.
func sample(t *testing.T, change func(c *library.Case)) library.Case {
	t.Helper()
	c, err := fixture.Open(fixture.Everyday).TapeCase(t.Context(), "T101")
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&c)
	}
	return c
}

func packed(c *library.Case) {
	c.Tape.Place, c.Tape.Trip = "home", 2
	c.Trip = &library.Trip{ID: 2, From: "home", To: "family-house", Date: time.Date(2026, 12, 17, 0, 0, 0, 0, fixture.Now.Location())}
}

// summary is what the page says and offers, such as
// "It was last seen at Home. | It should be at Home. | family-house, home".
func summary(vm PageVM) string {
	var offers []string
	if vm.Here.Place != "" {
		offers = append(offers, "here="+vm.Here.Place)
	}
	for _, o := range vm.Others {
		offers = append(offers, o.Place)
	}
	belongs := vm.Belongs
	if vm.WrongPlace {
		belongs += "!"
	}
	return strings.Join([]string{vm.Where, belongs, strings.Join(offers, " ")}, " | ")
}

func TestNewPage(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(c *library.Case)
		want   string
	}{
		{"in its place", nil, "It was last seen at Family house | It is where it should be. | here=family-house home"},
		{"on the way", packed, "On the way: Home → Family house | It should be at Family house | here=family-house home"},
		{"not taken yet", func(c *library.Case) { c.Tape.Place = "home" },
			"It was last seen at Home | It should be at Family house! | here=family-house home"},
		{"needed at home", func(c *library.Case) { c.Belongs, c.Reason, c.Job = "home", library.ForJob, 60 },
			"It was last seen at Family house | It should be at Home! | here=home family-house"},
		{"without an opinion", func(c *library.Case) { c.Belongs = "" }, "It was last seen at Family house |  | here=family-house home"},
		{"just confirmed, but wrong", func(c *library.Case) { c.Tape.Place, c.Tape.PlacedAt = "home", &fixture.Now },
			"It was last seen at Home | It should be at Family house! | here=home family-house"},
		{"in the drive", func(c *library.Case) { c.InDrive, c.Tape.Place = true, "home" },
			"It is in the drive now. | It should be at Family house! | "},
		{"in the drive, and nobody knows", func(c *library.Case) { c.InDrive = true }, "It is in the drive now. | It is where it should be. | here=home"},
		{"lost", func(c *library.Case) { c.Tape.Condition = library.Lost }, " |  | "},
		{"destroyed", func(c *library.Case) { c.Tape.Condition, c.Tape.PlacedAt = library.Destroyed, &fixture.Now }, " |  | "},
		{"damaged", func(c *library.Case) { c.Tape.Condition, c.Belongs = library.Damaged, "" }, "It was last seen at Family house |  | here=family-house home"},
		{"at a place that nobody knows", func(c *library.Case) { c.Tape.Place, c.Belongs = "shed", "" }, "It was last seen at shed |  | home family-house"},
	} {
		if got := summary(newPage(sample(t, tt.change), "", fixture.Now)); got != tt.want {
			t.Errorf("%s: %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

func TestNobodyHasConfirmedThePlace(t *testing.T) {
	for at, want := range map[*time.Time]string{&fixture.Now: "It was written there", nil: "It was formatted there"} {
		c := sample(t, func(c *library.Case) { c.Tape.PlacedAt, c.Tape.WrittenAt = nil, at })
		if vm := newPage(c, "", fixture.Now); !strings.HasPrefix(vm.WhereNote, want) {
			t.Errorf("the page says %q, want %q", vm.WhereNote, want)
		}
	}
}

func TestTheClickIsConfirmed(t *testing.T) {
	for age, want := range map[time.Duration]bool{0: true, justNow - time.Second: true, justNow: false} {
		c := sample(t, func(c *library.Case) { c.Tape.PlacedAt = new(fixture.Now.Add(-age)) })
		if vm := newPage(c, "", fixture.Now); (vm.Done != "") != want {
			t.Errorf("after %s the page says %q", age, vm.Done)
		}
		if vm := newPage(c, "No.", fixture.Now); vm.Done != "" || vm.Error != "No." {
			t.Errorf("with an error the page says %q and %q", vm.Done, vm.Error)
		}
	}
	// It was packed again in the same minute.
	c := sample(t, func(c *library.Case) { c.Tape.PlacedAt = &fixture.Now; packed(c) })
	if vm := newPage(c, "", fixture.Now); vm.Done != "" {
		t.Errorf("on the way the page says %q", vm.Done)
	}
}

func TestReasonsAndNotices(t *testing.T) {
	for _, r := range []library.Reason{library.ForCopy, library.ForCheck, library.ForJob, library.ForMore} {
		if reason(library.Case{Reason: r, Job: 5}) == "" {
			t.Errorf("there is no text for the reason %s", r)
		}
	}
	for _, condition := range []library.Condition{library.Lost, library.Damaged, library.Destroyed, library.Replaced, library.Retired, library.Standby} {
		if text, _ := notice(library.Tape{Condition: condition}); text == "" {
			t.Errorf("there is no text for a tape that is %s", condition)
		}
	}
	for _, condition := range []library.Condition{library.Damaged, library.Retired} {
		if text, _ := notice(library.Tape{Condition: condition, NoEndAt: &fixture.Now}); !strings.Contains(text, "no end of data after a power cut") {
			t.Errorf("a tape without an end of data that is %s has the notice %q", condition, text)
		}
	}
	for condition, want := range map[library.Condition]string{library.OK: "", library.Lost: "Mark it as found", library.Replaced: "I still have this tape", library.Destroyed: ""} {
		if vm := newPage(sample(t, func(c *library.Case) { c.Tape.Condition = condition }), "", fixture.Now); vm.Found.Label != want {
			t.Errorf("a tape that is %s has the button %q", condition, vm.Found.Label)
		}
	}
	if text, _ := notice(library.Tape{Condition: library.OK}); text != "" {
		t.Errorf("a tape that counts has the notice %s", text)
	}
	// An old tape that still counts says so, and a copy that was never replaced does not.
	older := library.Tape{Condition: library.OK, Copy: 2, PartOf: "T012", Mark: &library.Mark{State: library.MarkDone, Main: "T012"}}
	if text, tone := notice(older); text != "T012 has taken the place of this tape. It still counts, as copy 2 of T012." || tone != ui.BoxInfo {
		t.Errorf("an older copy has the notice %q in %q", text, tone)
	}
	older.Mark = nil
	if text, _ := notice(older); text != "" {
		t.Errorf("a copy without a note has the notice %s", text)
	}
}

// olderCopy makes T101 an old tape that is copy 2 of the one that has taken its place.
func olderCopy(c *library.Case) {
	c.Tape.PartOf, c.Original = "T012", "T012"
	c.Tape.Mark = &library.Mark{State: library.MarkWaiting, Main: "T012", MainName: "PS5 Vol. 1–3"}
}

func TestStatesOfThePage(t *testing.T) {
	long := func(c *library.Case) {
		c.Tape.Note = strings.Repeat("blue box ", 30)
		c.Files = 0
		c.Tape.Condition, c.Tape.ReplacedBy, c.Belongs = library.Replaced, "T012", ""
	}
	for name, change := range map[string]func(*library.Case){
		"on-the-way": packed, "confirmed": func(c *library.Case) { c.Tape.PlacedAt = &fixture.Now },
		"lost": func(c *library.Case) { c.Tape.Condition = library.Lost }, "in-drive": func(c *library.Case) { c.InDrive = true }, "replaced": long, "older-copy": olderCopy,
	} {
		golden.Check(t, name, Page(newPage(sample(t, change), "", fixture.Now)))
	}
	golden.Check(t, "refused", Page(newPage(sample(t, nil), "T101 is in the drive. Eject it first.", fixture.Now)))
	for _, kind := range []library.CaseKind{library.CaseReserved, library.CasePrinted, library.CaseUnused, library.CaseUnknown} {
		m := newMessage(library.Case{Number: "T106", Kind: kind, Tape: library.Tape{Name: "PS5 Vol. 2"}})
		if m == nil {
			t.Fatalf("there is no text for a number that is %s", kind)
		}
		golden.Check(t, fmt.Sprintf("number-%s", kind), Message(*m))
	}
	if m := newMessage(library.Case{Kind: library.CaseTape}); m != nil {
		t.Errorf("a tape has the message %v", m)
	}
}
