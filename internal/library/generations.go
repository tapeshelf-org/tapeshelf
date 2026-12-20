package library

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file keeps what somebody has chosen for the move to a newer generation of tapes. The rules are
// in docs/product.md, "Drive changes and migration", and the package collection follows them.

// Leave says that an open tape gets nothing new any more, or that it does again. It stays open until
// the next volume begins, because a closed tape is never opened again, and somebody may still change
// their mind. Nothing happens to a tape that is full.
func (t *Tx) Leave(id string, leaving bool) error {
	row, err := t.counting(id)
	if err != nil || row.FullAt != nil || (row.Leaving == 1) == leaving {
		return err
	}
	row.Leaving = 0
	if leaving {
		row.Leaving = 1
	}
	t.changed(row)
	return t.q.SetTapeLeaving(t.ctx, gen.SetTapeLeavingParams{Leaving: row.Leaving, ID: row.ID})
}

// GenerationPlan is the last plan for another generation that somebody has applied.
type GenerationPlan struct {
	Generation tape.Generation
	AppliedAt  time.Time
}

// AppliedPlan returns the last plan that was applied, or nil.
func AppliedPlan(ctx context.Context, q *gen.Queries) (*GenerationPlan, error) {
	row, err := q.GetGenerationPlan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &GenerationPlan{tape.Generation(row.Generation), time.Unix(row.AppliedAt, 0)}, nil
}

// PlanApplied stores that a plan for a generation is applied now.
func (t *Tx) PlanApplied(g tape.Generation) error {
	return t.q.SetGenerationPlan(t.ctx, gen.SetGenerationPlanParams{Generation: int64(g), AppliedAt: t.now.Unix()})
}

// FreeNumbers returns the next numbers for new tapes that no job was promised. NextNumbers also has
// those.
func (t *Tx) FreeNumbers(n int) (ids []string, err error) {
	for from := int64(1); len(ids) < n; {
		l, err := t.following(from, func(row *gen.Tape) bool { return row == nil })
		if err != nil {
			return nil, err
		}
		ids = append(ids, l.String())
		from = l.number + 1
	}
	return ids, nil
}

// FreeNumbers is the method of Tx in a transaction of its own.
func (l *Library) FreeNumbers(ctx context.Context, n int) ([]string, error) {
	return query(ctx, l, func(t *Tx) ([]string, error) { return t.FreeNumbers(n) })
}

// BarcodeOf returns the barcode of the tape with a number if it is an ordinary one of a generation,
// or "".
func BarcodeOf(id string, g tape.Generation) string {
	digits := strings.TrimLeft(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	number, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return ""
	}
	code, err := barcode(strings.TrimSuffix(id, digits), number, g, tape.Ordinary)
	if err != nil {
		return ""
	}
	return code
}
