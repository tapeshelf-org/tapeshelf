package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/itemchoice"
)

// The real application can do everything on these pages, so they need no placeholder.
var (
	_ collections.App         = (*app.App)(nil)
	_ collections.ChooserApp  = (*app.App)(nil)
	_ collections.SettingsApp = (*app.App)(nil)
	_ collections.ChangesApp  = (*app.App)(nil)
	_ itemchoice.App          = (*app.App)(nil)
)

// chooserScreens comes before every page with the dialog.
func chooserScreens(s *site) {
	if a, ok := appFor[collections.ChooserApp](s); ok {
		s.chooser = collections.NewChooser(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/folders/tree", access.Read, s.chooser.Tree)
		s.mux.HandleFunc("POST /collections/folders/chosen", access.Read, s.chooser.Chosen)
		s.mux.HandleFunc("POST /collections", access.Manage, s.chooser.Create)
		s.mux.HandleFunc("POST /collections/{id}/folders/batch", access.Manage, s.chooser.Add)
	}
}

func collectionScreens(s *site) {
	if a, ok := appFor[collections.ScanApp](s); ok {
		collections.AddScan(s.live, a, s.now) // the setup has it too
	}
	if a, ok := appFor[collections.LeftOutApp](s); ok {
		collections.AddLeftOut(s.live, a, s.now) // the setup and the settings have it
	}
	if a, ok := appFor[collections.SettingsApp](s); ok {
		h := collections.NewSettings(s.render, s.live, a, s.chooser, s.now)
		s.mux.HandleFunc("GET /collections/{id}/settings", access.Read, h.Page)
		s.mux.HandleFunc("GET /collections/{id}/chain", access.Read, h.Chain)
		s.mux.HandleFunc("PATCH /collections/{id}", access.Manage, h.Save)
		s.mux.HandleFunc("DELETE /collections/{id}", access.Manage, h.Delete)
		s.mux.HandleFunc("POST /collections/{id}/stop", access.Manage, h.Stop)
		s.mux.HandleFunc("DELETE /collections/{id}/folders/{fid}", access.Manage, h.RemoveFolder)
		s.mux.HandleFunc("POST /collections/{id}/summary/update", access.Queue, h.UpdateSummary)
		s.mux.HandleFunc("POST /collections/{id}/summary/test", access.Manage, h.TestExporter)
		s.mux.HandleFunc("POST /collections/preview", access.Read, h.Preview)
	}

	if a, ok := appFor[collections.App](s); ok {
		h := collections.New(s.render, s.live, a, s.chooser, s.now)
		s.mux.HandleFunc("GET /collections", access.Read, h.Page)
		s.mux.HandleFunc("PUT /storage/exclusions", access.Manage, h.LeaveOut)
		s.mux.HandleFunc("GET /collections/new", access.Read, h.Page)
		s.mux.HandleFunc("POST /collections/{id}/archive", access.Queue, h.Archive)
	}

	if a, ok := appFor[itemchoice.App](s); ok {
		h := itemchoice.New(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /collections/{id}/items", access.Read, h.Page)
		s.mux.HandleFunc("POST /collections/{id}/items", access.Read, h.Choose)
		s.mux.HandleFunc("POST /collections/{id}/choice", access.Manage, h.Save)
	}

	if a, ok := appFor[collections.ChangesApp](s); ok {
		s.mux.HandleFunc("GET /changes", access.Read, collections.NewChanges(s.render, s.live, a, s.now).Page)
	}
}
