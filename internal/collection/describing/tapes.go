package describing

import (
	"context"
	"errors"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// This file says which tapes have entries of the last good summary, and how many, for the page
// of one tape and for the links to it. What a tape has is decided in the package catalog, where
// the tape itself gets its entries from. That means going through all entries, which takes
// seconds for 200,000 of them. So the counts are kept as long as they hold, and a link only asks
// whether there is one entry, which the first files of a tape usually say at once.

// OfTape is what the last good summary of a collection says about one of its tapes. The tape can
// also be lost, lent or replaced.
type OfTape struct {
	Tape    library.Tape
	Entries int64
	// Own is the summary on the tape itself, or nil if it has none.
	Own *catalog.TapeSummary
}

// tapeCounts are the entries of each tape of a collection, by the numbers in the catalog.
type tapeCounts struct {
	run, entries, kept int64
	state              string // see catalog.SummaryState
	at                 time.Time
	took               time.Duration
	of                 map[int64]int64
}

// staleFor is how long the links use counts that may not hold any more, as a multiple of the
// time that counting takes. While a job writes, they would be counted again and again otherwise.
const staleFor = 30

var errNoTape = fault.New(fault.NotFound, "The collection has no such tape.")

// summarized returns a collection and its last good summary, or nil for the summary if there is
// none to show.
func (s *Service) summarized(ctx context.Context, id string) (c collection.Described, last *catalog.Summary, err error) {
	if c, err = s.Collections.Described(ctx, id); err != nil {
		return c, nil, err
	}
	if last, err = s.Catalog.Summary(ctx, c.Row); err != nil || last == nil || last.Run == 0 {
		return c, nil, err
	}
	return c, last, nil
}

func (s *Service) countsOf(collection int64, last *catalog.Summary) *tapeCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.onTapes[collection]
	if n == nil || n.run != last.Run || n.entries != last.Entries || n.kept != last.Kept {
		return nil
	}
	return n
}

// entriesOfTapes returns how many entries each tape of a collection has. If another run takes the place
// of this one meanwhile, the error is catalog.ErrOtherRun.
func (s *Service) entriesOfTapes(ctx context.Context, collection int64, last *catalog.Summary) (map[int64]int64, error) {
	current := func() (*tapeCounts, string, error) {
		state, err := s.Catalog.SummaryState(ctx, collection)
		if n := s.countsOf(collection, last); err == nil && n != nil && n.state == state {
			return n, state, nil
		}
		return nil, state, err
	}
	if n, _, err := current(); n != nil || err != nil {
		return n.tapes(), err
	}
	s.counting.Lock() // whoever waits here finds what the others have counted
	defer s.counting.Unlock()
	n, state, err := current()
	if n != nil || err != nil {
		return n.tapes(), err
	}
	started := time.Now()
	of, err := s.Catalog.CountSummaryEntries(ctx, collection, last.Run)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onTapes[collection] = &tapeCounts{run: last.Run, entries: last.Entries, kept: last.Kept, state: state, at: time.Now(), took: time.Since(started), of: of}
	return of, nil
}

func (n *tapeCounts) tapes() map[int64]int64 {
	if n == nil {
		return nil
	}
	return n.of
}

// HasEntry says whether the last good summary has an entry for a tape, for a link to the page of
// the tape. It is quick unless the first files of the tape have no entry.
func (s *Service) HasEntry(ctx context.Context, t library.Tape) (bool, error) {
	c, last, err := s.summarized(ctx, t.Collection)
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return false, nil
	}
	if last == nil || err != nil {
		return false, err
	}
	return s.hasEntry(ctx, c.Row, last, t.Row)
}

func (s *Service) hasEntry(ctx context.Context, collection int64, last *catalog.Summary, tape int64) (bool, error) {
	if n := s.countsOf(collection, last); n != nil && time.Since(n.at) < staleFor*n.took {
		return n.of[tape] > 0, nil
	}
	if has, err := s.Catalog.HasSummaryEntry(ctx, collection, last.Run, tape); has || err != nil {
		return has, err
	}
	of, err := s.entriesOfTapes(ctx, collection, last)
	if errors.Is(err, catalog.ErrOtherRun) {
		return false, nil // the event of the new one follows
	}
	return of[tape] > 0, err
}

// TapesWithEntries returns the tapes of a collection for which the last good summary has an
// entry.
func (s *Service) TapesWithEntries(ctx context.Context, id string) (some []library.Tape, err error) {
	c, last, err := s.summarized(ctx, id)
	if last == nil || err != nil {
		return nil, err
	}
	all, err := s.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		if t.Collection != id {
			continue
		}
		has, err := s.hasEntry(ctx, c.Row, last, t.Row)
		if err != nil {
			return nil, err
		}
		if has {
			some = append(some, t)
		}
	}
	return some, nil
}

// tape returns a tape of a collection, or a fault.NotFound. It can be lost or replaced.
func (s *Service) tape(ctx context.Context, id, tape string) (library.Tape, error) {
	all, err := s.Tapes(ctx)
	if err != nil {
		return library.Tape{}, err
	}
	for _, t := range all {
		if t.ID == tape && t.Collection == id {
			return t, nil
		}
	}
	return library.Tape{}, errNoTape
}

// OfTape returns what the last good summary says about a tape of a collection, or a
// fault.NotFound if the collection has no such tape.
func (s *Service) OfTape(ctx context.Context, id, tape string) (*OfTape, error) {
	c, last, err := s.summarized(ctx, id)
	if err != nil {
		return nil, err
	}
	t, err := s.tape(ctx, id, tape)
	if err != nil {
		return nil, err
	}
	result := &OfTape{Tape: t}
	if result.Own, err = s.Catalog.TapeSummary(ctx, t.Row); err != nil || last == nil {
		return result, err
	}
	of, err := s.entriesOfTapes(ctx, c.Row, last)
	if err != nil && !errors.Is(err, catalog.ErrOtherRun) {
		return nil, err
	}
	result.Entries = of[t.Row]
	return result, nil
}
