package web

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

var tapesBuilders = map[string]builder{
	"Tapes": {"GET", routes.Tapes(), "GET /tapes"},

	"Tape": {"GET", routes.Tape("a b/c"), "GET /tapes/{id}"},

	"TapeArrive": {"POST", routes.TapeArrive("a b/c"), "POST /tapes/{id}/arrive"},

	"TapesWith": {"GET", routes.TapesWith(routes.TapesView{Tape: "a b/c", Text: "x & y", Collection: "é", Place: "#", State: "="}), "GET /tapes"},

	"TapeLabels": {"GET", routes.TapeLabels("a b/c"), "GET /labels"},

	"BlankTapes": {"PUT", routes.BlankTapes(), "PUT /inventory/blank-tapes"},

	"TapeRetire": {"POST", routes.TapeRetire("a b/c"), "POST /tapes/{id}/retire"},
	"TapeGiveUp": {"GET", routes.TapeGiveUp("a b/c"), "GET /tapes/{id}/give-up"},

	"TapeCopy": {"GET", routes.TapeCopy("a b/c"), "GET /tapes/{id}/copy"},

	"TapeUnreadable": {"GET", routes.TapeUnreadable("a b/c", true, "x"), "GET /tapes/{id}/unreadable"},
	"TapeMissing":    {"GET", routes.TapeMissing("a b/c", "x"), "GET /tapes/{id}/missing"},
	"TapeCheck":      {"POST", routes.TapeCheck("a b/c"), "POST /tapes/{id}/check"},
}

// The page behind the code on a case has plain forms, which TestButtonsThatAreAllowed
// does not know.
func TestWhoMaySayWhereATapeIs(t *testing.T) {
	mux := demoRoutes()
	for scope, want := range map[access.Scope]int{access.Read: 0, access.Queue: 0, access.Manage: 2} {
		body := askAs(access.Caller{Scope: scope}, mux, "GET", routes.Tape("T101")).Body.String()
		if n := strings.Count(body, `action="`+routes.TapeArrive("T101")+`"`); n != want {
			t.Errorf("a caller with the scope %s sees %d buttons, want %d", scope, n, want)
		}
		if explained := strings.Contains(body, copy.CaseReadOnly); explained != (want == 0) {
			t.Errorf("a caller with the scope %s reads that there is no button: %t", scope, explained)
		}
	}
}
