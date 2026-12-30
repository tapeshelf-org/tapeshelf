package collections

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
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
	Skipped  string // the patterns of which nobody knows how much they left out, or ""
	Unread   string // the patterns of which the amount lacks something, or ""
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
	if len(e.Skipped) > 0 {
		vm.Skipped = copy.LeftOutSkipped(strings.Join(e.Skipped, ", "), len(e.Skipped) == 1)
	}
	if len(e.Unread) > 0 {
		vm.Unread = copy.LeftOutUnread(strings.Join(e.Unread, ", "))
	}
	var later []string
	for _, p := range e.Patterns {
		if !slices.Contains(e.Skipped, p) && !slices.ContainsFunc(e.Counted, func(c scan.LeftOut) bool { return c.Pattern == p }) {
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

// LeaveOutBtn is the button that leaves out a folder on purpose, for a fragment of any page.
func LeaveOutBtn(folder, target string) *ui.Action {
	return &ui.Action{
		Label: copy.CollectionUndecidedLeaveOut, Of: format.Path(folder), URL: routes.Exclusions(), Method: "PUT", Name: fieldLeaveOut, Value: folder, Target: "#" + target, Size: ui.Size32,
	}
}
