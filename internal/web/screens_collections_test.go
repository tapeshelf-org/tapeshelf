package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var collectionsBuilders = map[string]builder{
	"Collections":       {"GET", routes.Collections(), "GET /collections"},
	"CollectionFolders": {"POST", routes.CollectionFolders("a b/c"), "POST /collections/{id}/folders"},
	"CollectionArchive": {"POST", routes.CollectionArchive("a b/c"), "POST /collections/{id}/archive"},
	"Exclusions":        {"PUT", routes.Exclusions(), "PUT /storage/exclusions"},

	"CollectionNew":       {"GET", routes.CollectionNew(), "GET /collections/new"},
	"CollectionNewWith":   {"GET", routes.CollectionNewWith("/storage/a b&c"), "GET /collections/new"},
	"CollectionPreview":   {"POST", routes.CollectionPreview(), "POST /collections/preview"},
	"CollectionPreviewOf": {"POST", routes.CollectionPreviewOf("a b/c"), "POST /collections/preview"},

	"CollectionSettings":  {"GET", routes.CollectionSettings("a b/c"), "GET /collections/{id}/settings"},
	"Collection":          {"PATCH", routes.Collection("a b/c"), "PATCH /collections/{id}"},
	"CollectionStop":      {"POST", routes.CollectionStop("a b/c"), "POST /collections/{id}/stop"},
	"CollectionFolder":    {"DELETE", routes.CollectionFolder("a b/c", 12), "DELETE /collections/{id}/folders/{fid}"},
	"CollectionItems":     {"GET", routes.CollectionItems("a b/c"), "GET /collections/{id}/items"},
	"CollectionItemsWith": {"GET", routes.CollectionItemsWith("a b/c", routes.ItemsView{Folder: "/storage/a b&c", Show: "all", Names: "x"}), "GET /collections/{id}/items"},
	"CollectionChoice":    {"POST", routes.CollectionChoice("a b/c"), "POST /collections/{id}/choice"},

	"Changes":     {"GET", routes.Changes(), "GET /changes"},
	"ChangesWith": {"GET", routes.ChangesWith(routes.ChangesView{Change: "moved", Path: "/storage/a b&c"}), "GET /changes"},
}
