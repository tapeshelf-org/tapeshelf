package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

func fileScreens(s *site) {
	s.mux.HandleFunc("GET /files", access.Read, s.soon.Section(layout.Files, copy.Files))

	s.mux.HandleFunc("GET /collections/{id}/files", access.Read, s.soon.Section(layout.Files, copy.Files))

	s.mux.HandleFunc("GET /tapes/{id}/files", access.Read, s.soon.Section(layout.Files, copy.FilesOnTape))

	s.mux.HandleFunc("GET /restore", access.Read, s.soon.Section(layout.Files, copy.Restore))
}
