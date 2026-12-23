package settings

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/attachment"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// CatalogApp is what the page Catalog & previews needs.
type CatalogApp interface {
	Settings(ctx context.Context) (config.Settings, error)
	Catalog(ctx context.Context) (app.CatalogStatus, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	UpcomingNumbers(ctx context.Context) (library.Upcoming, error)
	BackupPlaces(ctx context.Context) ([]app.BackupPlace, error)
	Previews(ctx context.Context) (app.PreviewsStatus, error)
	PreviewsToDelete(ctx context.Context, collection string) (app.PreviewsToDelete, error)

	BackUpCatalog(ctx context.Context) (app.CatalogStatus, error)
	DownloadBackup(ctx context.Context, name string) (*backup.Download, error)
}

// The state of the backups is inside the form, next to the settings of the backups, and so are
// the previews. Both change by themselves, and what somebody types around them stays.
const (
	catalogID  = "settings-catalog"
	backupID   = "settings-backup"
	previewsID = "settings-previews"
	// onTapeID says that a collection has the folder of the backups.
	onTapeID = "settings-backup-on-tape"
	// deleteID is in the dialog that deletes previews, once for each collection, and placeID is
	// where that goes.
	deleteID = "settings-previews-delete"
	placeID  = "settings-previews-place"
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
	}, events.SettingsUpdated{})
	live.Add(backupID, access.Read, func(ctx context.Context) (templ.Component, error) {
		status, err := h.app.Catalog(ctx)
		if err != nil {
			return nil, err
		}
		return Backup(newBackup(status, h.now())), nil
	}, events.CatalogBackedUp{}, events.SettingsUpdated{})
	live.Add(onTapeID, access.Read, func(ctx context.Context) (templ.Component, error) {
		s, err := h.app.Settings(ctx)
		if err != nil {
			return nil, err
		}
		notes, err := h.backupNotes(ctx, s)
		return BackupsOnTape(notes), err
	}, events.SettingsUpdated{}, events.SetupUpdated{}, events.CollectionUpdated{})
	live.Add(previewsID, access.Read, func(ctx context.Context) (templ.Component, error) {
		vm, err := h.previews(ctx)
		return Previews(vm), err
	}, events.PreviewsProgress{}, events.CollectionUpdated{})
	live.AddFor(deleteID, access.Read, func(ctx context.Context, id string) (templ.Component, error) {
		d, err := h.app.PreviewsToDelete(ctx, id)
		return DeletePreviews(newDelete(id, d)), err
	})
	return h
}

func (h *CatalogHandler) Page(w http.ResponseWriter, r *http.Request) { h.page(w, r, nil) }

// page has a dialog over it, or nil.
func (h *CatalogHandler) page(w http.ResponseWriter, r *http.Request, dialog *DeleteVM) {
	live := h.live.Page(r)
	vm := CatalogPageVM{Form: live.Fragment(catalogID), Dialog: dialog, LeftOut: live.Fragment(collections.LeftOutID)}
	live.Inside(backupID)
	live.Inside(onTapeID)
	live.Inside(previewsID)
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
	previews, err := h.app.Previews(ctx)
	if err != nil {
		return nil, err
	}
	vm := newCatalog(s, e, status, h.now())
	vm.Previews = newPreviews(previews, collections)
	if vm.BackupsOnTape, err = h.backupNotes(ctx, s); err != nil {
		return nil, err
	}
	vm.Next, vm.NextProblem = next, used
	return CatalogForm(vm), nil
}

func (h *CatalogHandler) backupNotes(ctx context.Context, s config.Settings) ([]collections.BackupNoteVM, error) {
	places, err := h.app.BackupPlaces(ctx)
	return collections.BackupNotes(places, s.Catalog.BackupDir.Value, onTapeID), err
}

func (h *CatalogHandler) previews(ctx context.Context) (PreviewsVM, error) {
	collections, err := h.app.Collections(ctx)
	if err != nil {
		return PreviewsVM{}, err
	}
	status, err := h.app.Previews(ctx)
	return newPreviews(status, collections), err
}

// DeletePreviews answers with the dialog for a button of the page. Anybody else gets the page
// with the dialog over it. The button in it sends what the page Photos sends, too.
func (h *CatalogHandler) DeletePreviews(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#")
	d, err := h.app.PreviewsToDelete(r.Context(), id)
	vm := newDelete(id, d)
	switch {
	case err != nil && target == placeID:
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			vm.Dialog.Title = copy.SettingsPreviewsFailed
			return DeleteFailed(vm.Dialog, message)
		})
	case err != nil:
		h.live.Page(r).Fail(w, layout.Settings, err)
	case target == placeID:
		h.render.OK(w, r, DeleteDialog(vm))
	default:
		vm.Dialog.PageURL = routes.SettingsCatalog()
		h.page(w, r, &vm)
	}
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
