package catalog

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// What the summary of a collection says about one tape.

// tapesOf returns every tape that has content of an entry, in any order. It is the only place that
// decides this: for the tape itself, for the page of a tape in tapeshelf, and for the menu and
// the links that lead there.
//
// A tape has content of a file if one of its versions is on it and was read back, and of a
// folder if it has something from below it. Under which path that was written does not matter,
// because a file can have been moved since, or be a duplicate of one that was written. Two things
// say nothing: a path with File.NeverHere, and for its folder an empty file, because all of them
// have the same content.
//
// asked are the tapes that the caller wants to know about.
func (t Tx) tapesOf(e ViewedEntry, asked []int64) ([]int64, error) {
	if e.Folder == 0 || !slices.ContainsFunc(asked, func(tape int64) bool { return !slices.Contains(e.Tapes, tape) }) {
		return e.Tapes, nil
	}
	// Tapes does not name every tape with files that were moved into the folder.
	below, err := t.q.ListTapesBelow(t.ctx, e.Folder)
	return distinct(slices.Concat(e.Tapes, below)), err
}

// SummaryEntriesOnTape returns the entries of a run that come after a path and of which a tape
// has content, as ViewedEntries does. A run is over when there are fewer than limit.
func (c *Catalog) SummaryEntriesOnTape(ctx context.Context, collection, run, tape int64, after string, limit int) (entries []ViewedEntry, err error) {
	asked := []int64{tape}
	for len(entries) < limit {
		page, err := c.ViewedEntries(ctx, collection, run, after, summaryAtOnce)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			after = e.Path
			tapes, err := In(ctx, c.store.Read()).tapesOf(e, asked)
			if err != nil {
				return nil, err
			}
			if len(entries) < limit && slices.Contains(tapes, tape) {
				if !slices.Contains(e.Tapes, tape) {
					e.Tapes = slices.Sorted(slices.Values(append(e.Tapes, tape)))
				}
				entries = append(entries, e)
			}
		}
		if len(page) < summaryAtOnce {
			break
		}
	}
	return entries, nil
}

// CountSummaryEntries returns how many entries of a run each tape has. It goes through all of
// them, so ask again only when SummaryState is another one.
func (c *Catalog) CountSummaryEntries(ctx context.Context, collection, run int64) (map[int64]int64, error) {
	state, err := c.summaryState(ctx, collection)
	if err != nil {
		return nil, err
	}
	asked := make([]int64, len(state.tapes))
	for i, t := range state.tapes {
		asked[i] = t.TapeID
	}
	counts := map[int64]int64{}
	for after := ""; ; {
		page, err := c.ViewedEntries(ctx, collection, run, after, summaryAtOnce)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			after = e.Path
			tapes, err := In(ctx, c.store.Read()).tapesOf(e, asked)
			if err != nil {
				return nil, err
			}
			for _, tape := range tapes {
				counts[tape]++
			}
		}
		if len(page) < summaryAtOnce {
			return counts, nil
		}
	}
}

// summaryNear is how many files of a tape HasSummaryEntry looks at.
const summaryNear = 1000

// HasSummaryEntry says quickly whether a tape has an entry of the last run. It only looks at the
// first files of the tape, so false means that CountSummaryEntries must say it.
func (c *Catalog) HasSummaryEntry(ctx context.Context, collection, run, tape int64) (has bool, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		path, err := q.FindSummaryEntryNearTape(ctx, gen.FindSummaryEntryNearTapeParams{Tape: tape, Count: summaryNear, Collection: collection, Run: run})
		if err != nil {
			return ignoreMissing(err)
		}
		row, err := q.FindCurrentSummary(ctx, gen.FindCurrentSummaryParams{CollectionID: collection, Path: path})
		if err != nil {
			return ignoreMissing(err) // the run does not count any more
		}
		e, err := toSummaryEntry(row)
		if err != nil {
			return err
		}
		one := []ViewedEntry{{SummaryEntry: e}}
		if err := In(ctx, q).places(one); err != nil {
			return err
		}
		tapes, err := In(ctx, q).tapesOf(one[0], []int64{tape})
		has = slices.Contains(tapes, tape)
		return err
	})
	return has, err
}

// unverifiedAtMost is how far a SummaryState counts the files that nobody has read back.
const unverifiedAtMost = 10_000

type summaryState struct {
	root  gen.GetSummaryStateRow
	tapes []gen.ListTapeStatesRow
}

func (c *Catalog) summaryState(ctx context.Context, collection int64) (s summaryState, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		if s.root, err = q.GetSummaryState(ctx, collection); err != nil {
			return ignoreMissing(err) // it has no files
		}
		s.tapes, err = q.ListTapeStates(ctx, gen.ListTapeStatesParams{Dir: s.root.Root, Count: unverifiedAtMost})
		return err
	})
	return s, err
}

// SummaryState returns a text that is another one when the counts of CountSummaryEntries can be
// others, for the same run. It decides nothing about any entry, and is a matter of some rows.
// While a job reads a tape with many files back, the text can stay as it is; it changes at the
// end.
func (c *Catalog) SummaryState(ctx context.Context, collection int64) (string, error) {
	s, err := c.summaryState(ctx, collection)
	return fmt.Sprint(s), err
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
