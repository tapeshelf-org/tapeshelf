package app

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
)

// What a form for a collection offers.

// LabelColour is a colour that a collection can have on its labels.
type LabelColour struct {
	Name label.Colour
	Hex  string // such as "#a23c7a"
}

// LabelColours returns the palette, in the order in which collections get the colours.
func LabelColours() []LabelColour {
	var all []LabelColour
	for _, c := range label.Colours() {
		all = append(all, LabelColour{c, c.Hex()})
	}
	return all
}

// LabelColourNamed returns the colour with a name. Any other name is returned as it is, so
// that CreateCollection refuses it.
func LabelColourNamed(name string) *label.Colour { return new(label.Colour(name)) }

// DefaultSettings returns what a new collection of a kind has if nobody says otherwise.
func DefaultSettings(kind collection.Kind) collection.Settings { return collection.Defaults(kind) }

// UnassignedFolder is a folder that belongs to no collection and is not left out on
// purpose either.
type UnassignedFolder struct {
	Path string // absolute
	// Whole means that nothing in the folder belongs to a collection or is left out.
	// Otherwise this is only what is left over there, such as the files directly in it.
	Whole  bool
	Amount *catalog.Amount // nil if no scan has looked into the folder
}

// ItemChoice is what is known about the items of a collection that no tape has completely.
// See "Choosing what goes on tape" in docs/product.md.
type ItemChoice struct {
	// NewLater means that new items wait until somebody ticks them.
	NewLater bool
	// Waiting are the items that go on tape, and Later those that are kept for later.
	Waiting, Later, LaterBytes int64
	// Since is when the first of those for later was found, if all of them are new: they
	// came after the first tape of the collection. It is nil if not, or if there are too
	// many to tell quickly.
	Since *time.Time
}

// ItemChoices returns the choice of each collection that has one, by its id. A snapshot
// has everything, so there is nothing to choose.
func (a *App) ItemChoices(ctx context.Context) (map[string]ItemChoice, error) {
	all, err := a.collections.List(ctx)
	if err != nil {
		return nil, err
	}
	since, err := a.collections.LaterSince(ctx)
	if err != nil {
		return nil, err
	}
	choices := map[string]ItemChoice{}
	for _, c := range all {
		if choice, ok := ItemChoiceOf(c); ok {
			if at, ok := since[c.ID]; ok {
				choice.Since = &at
			}
			choices[c.ID] = choice
		}
	}
	return choices, nil
}

// ItemChoiceOf returns the choice of a collection without Since, from the totals that it
// has anyway. It returns false for one that has no choice.
func ItemChoiceOf(c collection.Collection) (ItemChoice, bool) {
	if c.Settings.Archive == nil {
		return ItemChoice{}, false
	}
	s := c.Statistics
	return ItemChoice{
		NewLater: c.Settings.Archive.NewItems == collection.ItemsLater,
		Waiting:  s.WaitingItems, Later: s.LaterItems, LaterBytes: s.LaterBytes,
	}, true
}
