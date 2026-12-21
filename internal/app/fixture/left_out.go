package fixture

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
)

// Exclusions returns the folders that are left out on purpose, and the patterns of names
// with the 3.2 GB of the mockup of the setup.
func (a *App) Exclusions(context.Context) (*app.Exclusions, error) {
	e := &app.Exclusions{Paths: []string{}}
	for _, n := range leftOut() {
		e.Paths = append(e.Paths, n.Path)
	}
	for _, p := range []scan.LeftOut{
		{Pattern: "node_modules/", Amount: catalog.Amount{Files: 48_211, Bytes: 2_100_000_000}},
		{Pattern: ".cache/", Amount: catalog.Amount{Files: 9_140, Bytes: 800_000_000}},
		{Pattern: ".Trash*/", Amount: catalog.Amount{Files: 312, Bytes: 260_000_000}},
		{Pattern: "*.tmp", Amount: catalog.Amount{Files: 57, Bytes: 38_000_000}},
		{Pattern: "Thumbs.db", Amount: catalog.Amount{Files: 96, Bytes: 1_400_000}},
		{Pattern: ".DS_Store", Amount: catalog.Amount{Files: 1_204, Bytes: 600_000}},
	} {
		e.Patterns = append(e.Patterns, p.Pattern)
		e.Counted = append(e.Counted, p)
	}
	e.CountedAt = a.home.scan.StartedAt
	return e, nil
}

func (a *App) SetExclusions(context.Context, app.ExclusionsChange) (*app.Exclusions, error) {
	return nil, Refused()
}
