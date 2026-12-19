package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/snapshots"
)

func snapshotScreens(s *site) {
	// Nothing takes snapshots yet, so only the sample data has some.
	if a, ok := appFor[snapshots.App](s); ok {
		h := snapshots.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/{id}/snapshots", access.Read, h.Page)
	} else {
		s.mux.HandleFunc("GET /collections/{id}/snapshots", access.Read, s.soon.Section(layout.Collections, copy.Snapshots))
	}

	s.mux.Later("POST /collections/{id}/snapshot", access.Queue)
}
