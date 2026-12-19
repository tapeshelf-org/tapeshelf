package store

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

func open() (*sql.DB, error) { return sql.Open("sqlite", "catalog.db") }
