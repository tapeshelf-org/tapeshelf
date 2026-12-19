package settings

import (
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/attachment"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// CatalogApp is what the page Catalog & previews needs.
type CatalogApp interface {
	Settings(ctx context.Context) (config.Settings, error)
	Catalog(ctx context.Context) (app.CatalogStatus, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	UpcomingNumbers(ctx context.Context) (library.Upcoming, error)

	BackUpCatalog(ctx context.Context) (app.CatalogStatus, error)
	DownloadBackup(ctx context.Context, name string) (*backup.Download, error)
}

// The state of the backups is inside the form, next to the settings of the backups. It
// changes by itself, and what somebody types around it stays.
const (
	catalogID = "settings-catalog"
	backupID  = "settings-backup"
)

type CatalogHandler struct {
	render render.Renderer
	live   *sse.Live
	app    CatalogApp
	now    func() time.Time
}

// NewCatalog registers the fragments of the page.
func NewCatalog(rd render.Renderer, live *sse.Live, a CatalogApp, now func() time.Time) *CatalogHandler {
	h := &CatalogHandler{render: rd, live: live, app: a, now: now}
	live.Add(catalogID, access.Read, func(ctx context.Context) (templ.Component, error) {
		s, err := h.app.Settings(ctx)
		if err != nil {
			return nil, err
		}
		return h.answer(ctx, s, entry{})
	})
	live.Add(backupID, access.Read, func(ctx context.Context) (templ.Component, error) {
		status, err := h.app.Catalog(ctx)
		if err != nil {
			return nil, err
		}
		return Backup(newBackup(status, h.now())), nil
	}, events.CatalogBackedUp{})
	return h
}

func (h *CatalogHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	vm := CatalogPageVM{Form: live.Fragment(catalogID)}
	live.Inside(backupID)
	vm.Frame = newFrame(live, Catalog)
	vm.Frame.Sub = copy.SettingsCatalogSub
	h.render.OK(w, r, CatalogPage(vm))
}

func (h *CatalogHandler) formID() string { return catalogID }

func (h *CatalogHandler) answer(ctx context.Context, s config.Settings, e entry) (templ.Component, error) {
	status, err := h.app.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	collections, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	next, err := h.app.UpcomingNumbers(ctx)
	used := ""
	if err != nil {
		// All numbers are used. This page is where that can be changed.
		f := app.Explain(err)
		if f.Code != fault.Conflict {
			return nil, err
		}
		used = f.Message
	}
	vm := newCatalog(s, e, status, collections, h.now())
	vm.Next, vm.NextProblem = next, used
	return CatalogForm(vm), nil
}

// BackUp starts a backup and does not wait for it.
func (h *CatalogHandler) BackUp(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.BackUpCatalog(r.Context())
	h.live.Answer(w, r, backupID, err)
}

// Download answers a plain link with a backup. An error is a page, so the link has no
// attribute "download", with which a browser would save that page as a file.
func (h *CatalogHandler) Download(w http.ResponseWriter, r *http.Request) {
	d, err := h.app.DownloadBackup(r.Context(), r.PathValue("name"))
	if err != nil {
		h.live.Page(r).Fail(w, layout.Settings, err)
		return
	}
	defer d.Close()
	attachment.Serve(w, r, attachment.File{Name: d.Name, Type: backup.MediaType, ModTime: d.MadeAt, Content: d})
}
