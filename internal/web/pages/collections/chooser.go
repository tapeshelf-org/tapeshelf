package collections

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// ChooserApp is what the Chooser needs.
type ChooserApp interface {
	Storage(ctx context.Context) (app.Storage, error)
	StorageTree(ctx context.Context, path string) ([]storage.Node, error)
	Scan(ctx context.Context) (scan.Status, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Exclusions(ctx context.Context) (*app.Exclusions, error)
	Suggestions(ctx context.Context) (*collection.Suggestions, error)
	Places(ctx context.Context) ([]library.Place, error)
	FoldersInfo(ctx context.Context, folders []collection.NewFolder) (*collection.FoldersInfo, error)
	PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*app.CollectionPreview, error)
	ChainOutlook(ctx context.Context, id string, set collection.Changes, more catalog.Amount) (*collection.ChainOutlook, error)

	CreateCollection(ctx context.Context, set collection.Changes, folders []collection.NewFolder) (*collection.Collection, error)
	AddFolders(ctx context.Context, id string, folders []collection.NewFolder) ([]collection.Folder, error)
}

var _ ChooserApp = (*app.App)(nil)

// Chooser is the only way to choose folders of the storage folder: a dialog with a tree on the
// left, and on the right what is chosen and what becomes of it. It makes a new collection, or
// adds the folders to one that exists. Collections, Collection settings and the step Your data
// of the setup open it.
//
// The hidden fields on the right are what is chosen. Every change asks the server again, so
// nobody finds out only at the end that something was not possible. The tree itself stays as it
// is, and app.js draws its boxes.
type Chooser struct {
	render render.Renderer
	live   *sse.Live
	app    ChooserApp
	now    func() time.Time
}

const (
	// ChooserPlaceID is the ui.DialogPlace of a page with the dialog.
	ChooserPlaceID = "collections-chooser-place"
	// PlacesID is the fragment with the places for a copy, which a page with the dialog has too.
	PlacesID      = "collections-places"
	chooserID     = "collections-chooser"
	chooserTreeID = "collections-chooser-tree"
	// chosenID is a fragment without an event: nothing touches what somebody chooses there.
	chosenID     = "collections-chooser-chosen"
	newPreviewID = "collections-chooser-preview"
	// chooserScanID is a fragment without an event as well, because no page has it before the
	// dialog is open.
	chooserScanID = "collections-chooser-scan"
)

// The fields that only the chooser has.
const (
	fieldFor      = "for" // the collection that gets the folders, routes.FoldersToNew, or "" if nobody has decided
	fieldTo       = "to"  // the same, as it was decided in the dialog
	fieldAll      = "all" // a folder of which everything directly in it is chosen
	fieldOnly     = "names"
	fieldUnfolded = "unfolded" // the folders that are open in the tree
	fieldFind     = "q"
	// fieldSuggested and fieldSuggestedKind are what the server has put into the fields, so that
	// it knows whether somebody has chosen something else.
	fieldSuggested     = "suggested"
	fieldSuggestedKind = "suggested_kind"
)

// NewChooser registers the fragments of the dialog. now is time.Now, except in tests.
func NewChooser(rd render.Renderer, live *sse.Live, a ChooserApp, now func() time.Time) *Chooser {
	h := &Chooser{render: rd, live: live, app: a, now: now}
	live.Add(chosenID, access.Read, func(ctx context.Context) (templ.Component, error) {
		vm, err := h.chosen(ctx, url.Values{}, problem{})
		return Chosen(vm), err
	})
	live.Add(chooserScanID, access.Read, func(ctx context.Context) (templ.Component, error) {
		last, err := h.app.Scan(ctx)
		return ChooserScan(newChooserScan(last, h.now())), err
	})
	live.Add(PlacesID, access.Read, func(ctx context.Context) (templ.Component, error) {
		all, err := h.app.Places(ctx)
		return Places(placeOptions(all, "")), err
	}, events.PlacesChanged{})
	return h
}

