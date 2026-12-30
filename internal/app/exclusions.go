package app

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
)

// Exclusions is what no collection gets: the folders that are left out on purpose, and the
// names that are always left out, with what these have left out. docs/product.md, "Names
// that are always left out", has the rules.
type Exclusions struct {
	Paths    []string // absolute
	Patterns []string // in their order
	// Counted has what each pattern of Patterns left out at the last scan that has counted,
	// in the same order. A pattern that is newer than that scan is not in it. CountedAt is
	// when the scan began, or nil if none has counted yet.
	Counted []scan.LeftOut
	// Skipped are the patterns of which that scan does not know how much they left out,
	// because it has not looked into a folder with snapshots. They are not in Counted.
	Skipped []string
	// Unread are the patterns of Counted whose amount is too low, because that scan could not
	// read a folder that they leave out.
	Unread    []string
	CountedAt *time.Time
}

// ExclusionsChange replaces the lists that are not nil.
type ExclusionsChange struct {
	Paths    []string
	Patterns []string
}

// Exclusions returns what is left out on purpose.
func (a *App) Exclusions(ctx context.Context) (*Exclusions, error) {
	paths, err := a.collections.Exclusions(ctx)
	if err != nil {
		return nil, err
	}
	patterns, err := a.collections.Patterns(ctx)
	if err != nil {
		return nil, err
	}
	out := &Exclusions{Paths: append([]string{}, paths...), Patterns: patterns, Counted: []scan.LeftOut{}, Skipped: []string{}, Unread: []string{}}
	if a.scanner == nil {
		return out, nil
	}
	status, err := a.scanner.Status(ctx)
	if err != nil || status.Counted == nil {
		return out, err
	}
	out.CountedAt = &status.Counted.At
	for _, p := range patterns {
		i := slices.IndexFunc(status.Counted.Patterns, func(c scan.LeftOut) bool { return c.Pattern == p })
		switch {
		case i < 0:
		case status.Counted.Patterns[i].Skipped:
			out.Skipped = append(out.Skipped, p)
		default:
			out.Counted = append(out.Counted, status.Counted.Patterns[i])
			if status.Counted.Patterns[i].Unread {
				out.Unread = append(out.Unread, p)
			}
		}
	}
	return out, nil
}

// SetExclusions replaces the folders that are left out on purpose, or the patterns of
// names, or both, and returns what is left out then. A folder takes its files out of the
// collections at once; a pattern at the next scan, which this does not start.
func (a *App) SetExclusions(ctx context.Context, change ExclusionsChange) (*Exclusions, error) {
	// The patterns are checked first, so that a fault changes nothing.
	if change.Patterns != nil {
		if _, err := collection.CheckPatterns(change.Patterns); err != nil {
			return nil, err
		}
	}
	if change.Paths != nil {
		if _, err := a.collections.SetExclusions(ctx, change.Paths); err != nil {
			return nil, err
		}
	}
	if change.Patterns != nil {
		if _, err := a.collections.SetPatterns(ctx, change.Patterns); err != nil {
			return nil, err
		}
	}
	return a.Exclusions(ctx)
}
