package fixture

import (
	"context"
	"fmt"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// onTape is what only the pages about tapes show of one.
type onTape struct {
	oldest, newest time.Time // of its files
	packs, packed  int64
	snapshots      int
	loads          int
}

// tapeDetails are those of everyday, and of migration. A copy has the same files as its
// original, but not the same loads.
var tapeDetails = map[string]onTape{
	"T001": {oldest: at(2021, 3, 1, 0, 0), newest: at(2025, 11, 30, 0, 0), loads: 7},
	"T002": {oldest: at(2014, 6, 1, 0, 0), newest: at(2018, 9, 1, 0, 0), loads: 6},
	"T003": {oldest: at(2010, 5, 1, 0, 0), newest: at(2021, 12, 31, 0, 0), loads: 4},
	"T004": {oldest: at(2019, 2, 1, 0, 0), newest: at(2026, 10, 4, 0, 0), loads: 8},
	"T005": {oldest: at(2022, 1, 1, 0, 0), newest: at(2026, 9, 28, 0, 0), loads: 11},
	"T006": {oldest: at(2025, 12, 2, 0, 0), newest: at(2026, 7, 12, 0, 0), loads: 12},
	"T007": {oldest: at(1996, 1, 1, 0, 0), newest: at(2026, 12, 10, 0, 0), loads: 9, packs: 1384, packed: 367_212},
	"T008": {oldest: at(2026, 7, 18, 0, 0), newest: at(2026, 12, 18, 0, 0), loads: 14},
	"T009": {oldest: at(2012, 4, 1, 0, 0), newest: at(2026, 9, 29, 0, 0), loads: 4, snapshots: 3},
	"T101": {loads: 2},
	"T102": {loads: 2},
}

// original returns the tape with the first copy of the same volume.
func (h *household) original(t library.Tape) string {
	if t.Copy > 1 {
		if first := h.copyOf(t.Collection, t.Volume, 1); first.State == library.CopyWritten {
			return first.Tape
		}
	}
	return t.ID
}

// TapeContents has an entry for every tape. The copy of the catalog on a tape is from
// the last time that something was written to it.
func (a *App) TapeContents(context.Context) (map[string]app.TapeContents, error) {
	h, all := a.home, map[string]app.TapeContents{}
	for _, t := range h.tapes {
		first := h.original(t)
		c := app.TapeContents{Items: h.contents[first].items, Files: h.contents[first].files}
		if a.scenario != FreshInstall {
			d := h.details[first]
			c.Oldest, c.Newest, c.Packs, c.Packed, c.Snapshots = &d.oldest, &d.newest, d.packs, d.packed, d.snapshots
			c.Loads = h.details[t.ID].loads
		}
		if t.WrittenAt != nil {
			c.CatalogAt = t.WrittenAt
			for _, other := range h.tapes {
				if !other.FormattedAt.After(*t.WrittenAt) {
					c.CatalogTapes++
				}
			}
		}
		all[t.ID] = c
	}
	needs := map[string][]string{}
	for _, c := range h.collections {
		for _, one := range c.snapshots {
			needs[one.Tape] = append(needs[one.Tape], one.Needs...)
		}
	}
	app.AddNeeds(all, h.tapes, needs)
	return all, nil
}

// BlankTapes returns how many are on the shelf, as the user has counted them.
func (a *App) BlankTapes(context.Context) (int, error) { return a.home.blank, nil }

// BlankShelf returns the same, and how many the jobs in the queue were promised.
func (a *App) BlankShelf(context.Context) (library.Blank, error) {
	return library.Blank{Count: &a.home.blank, Promised: len(a.home.promised)}, nil
}

// CopiesNotQueued returns the copies that are missing.
func (a *App) CopiesNotQueued(context.Context) ([]app.CopyDue, error) { return a.home.copiesDue(), nil }

// ChainsNotQueued returns nothing, because the household keeps one copy of its snapshots.
func (a *App) ChainsNotQueued(context.Context) ([]app.ChainDue, error) { return nil, nil }

// TapesReady says when the jobs in the queue are done with their tapes.
func (a *App) TapesReady(context.Context) (map[string]time.Duration, error) {
	_, ready := a.home.tapeTimes()
	return ready, nil
}

// SecondCopies says what would follow if a collection kept two copies.
func (a *App) SecondCopies(ctx context.Context, id string) (app.SecondCopies, error) {
	c, err := a.Collection(ctx, id)
	if err != nil {
		return app.SecondCopies{}, err
	}
	s := app.SecondCopiesOf(*c)
	s.Takes, s.Blank = 3*reading(s.Bytes), a.Totals().BlankTapes
	s.Blank.ForCopies += s.Tapes()
	s.Blank.ToBuy = app.TapesToBuy(s.Blank.Needed(), s.Blank.Blank, 0) // as in Totals
	return s, nil
}

// SetBlankTapes is refused, as every other action.
func (a *App) SetBlankTapes(context.Context, int) (int, error) { return 0, Refused() }

// maxCopies is how many copies a volume can have.
const maxCopies = 3

// TapeCopyPlan says what copying a tape would do.
func (a *App) TapeCopyPlan(ctx context.Context, id string) (app.TapeCopyPlan, error) {
	t, err := a.Tape(ctx, id)
	if err != nil {
		return app.TapeCopyPlan{}, err
	}
	h := a.home
	c := h.collection(t.Collection)
	p := app.TapeCopyPlan{From: t, Items: h.contents[h.original(t)].items, Keeps: c.Copies, Blank: h.blank, BlankPlanned: len(h.promised), Notifies: true}
	var next library.Copy
	for number := 1; next.Number == 0; number++ {
		switch one := h.copyOf(t.Collection, t.Volume, number); one.State {
		case library.CopyWritten:
			p.Has++
		default:
			next = one
		}
	}
	switch {
	case t.Condition != library.OK:
		p.Block = app.CopyNotCounted
	case c.Kind == collection.Snapshot:
		p.Block = app.CopyOwnChain
	case !t.Full:
		p.Block = app.CopyWhenFull
	case next.Number > maxCopies:
		p.Block = app.CopyEnough
	}
	if p.Block != "" {
		return p, nil
	}

	p.Copy, p.Wanted = next.Number, next.Number <= c.Copies
	p.To = next.Tape
	if p.To == "" { // the original + 100, or + 200
		p.To = fmt.Sprintf("T%d%s", next.Number-1, h.original(t)[2:])
	}
	p.Place, p.Trip = h.copyPlace(c, next.Number), h.tripOf(p.To)
	p.PlaceIsSet = next.Number-2 < len(c.CopyPlaces)
	for i, change := range h.tapeChanges() {
		if change.Tape != p.To {
			continue
		}
		if p.Job, err = a.Job(ctx, change.Job); err != nil {
			return p, err
		}
		p.In = change.In
		if i > 0 {
			p.After = h.tapeChanges()[i-1].Name
		}
	}

	working := 0
	for _, d := range h.drives {
		if d.State != drives.StateNew && d.Generation.Writes(t.Generation) {
			working++
		}
	}
	_, speed := t.Generation.Native()
	pass := time.Duration(t.Usage.Used()/speed) * time.Second
	p.Direct, p.Write, p.Check = working > 1, pass, pass
	if !p.Direct {
		p.Read = pass
		p.Staging = app.Staging{Dir: stagingDir, Needed: t.Usage.Used(), Free: h.stagingFree()}
	}
	return p, nil
}

// copyPlace is where a copy goes: to the place in the settings, or else to the first one
// without a drive.
func (h *household) copyPlace(c *collected, number int) string {
	if i := number - 2; i < len(c.CopyPlaces) {
		return c.CopyPlaces[i]
	}
	for _, p := range h.places {
		if !p.HasDrive {
			return p.ID
		}
	}
	return home
}
