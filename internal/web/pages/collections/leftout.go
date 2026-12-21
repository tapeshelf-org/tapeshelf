package collections

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// LeftOutID is the fragment with the patterns of names that are always left out. The step
// Your data of the setup and Settings › Catalog have it, in the box of LeftOutBox.
const LeftOutID = "left-out-patterns"

// PatternsVM is the list of patterns, and how much they left out.
type PatternsVM struct {
	ID       string
	Patterns []PatternVM
	None     string // when there is no pattern
	Amount   string // "" before a scan has counted
	Later    string // the patterns that no scan has counted yet, or ""
}

type PatternVM struct {
	Pattern string
	Remove  ui.Action
}

// NewPatterns makes the list. now is for the date of the scan.
func NewPatterns(e *app.Exclusions, now time.Time) PatternsVM {
	vm := PatternsVM{ID: LeftOutID}
	for _, p := range e.Patterns {
		vm.Patterns = append(vm.Patterns, PatternVM{Pattern: p, Remove: ui.Action{
			Label: copy.LeftOutRemove, Of: p, URL: routes.Exclusions(), Method: "PUT", Name: fieldRemovePattern, Value: p,
			Target: "#" + LeftOutID, Glyph: "×", Kind: ui.BtnBare,
		}})
	}
	if len(e.Patterns) == 0 {
		vm.None = copy.LeftOutNone
		return vm
	}
	if e.CountedAt == nil {
		vm.Amount = copy.LeftOutUncounted
		return vm
	}
	var sum catalog.Amount
	for _, c := range e.Counted {
		sum.Add(c.Amount)
	}
	vm.Amount = copy.LeftOutAmount(format.Bytes(sum.Bytes), format.At(*e.CountedAt, now))
	var later []string
	for _, p := range e.Patterns {
		if !slices.ContainsFunc(e.Counted, func(c scan.LeftOut) bool { return c.Pattern == p }) {
			later = append(later, p)
		}
	}
	if len(later) > 0 {
		vm.Later = copy.LeftOutLater(strings.Join(later, ", "), len(later) == 1)
	}
	return vm
}

// LeftOutApp is what the fragment needs.
type LeftOutApp interface {
	Exclusions(ctx context.Context) (*app.Exclusions, error)
}

// AddLeftOut registers the fragment LeftOutID, for the pages that have it. Handler.LeaveOut
// changes it. now is time.Now, except in tests.
func AddLeftOut(live *sse.Live, a LeftOutApp, now func() time.Time) {
	live.Add(LeftOutID, access.Read, func(ctx context.Context) (templ.Component, error) {
		e, err := a.Exclusions(ctx)
		if err != nil {
			return nil, err
		}
		return Patterns(NewPatterns(e, now())), nil
	}, events.SetupUpdated{}, events.ScanDone{})
}
