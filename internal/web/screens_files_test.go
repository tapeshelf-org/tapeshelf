package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

var filesBuilders = map[string]builder{
	"Files": {"GET", routes.Files(), "GET /files"},

	"CollectionFiles":     {"GET", routes.CollectionFiles("a b/c"), "GET /collections/{id}/files"},
	"CollectionFilesWith": {"GET", routes.CollectionFilesWith("a b/c", routes.FilesView{Folder: "/storage/a&b c", Status: "later", Open: "d?", File: 7, Cursor: "e="}), "GET /collections/{id}/files"},

	"FilesOnTape":   {"GET", routes.FilesOnTape(), "GET /files/tape"},
	"TapeFiles":     {"GET", routes.TapeFiles("a b/c"), "GET /tapes/{id}/files"},
	"TapeFilesWith": {"GET", routes.TapeFilesWith("a b/c", routes.TapeFilesView{Folder: "/storage/a&b c", Order: "written", Cursor: "e="}), "GET /tapes/{id}/files"},

	"Restore": {"GET", routes.Restore(), "GET /restore"},
	"RestoreWith": {"GET", routes.RestoreWith(routes.RestoreView{
		Text: "a&b", Collection: "c", Include: "nas", Path: "/storage/d e", Tape: "T001", AsOf: "2026-12-01T00:00:00Z", To: "other", Other: "/storage/f g",
		Files: []string{"1", "2:1"}, Items: []string{"3"}, Folders: []string{"c:/storage/d e"},
	}), "GET /restore"},
	"RestorePath": {"GET", routes.RestorePath("/storage/a&b c%d"), "GET /restore"},
	"RestorePlan": {"GET", routes.RestorePlan(routes.RestoreView{To: "/storage", Files: []string{"2:1"}}), "GET /restore/plan"},
}

// Who may only read sees what a restore needs, and no button.
func TestReadersCannotRestore(t *testing.T) {
	mux, v := demoRoutes(), routes.RestoreView{Files: []string{"4020208"}}
	for scope, may := range map[access.Scope]bool{access.Read: false, access.Queue: true} {
		caller := access.Caller{Scope: scope}
		page := askAs(caller, mux, http.MethodGet, routes.RestoreWith(v))
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Restore 1 file") || strings.Contains(page.Body.String(), copy.RestoreButton) != may {
			t.Errorf("%v: the page answers %d, with the button %v", scope, page.Code, strings.Contains(page.Body.String(), copy.RestoreButton))
		}
		if plan := askAs(caller, mux, http.MethodGet, routes.RestorePlan(v)); plan.Code != http.StatusOK || !strings.Contains(plan.Body.String(), "T003") {
			t.Errorf("%v: the plan answers %d", scope, plan.Code)
		}
		if post := askAs(caller, mux, http.MethodPost, routes.QueueJob()); (post.Code == http.StatusForbidden) == may {
			t.Errorf("%v: the button answers %d", scope, post.Code)
		}
	}
}
