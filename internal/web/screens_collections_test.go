package web

import "github.com/tapeshelf-org/tapeshelf/internal/web/routes"

var collectionsBuilders = map[string]builder{
	"Collections":       {"GET", routes.Collections(), "GET /collections"},
	"CollectionArchive": {"POST", routes.CollectionArchive("a b/c"), "POST /collections/{id}/archive"},
	"Exclusions":        {"PUT", routes.Exclusions(), "PUT /storage/exclusions"},

	"CollectionNew":          {"GET", routes.CollectionNew(), "GET /collections/new"},
	"CollectionNewWith":      {"GET", routes.CollectionNewWith("/storage/a b&c", "/storage/d"), "GET /collections/new"},
	"ChooseFolders":          {"GET", routes.ChooseFolders(routes.SetupData(), routes.FoldersToNew, "/storage/a b&c"), "GET /setup/data"},
	"ChooserTree":            {"GET", routes.ChooserTree(), "GET /collections/folders/tree"},
	"ChooserLevel":           {"GET", routes.ChooserLevel("ps5", "/storage/b c", "x y", 200), "GET /collections/folders/tree"},
	"ChooserChosen":          {"POST", routes.ChooserChosen(), "POST /collections/folders/chosen"},
	"CollectionFoldersBatch": {"POST", routes.CollectionFoldersBatch("ps5"), "POST /collections/{id}/folders/batch"},
	"CollectionPreview":      {"POST", routes.CollectionPreview(), "POST /collections/preview"},
	"CollectionPreviewOf":    {"POST", routes.CollectionPreviewOf("a b/c"), "POST /collections/preview"},

	"CollectionSettings":         {"GET", routes.CollectionSettings("a b/c"), "GET /collections/{id}/settings"},
	"Collection":                 {"PATCH", routes.Collection("a b/c"), "PATCH /collections/{id}"},
	"CollectionChain":            {"GET", routes.CollectionChain("a b/c"), "GET /collections/{id}/chain"},
	"CollectionStop":             {"POST", routes.CollectionStop("a b/c"), "POST /collections/{id}/stop"},
	"CollectionFolder":           {"DELETE", routes.CollectionFolder("a b/c", 12), "DELETE /collections/{id}/folders/{fid}"},
	"CollectionSummary":          {"GET", routes.CollectionSummary("a b/c"), "GET /collections/{id}/summary"},
	"CollectionSummaryOfTape":    {"GET", routes.CollectionSummaryOfTape("a b/c", "T007"), "GET /collections/{id}/summary"},
	"CollectionSummaryView":      {"GET", routes.CollectionSummaryView("a b/c", "7-k_y"), "GET /collections/{id}/summary/view/{key}/{path...}"},
	"CollectionSummaryEntry":     {"GET", routes.CollectionSummaryEntry("a b/c"), "GET /collections/{id}/summary/entry"},
	"CollectionSummaryEntryOpen": {"GET", routes.CollectionSummaryEntryOpen("a b/c", "T 1", "x y/&.mkv"), "GET /collections/{id}/summary"},
	"CollectionSummaryFound":     {"GET", routes.CollectionSummaryFound("a b/c", "d/e f", routes.RestoreView{Text: "g h", Folders: []string{"a:/b"}}), "GET /collections/{id}/summary"},
	"SummaryPicture":             {"GET", routes.SummaryPicture("a b/c", "0a", "x y"), "GET /collections/{id}/summary/pictures/{hash}"},
	"CollectionSummaryUpdate":    {"POST", routes.CollectionSummaryUpdate("a b/c"), "POST /collections/{id}/summary/update"},
	"CollectionSummaryTest":      {"POST", routes.CollectionSummaryTest("a b/c"), "POST /collections/{id}/summary/test"},
	"CollectionItems":            {"GET", routes.CollectionItems("a b/c"), "GET /collections/{id}/items"},
	"CollectionItemsWith":        {"GET", routes.CollectionItemsWith("a b/c", routes.ItemsView{Folder: "/storage/a b&c", Show: "all", Names: "x"}), "GET /collections/{id}/items"},
	"CollectionChoice":           {"POST", routes.CollectionChoice("a b/c"), "POST /collections/{id}/choice"},

	"Changes":     {"GET", routes.Changes(), "GET /changes"},
	"ChangesWith": {"GET", routes.ChangesWith(routes.ChangesView{Change: "moved", Path: "/storage/a b&c"}), "GET /changes"},
}
