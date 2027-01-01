package tapes

import (
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
)

// This file is for the pages that show a tape next to something else, such as its files. They
// say the state of its copies and its last check as the details of the tape do, and lead there
// for the reasons and the buttons.

// Known is what such a page has loaded about a tape.
type Known struct {
	Tape       library.Tape
	Collection collection.Collection // an empty one if it is gone
	Tapes      []library.Tape
	Places     []library.Place
	Trips      []library.Trip
	Contents   app.TapeContents
	Due        []app.CopyDue
	Chains     []app.ChainDue
}

// Damaged says what it means that a tape is damaged, also without an end of data.
func Damaged(t library.Tape) string {
	if t.NoEndAt != nil {
		return copy.CaseNoEnd
	}
	return copy.CaseDamaged
}

// Retired says what it means that a tape is retired.
func Retired(t library.Tape) string {
	if t.NoEndAt != nil {
		return copy.CaseNoEndRetired
	}
	return copy.CaseRetired
}

// Copies says in one line how the copies of the volume are. It is "" for a tape that does not
// count, and if nobody can say anything about them.
func Copies(k Known) string {
	d := data{tapes: k.Tapes, places: k.Places, trips: k.Trips, due: k.Due, chains: k.Chains}
	if k.Collection.ID != "" {
		d.collections = []collection.Collection{k.Collection}
	}
	if !counts(k.Tape) || d.copies(k.Tape).unknown() {
		return ""
	}
	n := newCopiesNotice(d, k.Tape)
	if has := d.copies(k.Tape); has.missing == nothing && has.have > 1 {
		return n.Title + ": " + strings.TrimSuffix(n.Text, ".")
	}
	return n.Title
}

// LastCheck says when the whole tape was read back, what came of it, and whether that is due again.
func LastCheck(t library.Tape, contents app.TapeContents, now time.Time) string {
	text := copy.TapeNeverRead
	if t.CheckedAt == nil && t.WrittenAt != nil {
		text = copy.TapeReadOnce
		if t.Suspect {
			text = copy.TapeNotWhole
		}
	} else if t.CheckedAt != nil {
		items := ""
		// Else more came after it, or something has gone wrong since.
		whole := (t.WrittenAt == nil || !t.CheckedAt.Before(*t.WrittenAt)) && !t.Suspect && t.CheckFailedAt == nil
		if n := contents.Items; n > 0 && whole {
			items = copy.TapeItemsOfItems(format.Count(n), countItems(n))
		} else if n := contents.Files; n > 0 && whole {
			items = copy.TapeItemsOfItems(format.Count(n), countFiles(n))
		}
		text = copy.TapeChecked(format.Date(*t.CheckedAt, now), items, t.WrittenAt != nil && t.CheckedAt.Equal(*t.WrittenAt))
	}
	if t.CheckFailedAt != nil {
		text = copy.TapeCheckFailed(text, format.Date(*t.CheckFailedAt, now))
	}
	if t.State == library.StateCheckDue && t.NextCheckAt != nil {
		text += ". " + copy.TapeCheckDue(format.Date(*t.NextCheckAt, now))
	}
	return text
}
