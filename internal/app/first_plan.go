package app

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// FirstPlan is the first archive: which collection goes on tape in which order, and how
// many tapes that takes. The setup shows it, and Overview on the first day.
//
// What a collection takes comes from the package plan. Everything that depends on the
// order, or on what is kept for Later, is computed by the methods, so a collection that
// goes to Later is out of every number.
type FirstPlan struct {
	// Order has the collections in the order of writing. The first tape gets the first one.
	Order []FirstPlanRow
	// Later are those for which no tape is planned yet. Nothing here counts them.
	Later []FirstPlanRow
	// Suggested means that Order is the one that tapeshelf has suggested.
	Suggested bool
	// Generation is that of the new tapes, or 0 if no drive writes one. Then nobody knows
	// how many tapes it takes, or how long.
	Generation tape.Generation
	// FullWrite and FullRead are how long it takes to write a full tape and to read it back.
	FullWrite, FullRead time.Duration
	// Blank are the tapes on the shelf, as the user has counted them.
	Blank int
	// Begun is how many tapes of the plan were taken from the shelf already.
	Begun int
}

// FirstPlanRow is a collection in the plan.
type FirstPlanRow struct {
	Collection string
	Bytes      int64 // that are written
	Tapes      int   // new ones, also those that have begun
	Write      time.Duration
	Read       time.Duration // to compare everything with its checksum afterwards
}

// spareTapes is how many blank tapes there should be when everything is written: what is
// new needs one sooner or later.
const spareTapes = 1

// Bytes returns how much is written.
func (p FirstPlan) Bytes() (sum int64) {
	for _, r := range p.Order {
		sum += r.Bytes
	}
	return sum
}

// Needed returns how many tapes the plan takes, with those that have begun.
func (p FirstPlan) Needed() (sum int) {
	for _, r := range p.Order {
		sum += r.Tapes
	}
	return sum
}

// Time returns how long the drive works for the whole plan.
func (p FirstPlan) Time() (sum time.Duration) {
	for _, r := range p.Order {
		sum += r.Write + r.Read
	}
	return sum
}

// Tapes returns which tapes of the plan, counted from 1, a row of Order gets. Both are 0 if
// it gets none. A tape never has two collections.
func (p FirstPlan) Tapes(row int) (first, last int) {
	for _, r := range p.Order[:row] {
		last += r.Tapes
	}
	if p.Order[row].Tapes == 0 {
		return 0, 0
	}
	return last + 1, last + p.Order[row].Tapes
}

// Have returns how many tapes there are for the plan: on the shelf, and begun.
func (p FirstPlan) Have() int { return p.Blank + p.Begun }

// Missing returns how many more tapes it takes to write everything.
func (p FirstPlan) Missing() int { return max(0, p.Needed()-p.Have()) }

// Spare returns how many of ToBuy are for what is new later.
func (p FirstPlan) Spare() int { return p.ToBuy() - p.Missing() }

// ToBuy returns Missing, and a tape to spare if none would be left. A plan that needs no
// tape needs no spare one either.
func (p FirstPlan) ToBuy() int {
	if p.Needed() == 0 {
		return 0
	}
	return max(0, p.Needed()+spareTapes-p.Have())
}

// FirstDay is for Overview between the end of the setup and the first tape that is
// complete. docs/product.md, "Setup and first day", has the rule.
type FirstDay struct {
	Plan FirstPlan
	// Left is how long the drive still works for the plan.
	Left time.Duration
	// Hidden means that the user does not want to see the list of what is left to do.
	Hidden bool
	// Tested is the channel through which a test message got, or "" if none did.
	Tested notify.Channel
	// LabelsPrinted means that the tapes that are there have labels.
	LabelsPrinted bool
}
