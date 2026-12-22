package catalog

// CountGoneOnTape counts what GoneOnTape returns, file by file, so that tests can compare the
// number that triggers keep with the rule.
func (t Tx) CountGoneOnTape(collection int64) (int64, error) {
	return t.q.CountGoneOnTapes(t.ctx, collection)
}
