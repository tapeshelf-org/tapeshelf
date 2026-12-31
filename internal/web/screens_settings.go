package web

import (
	"net/http"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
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
	knocks := elsewhere.NewKnocks(s.live, s.app, s.now)
	s.mux.HandleFunc("POST /drive-agents/knocking/{id}/accept", access.Admin, knocks.Accept)

	drives := settings.NewDrives(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /drives", access.Read, drives.Page)
	s.mux.HandleFunc("GET /settings/drives", access.Read, movedTo(routes.Drives()))
	s.mux.HandleFunc("POST /drives/{id}/adopt", access.Admin, drives.Adopt)
	s.mux.HandleFunc("PATCH /drives/{id}", access.Admin, drives.SetRole)
	s.mux.HandleFunc("POST /drives/{id}/check", access.Queue, drives.Check)
	s.mux.HandleFunc("POST /drive-agents/{token}/poweroff", access.Manage, drives.PowerOff)
	forms = append(forms, drives, drives.Writing(), drives.Power())

	buffer := settings.NewBuffer(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /drives/buffer", access.Read, buffer.Page)
	s.mux.HandleFunc("GET /settings/buffer", access.Read, movedTo(routes.Buffer()))
	s.mux.HandleFunc("POST /storage/buffer/check", access.Admin, buffer.Check)
	s.mux.HandleFunc("POST /storage/buffer/answer", access.Manage, buffer.Answer) // for Overview and Jobs, too
	forms = append(forms, buffer)

	notify := settings.NewNotify(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /settings", access.Read, notify.Page)
	s.mux.HandleFunc("GET /settings/notifications", access.Read, notify.Page)
	s.mux.HandleFunc("POST /settings/notifications/test", access.Admin, notify.Test)
	forms = append(forms, notify)

	tokens := settings.NewAccess(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /settings/access", access.Read, tokens.Page)
	s.mux.HandleFunc("POST /tokens", access.Admin, tokens.CreateToken)
	s.mux.HandleFunc("DELETE /tokens/{id}", access.Admin, tokens.RevokeToken)
	forms = append(forms, tokens)

	catalog := settings.NewCatalog(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /settings/catalog", access.Read, catalog.Page)
	s.mux.HandleFunc("POST /catalog/backup", access.Admin, catalog.BackUp)
	s.mux.HandleFunc("GET /settings/catalog/backups/{name}", access.Admin, catalog.Download)
	forms = append(forms, catalog)

	s.mux.HandleFunc("PATCH /settings", access.Admin, settings.NewSave(s.render, s.live, s.app, s.now, forms...).Save)
}
