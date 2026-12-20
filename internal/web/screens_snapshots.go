package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/snapshots"
)

var _ snapshots.App = (*app.App)(nil)

func snapshotScreens(s *site) {
	if a, ok := appFor[snapshots.App](s); ok {
		h := snapshots.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/{id}/snapshots", access.Read, h.Page)
		s.mux.HandleFunc("GET /collections/{id}/snapshots/restore", access.Read, h.Restore)
		s.mux.HandleFunc("POST /collections/{id}/snapshot", access.Queue, h.Take)
	}
}
