package gen

// DB returns what the queries run on. It is for the few statements of the package store
// that sqlc cannot read, see store.Choose. sqlc does not write this file.
func (q *Queries) DB() DBTX { return q.db }
