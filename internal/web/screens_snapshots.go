package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/snapshots"
)

func snapshotScreens(s *site) {
	h := snapshots.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /collections/{id}/snapshots", access.Read, h.Page)
	s.mux.HandleFunc("GET /collections/{id}/snapshots/restore", access.Read, h.Restore)
	s.mux.HandleFunc("POST /collections/{id}/snapshot", access.Queue, h.Take)
}
