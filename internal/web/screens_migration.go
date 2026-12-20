package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/migration"
)

func migrationScreens(s *site) {
	a, ok := appFor[migration.App](s)
	if !ok {
		s.mux.HandleFunc("GET /migration", access.Read, s.soon.Section(layout.Settings, copy.Migration))
		return
	}
	// The one condition for everything about moving whole collections: the choices for the old tapes and
	// the two pages after the first one. They come as soon as app.App can do it, with tapeshelf-hrr.6.
	mover, moves := appFor[migration.Mover](s)
	h := migration.New(s.render, s.live, a, mover, s.now)
	s.mux.HandleFunc("GET /migration", access.Read, h.Drive)
	s.mux.HandleFunc("POST /migration/apply", access.Admin, h.Apply)
	s.mux.HandleFunc("POST /migration/collections/{id}/start", access.Queue, h.Start)
	s.mux.HandleFunc("POST /jobs/{id}/replace", access.Admin, h.Replace)
	s.mux.HandleFunc("POST /tapes/{id}/retire", access.Manage, h.Retire)
	if moves {
		s.mux.HandleFunc("GET /migration/collections", access.Read, h.Tapes)
		s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, h.Move)
	} else {
		s.mux.HandleFunc("GET /migration/collections", access.Read, s.soon.Section(layout.Settings, copy.MigrationPlan))
		s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, s.soon.Section(layout.Settings, copy.MigrationVerify))
	}
}
