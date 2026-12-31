package library

import (
	"context"
	"fmt"
	"time"
)

// Written is how much of what is on a tape was written in some time.
type Written struct {
	Tape  string
	Bytes int64
}

// WrittenSince returns the tapes on which something was written since a time, by number. Only
// what was read back counts.
func (l *Library) WrittenSince(ctx context.Context, since time.Time) ([]Written, error) {
	rows, err := l.store.Read().ListWrittenSince(ctx, new(since.Unix()))
	if err != nil {
		return nil, fmt.Errorf("add up what was written: %w", err)
	}
	all := make([]Written, len(rows))
	for i, r := range rows {
		all[i] = Written{id(r.Prefix, r.Number, r.Digits), r.Bytes}
	}
	return all, nil
}

// HadTapes says whether something was read back on a tape that does not count any more: it is lost, damaged,
// destroyed, replaced or retired. It also says so after a recovery of the catalog.
func (l *Library) HadTapes(ctx context.Context) (bool, error) {
	had, err := l.store.Read().WasReadBackOnGoneTape(ctx)
	if err != nil {
		return false, fmt.Errorf("look whether an earlier tape was read back: %w", err)
	}
	return had, nil
}
