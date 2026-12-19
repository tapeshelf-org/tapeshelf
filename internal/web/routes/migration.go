package routes

import "net/url"

// The pages for a new generation of tapes.

func Migration() string { return "/migration" }

func MigrationPlan() string { return "/migration/collections" }

func MigrationVerify(collection string) string {
	return MigrationPlan() + "/" + url.PathEscape(collection)
}