// Over returns the dialog that the address of a page asks for, or nil. A button of the page
// wants nothing else than the dialog. Then done is true, and the request has its answer. page
// is the address of the page without the dialog.
func (h *Chooser) Over(w http.ResponseWriter, r *http.Request, page string) (dialog templ.Component, done bool) {
	r.ParseForm() // what cannot be read is missing
	v := r.Form
	if r.URL.Path == routes.CollectionNew() {
		v.Set(fieldFor, routes.FoldersToNew)
	} else if to, ok := v["choose"]; ok {
		v.Set(fieldFor, to[0])
	} else {
		return nil, false
	}
	_, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#")
	inPage := target == ChooserPlaceID
	vm, err := h.dialog(r.Context(), v)
	vm.Dialog.Opener = ui.DialogBtnID(r.URL.RequestURI())
	if !inPage {
		vm.Dialog.PageURL = page
	}
	switch {
	case err != nil && inPage:
		h.render.FailPage(w, r, err, func(message string) templ.Component { return ChooserFailed(vm.Dialog, message) })
	case err != nil:
		return ChooserFailed(vm.Dialog, app.Explain(err).Message), false
	case inPage:
		h.render.OK(w, r, ChooserDialog(vm))
	default:
		return ChooserDialog(vm), false
	}
	return nil, true
}

func (h *Chooser) dialog(ctx context.Context, v url.Values) (vm ChooserVM, err error) {
	vm = newChooser(v)
	all, err := h.app.Collections(ctx)
	if err != nil {
		return vm, err
	}
	vm.title(all)
	if vm.Chosen, err = h.chosen(ctx, v, problem{}); err != nil {
		return vm, err
	}
	last, err := h.app.Scan(ctx)
	if err != nil {
		return vm, err
	}
	vm.Scan = newChooserScan(last, h.now())
	vm.Tree, _, err = h.level(ctx, v)
	vm.NoMount = len(vm.Tree.Items) == 0
	return vm, err
}

// level is the whole tree.
func (h *Chooser) level(ctx context.Context, v url.Values) (vm LevelVM, wrong string, err error) {
	t, err := h.tree(ctx, v.Get(fieldFor))
	if err != nil {
		return vm, "", err
	}
	view, wrong, err := t.view(ctx, v.Get(fieldFind), v[fieldUnfolded], foldersOf(v))
	if err != nil {
		return vm, "", err
	}
	vm, err = t.top(ctx, view)
	return vm, wrong, err
}

// Tree answers with the folders in another one, when somebody opens it, and with the whole
// tree for the field above it.
func (h *Chooser) Tree(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	if !r.Form.Has(fieldFind) {
		h.inside(w, r)
		return
	}
	vm, wrong, err := h.level(r.Context(), r.Form)
	if err != nil {
		wrong = app.Explain(err).Message
		h.render.FailPage(w, r, err, func(string) templ.Component { return Tree(vm, wrong) })
		return
	}
	h.render.OK(w, r, Tree(vm, wrong))
}

func (h *Chooser) inside(w http.ResponseWriter, r *http.Request) {
	in := r.Form.Get("in")
	from, _ := strconv.Atoi(r.Form.Get("from")) // 0 is the beginning
	t, err := h.tree(r.Context(), r.Form.Get(fieldFor))
	if err == nil {
		var level LevelVM
		if level, err = t.level(r.Context(), in, r.Form.Get(fieldOnly), max(from, 0), treeView{}); err == nil {
			h.render.OK(w, r, Level(level))
			return
		}
	}
	h.render.FailPage(w, r, err, func(message string) templ.Component {
		return ui.TreeNote(treeID(in)+"-failed", message, true)
	})
}

// Chosen answers with what is known about the chosen folders. It is a POST only because the
// address of a GET has no room for many of them.
func (h *Chooser) Chosen(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	vm, err := h.chosen(r.Context(), r.Form, problem{})
	if err != nil {
		h.render.FailAction(w, r, chosenID, err)
		return
	}
	h.render.OK(w, r, Chosen(vm))
}

