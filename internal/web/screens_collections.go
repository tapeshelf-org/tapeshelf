package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/itemchoice"
)

// chooserScreens comes before every page with the dialog.
func chooserScreens(s *site) {
	s.chooser = collections.NewChooser(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /collections/folders/tree", access.Read, s.chooser.Tree)
	s.mux.HandleFunc("POST /collections/folders/chosen", access.Read, s.chooser.Chosen)
	s.mux.HandleFunc("POST /collections", access.Manage, s.chooser.Create)
	s.mux.HandleFunc("POST /collections/{id}/folders/batch", access.Manage, s.chooser.Add)
}

func collectionScreens(s *site) {
	collections.AddScan(s.live, s.app, s.now)    // the setup has it too
	collections.AddLeftOut(s.live, s.app, s.now) // the setup and the settings have it
	settings := collections.NewSettings(s.render, s.live, s.app, s.chooser, s.now)
	s.mux.HandleFunc("GET /collections/{id}/settings", access.Read, settings.Page)
	s.mux.HandleFunc("GET /collections/{id}/chain", access.Read, settings.Chain)
	s.mux.HandleFunc("PATCH /collections/{id}", access.Manage, settings.Save)
	s.mux.HandleFunc("DELETE /collections/{id}", access.Manage, settings.Delete)
	s.mux.HandleFunc("POST /collections/{id}/stop", access.Manage, settings.Stop)
	s.mux.HandleFunc("DELETE /collections/{id}/folders/{fid}", access.Manage, settings.RemoveFolder)
	s.mux.HandleFunc("POST /collections/{id}/summary/update", access.Queue, settings.UpdateSummary)
	s.mux.HandleFunc("POST /collections/{id}/summary/test", access.Manage, settings.TestExporter)
	s.mux.HandleFunc("POST /collections/preview", access.Read, settings.Preview)

	list := collections.New(s.render, s.live, s.app, s.chooser, s.now)
	s.mux.HandleFunc("GET /collections", access.Read, list.Page)
	s.mux.HandleFunc("PUT /storage/exclusions", access.Manage, list.LeaveOut)
	s.mux.HandleFunc("GET /collections/new", access.Read, list.Page)
	s.mux.HandleFunc("POST /collections/{id}/archive", access.Queue, list.Archive)

	items := itemchoice.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /collections/{id}/items", access.Read, items.Page)
	s.mux.HandleFunc("POST /collections/{id}/items", access.Read, items.Choose)
	s.mux.HandleFunc("POST /collections/{id}/choice", access.Manage, items.Save)

	s.mux.HandleFunc("GET /changes", access.Read, collections.NewChanges(s.render, s.live, s.app, s.now).Page)
}
