package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var recoveryBuilders = map[string]builder{
	"TapeLost":           {"GET", routes.TapeLost("a b/c"), "GET /tapes/{id}/lost"},
	"TapeLostAndRebuild": {"POST", routes.TapeLostAndRebuild("a b/c"), "POST /tapes/{id}/lost"},
	"TapeLostFiles":      {"GET", routes.TapeLostFiles("a b/c"), "GET /tapes/{id}/lost/files"},
	"TapeKeep":           {"POST", routes.TapeKeep("a b/c"), "POST /tapes/{id}/keep"},
	"TapeFound":          {"POST", routes.TapeFound("a b/c"), "POST /tapes/{id}/found"},

	"TapeRebuild": {"POST", routes.TapeRebuild("a b/c"), "POST /tapes/{id}/rebuild"},

	"Recovery":           {"GET", routes.Recovery(), "GET /recovery"},
	"RecoveryReadTape":   {"POST", routes.RecoveryReadTape(), "POST /recovery/read-tape"},
	"RecoverySkipTape":   {"POST", routes.RecoverySkipTape(), "POST /recovery/skip-tape"},
	"RecoveryStartFresh": {"POST", routes.RecoveryStartFresh(), "POST /recovery/start-fresh"},
}
