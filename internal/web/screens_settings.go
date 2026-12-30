package web

import (
	"net/http"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// The real application can do everything on these pages, so they need no placeholder.
var (
	_ settings.DrivesApp  = (*app.App)(nil)
	_ settings.BufferApp  = (*app.App)(nil)
	_ settings.NotifyApp  = (*app.App)(nil)
	_ settings.AccessApp  = (*app.App)(nil)
	_ settings.CatalogApp = (*app.App)(nil)
	_ settings.SaveApp    = (*app.App)(nil)
	_ elsewhere.KnocksApp = (*app.App)(nil)
)

// movedTo leads from an old address of a page to its new one, with the same query. Messages that were
// sent and bookmarks have the old one.
func movedTo(page string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		to := page
		if r.URL.RawQuery != "" {
			to += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, to, http.StatusMovedPermanently)
	}
}

// /settings is the first of the pages with tabs. It takes the changes of all of them, and those of the
// page Drives.
func settingsScreens(s *site) {
	var forms []settings.Form
	// The setup and the page Recovery have its fragment too.
	if a, ok := appFor[elsewhere.KnocksApp](s); ok {
		h := elsewhere.NewKnocks(s.live, a, s.now)
		s.mux.HandleFunc("POST /drive-agents/knocking/{id}/accept", access.Admin, h.Accept)
	}
	if a, ok := appFor[settings.DrivesApp](s); ok {
		h := settings.NewDrives(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /drives", access.Read, h.Page)
		s.mux.HandleFunc("GET /settings/drives", access.Read, movedTo(routes.Drives()))
		s.mux.HandleFunc("POST /drives/{id}/adopt", access.Admin, h.Adopt)
		s.mux.HandleFunc("PATCH /drives/{id}", access.Admin, h.SetRole)
		s.mux.HandleFunc("POST /drives/{id}/check", access.Queue, h.Check)
		s.mux.HandleFunc("POST /drive-agents/{token}/poweroff", access.Manage, h.PowerOff)
		forms = append(forms, h, h.Writing(), h.Power())
	}

	if a, ok := appFor[settings.BufferApp](s); ok {
		h := settings.NewBuffer(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /drives/buffer", access.Read, h.Page)
		s.mux.HandleFunc("GET /settings/buffer", access.Read, movedTo(routes.Buffer()))
		s.mux.HandleFunc("POST /storage/buffer/check", access.Admin, h.Check)
		s.mux.HandleFunc("POST /storage/buffer/answer", access.Manage, h.Answer) // for Overview and Jobs, too
		forms = append(forms, h)
	}

	if a, ok := appFor[settings.NotifyApp](s); ok {
		h := settings.NewNotify(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /settings", access.Read, h.Page)
		s.mux.HandleFunc("GET /settings/notifications", access.Read, h.Page)
		s.mux.HandleFunc("POST /settings/notifications/test", access.Admin, h.Test)
		forms = append(forms, h)
	}

	if a, ok := appFor[settings.AccessApp](s); ok {
		h := settings.NewAccess(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /settings/access", access.Read, h.Page)
		s.mux.HandleFunc("POST /tokens", access.Admin, h.CreateToken)
		s.mux.HandleFunc("DELETE /tokens/{id}", access.Admin, h.RevokeToken)
		forms = append(forms, h)
	}

	if a, ok := appFor[settings.CatalogApp](s); ok {
		h := settings.NewCatalog(s.render, s.live, a, s.now)
		s.mux.HandleFunc("GET /settings/catalog", access.Read, h.Page)
		s.mux.HandleFunc("POST /catalog/backup", access.Admin, h.BackUp)
		s.mux.HandleFunc("GET /settings/catalog/backups/{name}", access.Admin, h.Download)
		forms = append(forms, h)
	}

	if a, ok := appFor[settings.SaveApp](s); ok {
		s.mux.HandleFunc("PATCH /settings", access.Admin, settings.NewSave(s.render, s.live, a, s.now, forms...).Save)
	}
}
