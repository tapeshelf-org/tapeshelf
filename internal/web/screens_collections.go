package web

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/collections"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/itemchoice"
)

// The real application can do everything on these pages, so they need no placeholder.
var (
	_ collections.SettingsApp = (*app.App)(nil)
	_ collections.ChangesApp  = (*app.App)(nil)
	_ itemchoice.App          = (*app.App)(nil)
)

func collectionScreens(s *site) {
	// Two buttons are on the pages of the list and on the settings. Where there is a list,
	// its handlers answer both.
	var addFolder, preview http.HandlerFunc
	if a, ok := appFor[collections.SettingsApp](s); ok {
		h := collections.NewSettings(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/{id}/settings", access.Read, h.Page)
		s.mux.HandleFunc("PATCH /collections/{id}", access.Manage, h.Save)
		s.mux.HandleFunc("DELETE /collections/{id}", access.Manage, h.Delete)
		s.mux.HandleFunc("POST /collections/{id}/stop", access.Manage, h.Stop)
		s.mux.HandleFunc("DELETE /collections/{id}/folders/{fid}", access.Manage, h.RemoveFolder)
		addFolder, preview = h.AddFolder, h.Preview
	}

	if a, ok := appFor[collections.App](s); ok {
		h := collections.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections", access.Read, h.Page)
		s.mux.HandleFunc("PUT /storage/exclusions", access.Manage, h.LeaveOut)

		s.mux.HandleFunc("GET /collections/new", access.Read, h.NewPage)
		s.mux.HandleFunc("POST /collections", access.Manage, h.Create)
		addFolder, preview = h.AddFolder, h.Preview
	} else {
		s.mux.HandleFunc("GET /collections", access.Read, s.soon.Section(layout.Collections, copy.Collections))
		s.mux.HandleFunc("GET /collections/new", access.Read, s.soon.Section(layout.Collections, copy.CollectionNew))
	}
	s.mux.HandleFunc("POST /collections/{id}/folders", access.Manage, addFolder)
	s.mux.HandleFunc("POST /collections/preview", access.Read, preview)

	if a, ok := appFor[itemchoice.App](s); ok {
		h := itemchoice.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/{id}/items", access.Read, h.Page)
		s.mux.HandleFunc("POST /collections/{id}/items", access.Read, h.Choose)
		s.mux.HandleFunc("POST /collections/{id}/choice", access.Manage, h.Save)
	}

	s.mux.Later("POST /collections/{id}/archive", access.Queue)

	if a, ok := appFor[collections.ChangesApp](s); ok {
		s.mux.HandleFunc("GET /changes", access.Read, collections.NewChanges(s.render, s.live, a, s.now).Page)
	}
}
