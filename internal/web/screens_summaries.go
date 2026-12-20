package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/summaries"
)

var _ summaries.App = (*app.App)(nil)

func summaryScreens(s *site) {
	a, ok := appFor[summaries.App](s)
	if !ok {
		return
	}
	h := summaries.New(s.render, s.live, a, s.now)
	s.mux.HandleFunc("GET /collections/{id}/summary", access.Read, h.Page)
	s.mux.HandleFunc("GET /collections/{id}/summary/entry", access.Read, h.Entry)
	s.mux.HandleFunc("GET /collections/{id}/summary/pictures/{hash}", access.Read, h.Picture)
	// The browser sends no cookie from the frame, so the key in the address is the sign-in.
	s.mux.HandleFunc("GET /collections/{id}/summary/view/{key}/{path...}", access.None, h.File)
}