// chosen gets what the form has sent, and nothing for a dialog in which nothing is chosen.
func (h *Chooser) chosen(ctx context.Context, v url.Values, wrong problem) (vm ChosenVM, err error) {
	folders := foldersOf(v)
	if all := v[fieldAll]; len(all) > 0 {
		t, err := h.tree(ctx, v.Get(fieldFor))
		if err != nil {
			return vm, err
		}
		for i, in := range all {
			names := ""
			if only := v[fieldOnly]; i < len(only) {
				names = only[i]
			}
			more, err := t.all(ctx, in, names)
			if err != nil {
				return vm, err
			}
			folders = append(folders, more...)
		}
	}
	k := knownFolders{now: h.now()}
	if k.all, err = h.app.Collections(ctx); err != nil {
		return vm, err
	}
	if k.info, err = h.app.FoldersInfo(ctx, newFolders(folders, withSubfolders(v))); err != nil {
		return vm, err
	}
	if len(k.info.Folders) > 0 { // otherwise there is nothing to guess about
		last, err := h.app.Scan(ctx)
		if err != nil {
			return vm, err
		}
		k.withoutUnread(unreadFolders(last, k.now))
		s, err := h.app.Suggestions(ctx)
		if err != nil {
			return vm, err
		}
		k.guesses = NewGuesses(s)
	}
	k.places = fetch.Get(ctx, &err, h.app.Places)
	known := fetch.Get(ctx, &err, h.app.Storage)
	if err != nil {
		return vm, err
	}
	k.tapeBytes = known.Limits.TapeBytes
	vm = newChosen(v, k, wrong)
	return vm, h.chainOfNew(ctx, &vm, k)
}

// Preview says what the settings in the dialog would make of the files of a new collection.
func (h *Chooser) Preview(w http.ResponseWriter, r *http.Request) {
	v := fields(r)
	preview, err := h.app.PreviewCollection(r.Context(), previewRequest(v))
	if err != nil {
		h.render.FailPage(w, r, err, func(message string) templ.Component { return NewPreview(PreviewVM{Text: message}) })
		return
	}
	h.render.OK(w, r, NewPreview(newPreview(preview, kindOf(v))))
}

// Create adds the collection. The dialog closes, and the event stream brings the collection to
// the page. If somebody wants to choose the items first, that page comes next.
func (h *Chooser) Create(w http.ResponseWriter, r *http.Request) {
	v := fields(r)
	set, folders := newCollection(v)
	c, err := h.app.CreateCollection(r.Context(), set, folders)
	if err == nil {
		if choice, ok := app.ItemChoiceOf(*c); ok && choice.NewLater {
			w.Header().Set("HX-Redirect", routes.CollectionItems(c.ID))
			return
		}
	}
	h.answer(w, r, v, err)
}

// Add gives a collection all chosen folders, or none.
func (h *Chooser) Add(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	_, err := h.app.AddFolders(r.Context(), r.PathValue("id"), newFolders(foldersOf(r.Form), withSubfolders(r.Form)))
	h.answer(w, r, r.Form, err)
}

// answer ends an action. If a folder or a field was refused, the right side has everything as
// it was typed, and says at the folder or the field what is wrong.
func (h *Chooser) answer(w http.ResponseWriter, r *http.Request, v url.Values, err error) {
	if wrong, ok := problemOf(err, foldersOf(v)); err != nil && ok {
		if vm, failed := h.chosen(r.Context(), v, wrong); failed == nil {
			h.render.FailPage(w, r, err, func(string) templ.Component { return Chosen(vm) })
			return
		}
	}
	h.live.Answer(w, r, chosenID, err)
}

func newCollection(v url.Values) (collection.Changes, []collection.NewFolder) {
	kind := kindOf(v)
	set := changes(v, kind)
	set.Kind = &kind
	if set.Name != nil && *set.Name == "" {
		set.Name = nil // so that the message is that there has to be one
	}
	return set, newFolders(foldersOf(v), withSubfolders(v))
}

// previewRequest reads a form. That of a collection that exists has no folders, because
// they change without it.
func previewRequest(v url.Values) collection.PreviewRequest {
	if id := v.Get(fieldCollection); id != "" {
		set := settingsChanges(v)
		return collection.PreviewRequest{Collection: id, Kind: set.Kind, Archive: set.Archive, Snapshot: set.Snapshot, Copies: set.Copies}
	}
	kind, folders := kindOf(v), newFolders(foldersOf(v), withSubfolders(v))
	set := changes(v, kind)
	return collection.PreviewRequest{Kind: &kind, Folders: &folders, Archive: set.Archive, Snapshot: set.Snapshot, Copies: set.Copies}
}

// fields returns what the form has sent, with the defaults for what is missing.
func fields(r *http.Request) url.Values {
	r.ParseForm() // what cannot be read is missing, and app says so
	return withDefaults(r.Form)
}

func withDefaults(given url.Values) url.Values {
	v := defaults()
	for field, values := range given {
		v[field] = slices.Clone(values)
	}
	return v
}
