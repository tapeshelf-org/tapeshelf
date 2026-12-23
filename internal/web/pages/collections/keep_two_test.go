package collections

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestCanKeepTwo(t *testing.T) {
	one := collection.Collection{Kind: collection.Photos, State: collection.Active, Copies: 1}
	two, stopped, snapshots := one, one, one
	two.Copies, stopped.State, snapshots.Kind = 2, collection.Stopped, collection.Snapshot
	if !CanKeepTwo(one) || CanKeepTwo(two) || CanKeepTwo(stopped) || CanKeepTwo(snapshots) {
		t.Error("the button is there for another collection")
	}
}

// The question says what follows, and nothing that nobody knows.
func TestWhatFollowsFromTwoCopies(t *testing.T) {
	c := collection.Collection{ID: "ps5", Name: "PS5", Copies: 1}
	home := library.Place{ID: "home", Name: "Home", HasDrive: true}
	places := []library.Place{home, {ID: "office", Name: "Office"}, {ID: "parents", Name: "Parents"}}
	enough := app.SecondCopies{Full: 2, Takes: 9 * time.Hour, Blank: app.BlankTapes{Blank: 4, ToBuy: 1, Spare: 1}}
	few, uncounted := enough, enough
	few.Full, few.Blank = 1, app.BlankTapes{Blank: 1, ToBuy: 3, Spare: 1}
	uncounted.Takes, uncounted.Blank = 0, app.BlankTapes{NotCounted: true}
	begun, half := few, enough
	begun.GoesOn, half.GoesOn = 1, 1
	kept := c
	kept.CopyPlaces = []string{"parents"}
	for name, tt := range map[string]struct {
		c       collection.Collection
		follows app.SecondCopies
		places  []library.Place
		want    string
		sent    string
	}{
		"enough tapes": {c, enough, places, "Keep 2 copies of PS5? Copy 2 goes to Office. 2 full volumes are copied next. That needs 2 blank tapes and about 9 h of the drive. " +
			"You have 4 blank tapes, which is enough. Every other volume is copied when it is full.", "was.copies=1 copies=2 was.copy_places= copy_places=office"},
		"too few": {c, few, places, "Keep 2 copies of PS5? Copy 2 goes to Office. 1 full volume is copied next. That needs 1 blank tape and about 9 h of the drive. " +
			"You have 1 blank tape. With everything else that waits, buy 2 more. Every other volume is copied when it is full.", "was.copies=1 copies=2 was.copy_places= copy_places=office"},
		"a job has begun one copy": {c, half, places, "Keep 2 copies of PS5? Copy 2 goes to Office. 2 full volumes are copied next. That needs 1 blank tape and about 9 h of the drive. " +
			"You have 4 blank tapes, which is enough. Every other volume is copied when it is full.", "was.copies=1 copies=2 was.copy_places= copy_places=office"},
		"a job has begun the only one": {c, begun, places, "Keep 2 copies of PS5? Copy 2 goes to Office. 1 full volume is copied next. That needs no blank tape and about 9 h of the drive. " +
			"Every other volume is copied when it is full.", "was.copies=1 copies=2 was.copy_places= copy_places=office"},
		"nobody knows": {kept, uncounted, places, "Keep 2 copies of PS5? Copy 2 goes to Parents. 2 full volumes are copied next. That needs 2 blank tapes. " +
			"Nobody has counted the blank tapes, so see whether you have enough. Every other volume is copied when it is full.", "was.copies=1 copies=2"},
		"nothing is full": {c, app.SecondCopies{Open: 1}, []library.Place{home}, "Keep 2 copies of PS5? There is no other place yet, so copy 2 stays with the first one until you add a place. " +
			"Each volume is copied when it is full, to a blank tape of its own.", "was.copies=1 copies=2"},
	} {
		vm := NewKeepTwo(tt.c, tt.follows, tt.places, "here")
		var sent []string
		for _, v := range vm.Values {
			sent = append(sent, v.Name+"="+v.Value)
		}
		if vm.Button.Confirm != tt.want || strings.Join(sent, " ") != tt.sent {
			t.Errorf("%s: %q with %q", name, vm.Button.Confirm, sent)
		}
		if name == "enough tapes" {
			golden.Check(t, "keep-two", KeepTwo(vm))
			look := ui.WithMay(t.Context(), func(string, string) bool { return false })
			var b strings.Builder
			if err := KeepTwo(vm).Render(look, &b); err != nil || b.Len() > 0 {
				t.Errorf("somebody who may only look gets %q, %v", b.String(), err)
			}
		}
	}
}
