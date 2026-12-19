package catalog

import (
	db "database/sql"

	_ "modernc.org/sqlite"
)

func open() (*db.DB, error) { return db.Open("sqlite", "catalog.db") }
