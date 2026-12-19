package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func migrationScreens(s *site) {
	s.mux.HandleFunc("GET /migration", access.Read, s.soon.Section(layout.Settings, copy.Migration))

	s.mux.HandleFunc("GET /migration/collections", access.Read, s.soon.Section(layout.Settings, copy.MigrationPlan))

	s.mux.HandleFunc("GET /migration/collections/{id}", access.Read, s.soon.Section(layout.Settings, copy.MigrationVerify))
}
