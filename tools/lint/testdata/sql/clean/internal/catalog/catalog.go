package catalog

import (
	"database/sql"
	"errors"
)

// "No row" and "no value" are results, which a domain may look at.
func missing(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func size(n sql.NullInt64) int64 { return n.Int64 }
