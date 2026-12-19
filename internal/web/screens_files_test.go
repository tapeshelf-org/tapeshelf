package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var filesBuilders = map[string]builder{
	"Files": {"GET", routes.Files(), "GET /files"},

	"CollectionFiles":     {"GET", routes.CollectionFiles("a b/c"), "GET /collections/{id}/files"},
	"CollectionFilesWith": {"GET", routes.CollectionFilesWith("a b/c", routes.FilesView{Folder: "/storage/a&b c", Status: "later", Open: "d?", File: 7, Cursor: "e="}), "GET /collections/{id}/files"},

	"FilesOnTape":   {"GET", routes.FilesOnTape(), "GET /files/tape"},
	"TapeFiles":     {"GET", routes.TapeFiles("a b/c"), "GET /tapes/{id}/files"},
	"TapeFilesWith": {"GET", routes.TapeFilesWith("a b/c", routes.TapeFilesView{Folder: "/storage/a&b c", Order: "written", Cursor: "e="}), "GET /tapes/{id}/files"},

	"Restore": {"GET", routes.Restore(), "GET /restore"},
	"RestoreWith": {"GET", routes.RestoreWith(routes.RestoreView{
		Text: "a&b", Collection: "c", Include: "nas", Path: "/storage/d e", Tape: "T001", AsOf: "2026-12-01T00:00:00Z", To: "/storage",
		Files: []string{"1", "2:1"}, Items: []string{"3"}, Folders: []string{"c:/storage/d e"},
	}), "GET /restore"},
}
