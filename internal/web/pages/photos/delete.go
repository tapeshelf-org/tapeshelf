package photos

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// The dialog that deletes the previews of a collection. This page and the settings of the
// catalog open it.
const (
	// deleteID is what the dialog has below its title, once for each collection.
	deleteID = "photos-delete"
	// DeletePlaceID is where the dialog goes.
	DeletePlaceID = "photos-dialog-place"
)

// DeleteVM is the dialog that deletes the previews of a collection.
type DeleteVM struct {
	Dialog   ui.DialogProps
	ID       string // of the part that the button replaces
	Go, Stay string // how many, or empty for none
	Why      string // nothing can be deleted
	Delete   ui.Action
}

func newDelete(id string, d app.PreviewsToDelete) DeleteVM {
	vm := DeleteVM{ID: sse.ID(deleteID, id)}
	vm.Dialog = ui.DialogProps{
		ID: "photos-dialog", Title: copy.PhotosDeleteTitle(d.Collection), Close: copy.PhotosDeleteNo,
		Opener: ui.DialogBtnID(routes.CollectionPreviewsDelete(id)),
	}
	many := func(files, bytes int64) string {
		if files == 0 {
			return ""
		}
		return copy.PhotosDeleteMany(format.CountOf(files, "preview", "previews"), format.Bytes(bytes))
	}
	vm.Go, vm.Stay = many(d.Files, d.Bytes), many(d.StayFiles, d.StayBytes)
	switch {
	case d.LoadedBy != 0:
		vm.Why = copy.PhotosDeleteLoading(strconv.FormatInt(d.LoadedBy, 10))
	case vm.Go == "" && vm.Stay == "":
		vm.Why = copy.PhotosDeleteEmpty
	case vm.Go == "":
		vm.Why = copy.PhotosDeleteNoneGo
	}
	vm.Delete = ui.Action{
		Label: copy.PhotosDeleteYes, Method: "DELETE", URL: routes.CollectionPreviews(id), Target: "#" + vm.ID,
		Kind: ui.BtnSolid, Size: ui.Size40,
	}
	return vm
}

// AskDelete answers with the dialog for a button of this page or of the settings. Anybody else
// gets this page with the dialog over it.
func (h *Handler) AskDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#")
	d, err := h.app.PreviewsToDelete(r.Context(), id)
	vm := newDelete(id, d)
	switch {
	case err != nil && target == DeletePlaceID:
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			vm.Dialog.Title = copy.PhotosDeleteFailed
			return DeleteFailed(vm.Dialog, message)
		})
	case err != nil:
		h.live.Page(r).Fail(w, layout.Collections, err)
	case target == DeletePlaceID:
		h.render.OK(w, r, DeleteDialog(vm))
	default:
		vm.Dialog.PageURL = routes.Photos(id)
		h.page(w, r, &vm)
	}
}
