package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// TapesToBuy says how many blank tapes somebody has to buy. needed is how many are going to
// be written, have is how many of them are there, and spare is how many should be left
// afterwards. What needs no tape needs no spare one either.
//
// Every page that says "Buy N more" has the number from here: the plan, Overview, the copy
// of a tape and the rebuild of a lost one.
func TapesToBuy(needed, have, spare int) int {
	if needed == 0 {
		return 0
	}
	return max(0, needed+spare-have)
}

// BlankTapes returns how many blank tapes there are, or 0 if nobody has counted them.
func (a *App) BlankTapes(ctx context.Context) (int, error) {
	b, err := a.library.BlankTapes(ctx)
	return orZero(b.Count), err
}

// BlankShelf returns the same with more detail: whether somebody has counted them at all, and how
// many of them the jobs in the queue were promised.
func (a *App) BlankShelf(ctx context.Context) (library.Blank, error) {
	return a.library.BlankTapes(ctx)
}

// SetBlankTapes records how many blank tapes there are. tapeshelf takes off each one that
// it formats, so nobody has to do that.
func (a *App) SetBlankTapes(ctx context.Context, n int) (int, error) {
	return n, a.library.SetBlankTapes(ctx, n)
}

func orZero(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}
