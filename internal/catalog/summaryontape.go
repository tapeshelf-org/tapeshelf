package catalog

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// What the summary of a collection says about one tape.

// SummaryEntriesOnTape returns the entries of a run that come after a path and of which a tape
// has content, as ViewedEntries does. The package ontape writes these to the tape, and whoever
// shows what a tape has must ask here too, so that both always agree. A run is over when there
// are fewer than limit.
//
// A tape has content of a file if one of its versions is on it and was read back, and of a
// folder if it has something from below it. Under which path that was written does not matter,
// because a file can have been moved since, or be a duplicate of one that was written. Only an
// empty file says nothing about its folder, because all of them have the same content.
func (c *Catalog) SummaryEntriesOnTape(ctx context.Context, collection, run, tape int64, after string, limit int) (entries []ViewedEntry, err error) {
	for len(entries) < limit {
		page, err := c.ViewedEntries(ctx, collection, run, after, summaryAtOnce)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			after = e.Path
			has := slices.Contains(e.Tapes, tape)
			if !has && e.Folder != 0 {
				// Tapes does not name every tape with files that were moved into the folder.
				on, err := c.store.Read().FolderIsOnTape(ctx, gen.FolderIsOnTapeParams{Dir: e.Folder, Tape: tape})
				if err != nil {
					return nil, err
				}
				if has = on != 0; has {
					e.Tapes = slices.Sorted(slices.Values(append(e.Tapes, tape)))
				}
			}
			if has && len(entries) < limit {
				entries = append(entries, e)
			}
		}
		if len(page) < summaryAtOnce {
			break
		}
	}
	return entries, nil
}

// TapeSummary is what the catalog knows about the summary that is on a tape itself.
type TapeSummary struct {
	GeneratedAt time.Time // by the exporter
	Entries     int64
}

// TapeSummary returns what a tape has, or nil if it has no summary: its collection had none
// when something was written to it for the last time.
func (c *Catalog) TapeSummary(ctx context.Context, tape int64) (*TapeSummary, error) {
	r, err := c.store.Read().GetTapeSummary(ctx, tape)
	if err != nil {
		return nil, ignoreMissing(err)
	}
	return &TapeSummary{time.Unix(r.GeneratedAt, 0), r.Entries}, nil
}

// SetTapeSummary stores that, after a successful Sync of the tape. nil means that it has none.
func (c *Catalog) SetTapeSummary(ctx context.Context, tape int64, s *TapeSummary) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		if s == nil {
			return q.DeleteTapeSummary(ctx, tape)
		}
		return q.SetTapeSummary(ctx, gen.SetTapeSummaryParams{TapeID: tape, GeneratedAt: s.GeneratedAt.Unix(), Entries: s.Entries})
	})
}
