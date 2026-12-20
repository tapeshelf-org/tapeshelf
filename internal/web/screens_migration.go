package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/migration"
)

func migrationScreens(s *site) {
	if a, ok := appFor[migration.App](s); ok {
		h := migration.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /migration", access.Read, h.Drive)
		s.mux.HandleFunc("GET /migration/collections", access.Read, h.Tapes)
		s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, h.Move)
		s.mux.HandleFunc("POST /migration/apply", access.Admin, h.Apply)
	} else {
		s.mux.HandleFunc("GET /migration", access.Read, s.soon.Section(layout.Settings, copy.Migration))
		s.mux.HandleFunc("GET /migration/collections", access.Read, s.soon.Section(layout.Settings, copy.MigrationPlan))
		s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, s.soon.Section(layout.Settings, copy.MigrationVerify))
	}
	s.mux.Later("POST /migration/collections/{id}/start", access.Queue)
	s.mux.Later("POST /jobs/{id}/replace", access.Admin)
	s.mux.Later("POST /tapes/{id}/retire", access.Manage)
}
