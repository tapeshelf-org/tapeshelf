package fixture

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// The exporter that the owner of the mockups has for Retro Games.
const romm = "http://romm-exporter:8080"

// Summary returns what the exporter of a collection has said. Only Retro Games has one.
func (a *App) Summary(ctx context.Context, id string) (*describing.Summary, error) {
	c, err := a.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	s := &describing.Summary{Collection: id, Exporter: c.Settings.Exporter}
	if s.Exporter != nil {
		s.Last = &catalog.Summary{
			Run: 4, At: on(19, 0), Reason: summary.ForUpdate, Took: 48 * time.Second, Address: romm, Exporter: summary.Program{Name: "romm", Version: "0.1"},
			GeneratedAt: on(19, 0), Entry: summary.Noun{One: "game", Many: "games"}, Entries: 1790, Pictures: 1716, ItemsWithout: 256,
		}
	}
	return s, nil
}

func (a *App) UpdateSummary(context.Context, string) (*describing.Summary, error) {
	return nil, Refused()
}

func (a *App) TestExporter(context.Context, string, *string) (*describing.Tested, error) {
	return nil, Refused()
}

// describe gives a collection the exporter of the mockups.
func (h *household) describe(id string) {
	h.collection(id).Settings.Exporter = &collection.ExporterSettings{Address: romm, TimeLimit: 10, MaxBundle: 2 << 30}
}
