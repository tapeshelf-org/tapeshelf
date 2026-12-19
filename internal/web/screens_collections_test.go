package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var collectionsBuilders = map[string]builder{
	"Collections": {"GET", routes.Collections(), "GET /collections"},

	"CollectionNew": {"GET", routes.CollectionNew(), "GET /collections/new"},

	"CollectionSettings": {"GET", routes.CollectionSettings("a b/c"), "GET /collections/{id}/settings"},

	"CollectionArchive": {"POST", routes.CollectionArchive("a b/c"), "POST /collections/{id}/archive"},

	"Changes": {"GET", routes.Changes(), "GET /changes"},
}
