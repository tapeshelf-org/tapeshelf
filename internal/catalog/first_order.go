package catalog

import "github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"

// FirstOrder returns the collections, by their numbers, in the order in which the user
// wants them to go on tape for the first time. It has all active collections, also those
// that came later, or it is empty because the user has not chosen an order.
func (t Tx) FirstOrder() ([]int64, error) { return t.q.ListFirstOrder(t.ctx) }

// SetFirstOrder replaces that order. Without any collection, there is none.
func (t Tx) SetFirstOrder(collections []int64) error {
	if err := t.q.DeleteFirstOrder(t.ctx); err != nil {
		return err
	}
	for i, id := range collections {
		if err := t.q.AddToFirstOrder(t.ctx, gen.AddToFirstOrderParams{CollectionID: id, Turn: int64(i + 1)}); err != nil {
			return err
		}
	}
	return nil
}
