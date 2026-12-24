package fixture

import (
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
)

// ChainOutlook counts as the application does, with the sizes of the household.
func (a *App) ChainOutlook(_ context.Context, id string, set collection.Changes, more catalog.Amount) (*collection.ChainOutlook, error) {
	settings, copies := *app.DefaultSettings(collection.Snapshot).Snapshot, 1
	generation := collection.TapesFor(a.home.drives).New
	if id == "" {
		return collection.OutlookOf(settings, copies, set, generation, more, nil)
	}
	i := slices.IndexFunc(a.home.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		return nil, noCollection(id)
	}
	c := a.home.collections[i]
	if c.Settings.Snapshot != nil {
		settings = *c.Settings.Snapshot
	}
	more.Add(catalog.Amount{Files: c.Statistics.Files, Bytes: c.Statistics.Bytes})
	var taken []catalog.Snapshot
	for _, s := range c.snapshots {
		taken = append(taken, catalog.Snapshot{Full: s.Full, Bytes: s.SizeBytes, New: s.New, Changed: s.Changed})
	}
	o, err := collection.OutlookOf(settings, c.Copies, set, generation, more, collection.Lately(taken))
	if err != nil || c.Kind != collection.Snapshot {
		return o, err
	}
	o.Stored = settings.ChainTapes
	if len(taken) > 0 && generation > 0 { // the last tape with snapshots has room for more
		o.Tapes = append(slices.Clone(c.snapshots[0].Needs), c.snapshots[0].Tape)
		o.Next = &collection.ChainNext{Amount: *o.Each}
		o.NextStored = o.Next
		if set.Snapshot != nil && set.Snapshot.ChainTapes != nil && *set.Snapshot.ChainTapes < len(o.Tapes) {
			o.Next = &collection.ChainNext{Amount: o.Full, NewTape: true, NewChain: true}
		}
	}
	return o, nil
}
