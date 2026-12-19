package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func snapshotScreens(s *site) {
	s.mux.HandleFunc("GET /collections/{id}/snapshots", access.Read, s.soon.Section(layout.Collections, copy.Snapshots))

	s.mux.Later("POST /collections/{id}/snapshot", access.Queue)
}
