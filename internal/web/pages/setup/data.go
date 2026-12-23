package setup

import (
	"context"
	"hash/fnv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// DataApp is what the step Your data and its dialog need.
type DataApp interface {
	Storage(ctx context.Context) (app.Storage, error)
	StorageTree(ctx context.Context, path string) ([]storage.Node, error)
	Scan(ctx context.Context) (scan.Status, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Places(ctx context.Context) ([]library.Place, error)
	Changes(ctx context.Context) (*collection.NASChanges, error)
	Exclusions(ctx context.Context) (*app.Exclusions, error)
	FolderInfo(ctx context.Context, folder collection.NewFolder) (*collection.FolderInfo, error)
	PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*app.CollectionPreview, error)

	StartScan(ctx context.Context, o scan.Options) (scan.Status, error)
	CancelScan(ctx context.Context) (scan.Status, error)
	Suggestions(ctx context.Context) (*collection.Suggestions, error)
	AcceptSuggestion(ctx context.Context, id string) (c *collection.Collection, created bool, err error)
	UndoSuggestion(ctx context.Context, id string) error
}

var _ DataApp = (*app.App)(nil)

// The fragments of the step. The names are also the ids of their elements. chosenID is in
// the dialog, and has no event: nothing touches what somebody chooses there.
const (
	scanID          = "setup-data-scan"
	collectionsID   = "setup-data-collections"
	dataUndecidedID = "setup-data-undecided"
	leftID          = "setup-data-left"
	countsID        = "setup-data-counts"
	chosenID        = "setup-folders-chosen"
)

// DataHandler has the third step and its dialog.
type DataHandler struct {
	render render.Renderer
	live   *sse.Live
	app    DataApp
	now    func() time.Time
}

// NewData registers the fragments of the step. now is time.Now, except in tests.
func NewData(rd render.Renderer, live *sse.Live, a DataApp, now func() time.Time) *DataHandler {
	h := &DataHandler{render: rd, live: live, app: a, now: now}
	live.Add(scanID, access.Read, h.scan, events.ScanProgress{}, events.ScanDone{}, events.SetupUpdated{}, events.CollectionUpdated{})
	live.Add(collectionsID, access.Read, h.collections, events.CollectionUpdated{}, events.ScanProgress{}, events.ScanDone{}, events.SetupUpdated{}, events.PlacesChanged{})
	live.Add(dataUndecidedID, access.Read, h.undecided, events.CollectionUpdated{}, events.ScanDone{}, events.SetupUpdated{})
	live.Add(leftID, access.Read, h.left, events.CollectionUpdated{}, events.ScanDone{}, events.SetupUpdated{})
	live.AddFor(countsID, access.Read, h.counts) // loaded once for each state, see countsKey
	live.Add(chosenID, access.Read, h.nothingChosen)
	return h
}

func (h *DataHandler) Page(w http.ResponseWriter, r *http.Request) { h.page(w, r, nil) }

// page has a dialog over it, or nil.
func (h *DataHandler) page(w http.ResponseWriter, r *http.Request, dialog *FoldersVM) {
	p := h.live.Page(r)
	vm := DataPageVM{
		Kinds: collections.KindsShort(),
		Scan:  p.Fragment(scanID), Collections: p.Fragment(collectionsID), Undecided: p.Fragment(dataUndecidedID), Left: p.Fragment(leftID),
		LeftOut: p.Fragment(collections.LeftOutID),
		Dialog:  dialog,
	}
	vm.Shell = shell(p, copy.SetupData, layout.StepData)
	h.render.OK(w, r, DataPage(vm))
}

// StartScan begins a scan and returns at once. The events bring what it finds.
func (h *DataHandler) StartScan(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.StartScan(r.Context(), scan.Options{IncludeCloud: r.FormValue(fieldCloud) == "true"})
	h.live.Answer(w, r, scanID, err)
}

func (h *DataHandler) CancelScan(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CancelScan(r.Context())
	h.live.Answer(w, r, scanID, err)
}

// Accept creates the collection of a suggestion, and Undo removes it again. The answer has
// the list as it is now, also after an error: then the suggestion has changed.
func (h *DataHandler) Accept(w http.ResponseWriter, r *http.Request) {
	_, _, err := h.app.AcceptSuggestion(r.Context(), r.PathValue("id"))
	h.live.Answer(w, r, collectionsID, err)
}

func (h *DataHandler) Undo(w http.ResponseWriter, r *http.Request) {
	h.live.Answer(w, r, collectionsID, h.app.UndoSuggestion(r.Context(), r.PathValue("id")))
}

// fieldCloud is in the form of the API too.
const fieldCloud = "include_cloud"

// What the fragments load.

func (h *DataHandler) scan(ctx context.Context) (templ.Component, error) {
	status, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	s, err := h.app.Storage(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	vm := newDataScan(status, s.Mounts, h.now())
	vm.missing(collections.NewUnscanned(all, status, scanID))
	return DataScan(vm), nil
}

func (h *DataHandler) collections(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	with := collections.QuickContext{All: all, Target: collectionsID}
	if with.Places, err = h.app.Places(ctx); err != nil {
		return nil, err
	}
	excluded, err := h.app.Exclusions(ctx)
	if err != nil {
		return nil, err
	}
	with.Excluded = excluded.Paths
	status, err := h.app.Scan(ctx)
	if err != nil {
		return nil, err
	}
	with.Scanning = status.State == scan.Walking
	with.Counts = func(c collection.Collection) string { return sse.ID(countsID, countsKey(c, status)) }
	s, err := h.app.Suggestions(ctx)
	if err != nil {
		return nil, err
	}
	return DataCollections(newDataCollections(with, s, status)), nil
}

// counts goes through all files of the collection, so the page asks for it when everything
// else is there.
func (h *DataHandler) counts(ctx context.Context, key string) (templ.Component, error) {
	id, _, _ := strings.Cut(key, ".")
	preview, err := h.app.PreviewCollection(ctx, collection.PreviewRequest{Collection: id})
	if err != nil {
		return nil, err
	}
	return collections.QuickCounts(collections.NewQuickCounts(sse.ID(countsID, key), id, preview)), nil
}

// countsKey is another one whenever the counts may be others: after a change of the
// collection or of its folders, and after a scan.
func countsKey(c collection.Collection, status scan.Status) string {
	state := fnv.New32a()
	add := func(n int64) { state.Write(strconv.AppendInt(nil, n, 36)); state.Write([]byte{'.'}) }
	add(c.Version)
	for _, f := range c.Folders {
		add(f.ID)
	}
	if status.FinishedAt != nil {
		add(status.FinishedAt.UnixNano())
	}
	return c.ID + "." + strconv.FormatUint(uint64(state.Sum32()), 36)
}

func (h *DataHandler) undecided(ctx context.Context) (templ.Component, error) {
	changes, err := h.app.Changes(ctx)
	if err != nil {
		return nil, err
	}
	all, err := h.app.Collections(ctx)
	if err != nil {
		return nil, err
	}
	excluded, err := h.app.Exclusions(ctx)
	if err != nil {
		return nil, err
	}
	s, err := h.app.Suggestions(ctx)
	if err != nil {
		return nil, err
	}
	known, err := h.app.Storage(ctx)
	if err != nil {
		return nil, err
	}
	return collections.Undecided(newDataUndecided(changes, all, excluded.Paths, s, known.Mounts)), nil
}

func (h *DataHandler) left(ctx context.Context) (templ.Component, error) {
	changes, err := h.app.Changes(ctx)
	if err != nil {
		return nil, err
	}
	return DataLeft(newDataLeft(changes)), nil
}

// DataPageVM has the fragments, which load themselves.
type DataPageVM struct {
	Shell                              layout.SetupVM
	Kinds                              []collections.KindVM
	Scan, Collections, Undecided, Left templ.Component
	LeftOut                            templ.Component // collections.LeftOutID
	Dialog                             *FoldersVM      // nil unless the address is that of the dialog
}

// DataScanVM is the line about the scan.
type DataScanVM struct {
	Status   string // read out by screen readers, so it has no number that changes
	Title    string
	Detail   string
	Notes    []string
	HasBar   bool
	Pct      int
	Problems []ProblemVM
	More     string // of them
	NoMount  bool
	Start    *ui.Action
	Stop     *ui.Action
}

type ProblemVM struct{ Path, Message string }

// shownProblems is how many the step has. The page Problems has all of them.
const shownProblems = 5

func newDataScan(s scan.Status, mounts []storage.Mount, now time.Time) DataScanVM {
	target := "#" + scanID
	start := &ui.Action{Label: copy.DataScanAgain, URL: routes.Scan(), Target: target}
	vm := DataScanVM{NoMount: len(mounts) == 0, Notes: []string{}}
	count := format.CountOf(len(mounts), copy.DataMountOne, copy.DataMountMany)
	files := format.CountOf(s.Found.Files, copy.CollectionFile, copy.CollectionFileMany)
	switch {
	case s.State != scan.Idle:
		vm.Status, vm.Title = copy.DataScanning, copy.DataScanning
		vm.Detail = copy.DataScanFound(files, format.Bytes(s.Found.Bytes))
		if s.Expected > 0 && s.State == scan.Walking {
			vm.HasBar, vm.Pct = true, format.Percent(s.Found.Files, s.Expected)
			vm.Detail = copy.DataScanOf(files, format.Count(s.Expected))
		}
		vm.Notes = append(vm.Notes, copy.DataScanMore)
		if s.State == scan.Reading {
			vm.Notes[0] = copy.DataScanReading
		}
		if s.WaitsForJob > 0 {
			vm.Notes = append(vm.Notes, copy.DataScanWaits(strconv.FormatInt(s.WaitsForJob, 10)))
		}
		vm.Stop = &ui.Action{Label: copy.DataScanStop, URL: routes.ScanCancel(), Target: target}
		return vm
	case vm.NoMount:
		vm.Title = copy.SetupMountsNone
		return vm
	case s.StartedAt == nil:
		vm.Title, vm.Detail = count, copy.DataScanNever
		start.Label, start.Kind = copy.DataScanNow, ui.BtnPrimary
		vm.Start = start
		return vm
	}
	vm.Title, vm.Start = copy.DataMounts(count, files), start
	when := s.StartedAt
	if s.FinishedAt != nil {
		when = s.FinishedAt
	}
	vm.Status = copy.DataScanned(format.DateTime(*when, now))
	vm.Detail = settings.MountKinds(mounts) + " · " + vm.Status + ", " + copy.DataScanOnly
	if ended := copy.DataScanEnded(string(s.Result)); ended != "" {
		vm.Notes = append(vm.Notes, ended)
	}
	for _, p := range s.Problems[:min(len(s.Problems), shownProblems)] {
		vm.Problems = append(vm.Problems, ProblemVM{p.Path, p.Message})
	}
	if more := len(s.Problems) - len(vm.Problems) + s.MoreProblems; more > 0 {
		vm.More = copy.DataScanMoreProblems(format.Count(more))
	}
	return vm
}

// missing says that the last scan did not know all folders of the collections.
func (vm *DataScanVM) missing(u collections.UnscannedVM) {
	if u.Scan != nil && vm.Start != nil && vm.Start.Label != copy.DataScanNow {
		vm.Notes = append(vm.Notes, u.Text)
		vm.Start.Label, vm.Start.Kind = copy.DataScanNow, ui.BtnPrimary
	}
}

// DataCollectionsVM has a card for each collection, and one for each suggestion.
type DataCollectionsVM struct {
	Summary string
	Cards   []collections.QuickVM
	New     ui.DialogBtnProps

	// Suggested has a title if there is something in it, and Note says what is missing.
	Suggested      []collections.SuggestionVM
	SuggestedTitle string
	SuggestedCount string
	Note           string
}

func newDataCollections(with collections.QuickContext, s *collection.Suggestions, status scan.Status) DataCollectionsVM {
	vm := DataCollectionsVM{New: ui.DialogBtnProps{
		Label: copy.DataCollectionNew, URL: routes.SetupFoldersWith(routes.FoldersView{Collection: routes.FoldersToNew}), Place: foldersPlaceID, Kind: ui.BtnSolid,
	}}
	var bytes int64
	for _, c := range with.All {
		card := collections.NewQuick(c, with)
		card.AddFolder = ui.DialogBtnProps{
			Label: copy.DataAddFolder, Of: c.Name, URL: routes.SetupFoldersWith(routes.FoldersView{Collection: c.ID}), Place: foldersPlaceID, Kind: ui.BtnDashed, Size: ui.Size32,
		}
		if len(s.Accepted) > 0 {
			card.Origin = copy.DataMadeByYou
		}
		for _, one := range s.Accepted {
			if one.Collection == c.ID {
				card.AcceptedAs(one, collectionsID)
			}
		}
		bytes += c.Statistics.Bytes
		vm.Cards = append(vm.Cards, card)
	}
	if len(vm.Cards) > 0 {
		vm.Summary = format.CountOf(len(vm.Cards), copy.DataCollectionOne, copy.DataCollectionMany)
	}
	if bytes > 0 { // not before a scan has looked into the folders
		vm.Summary += " · " + format.Bytes(bytes)
	}
	for _, one := range s.New {
		vm.Suggested = append(vm.Suggested, collections.NewSuggestion(one, s, collectionsID))
	}
	if n := len(vm.Suggested); n > 0 {
		vm.SuggestedTitle, vm.SuggestedCount = copy.SuggestTitle, format.CountOf(n, copy.SuggestOne, copy.SuggestMany)
	}
	vm.Note = suggestNote(s, status, len(with.All) > 0)
	return vm
}

// suggestNote says why there is no suggestion, or why those that there are may change. If
// there are collections, it is no surprise that nothing is left to suggest.
func suggestNote(s *collection.Suggestions, status scan.Status, some bool) string {
	runs := status.State != scan.Idle
	switch {
	case s.ScannedAt == nil && runs:
		return copy.SuggestScanning
	case s.ScannedAt == nil && status.StartedAt == nil:
		return copy.SuggestNever
	case s.ScannedAt == nil:
		return copy.SuggestUnfinished
	case len(s.New) > 0 && runs:
		return copy.SuggestOlder
	case len(s.New) == 0 && len(s.Folders) > 0 && !some:
		return copy.SuggestNothing
	}
	return ""
}

func newDataUndecided(changes *collection.NASChanges, all []collection.Collection, excluded []string, s *collection.Suggestions, mounts []storage.Mount) collections.UndecidedVM {
	vm := collections.UndecidedOn(dataUndecidedID, changes.NotInCollection, all, excluded)
	if changes.ScannedAt == nil {
		vm.None = copy.DataUnfinished
	}
	for i := range vm.Rows {
		row, f := &vm.Rows[i], changes.NotInCollection.Folders[i]
		row.Guess = collections.Guess(f.Path, s, all)
		row.Choose = &ui.DialogBtnProps{Label: copy.DataAddTo, Of: format.Path(f.Path), URL: routes.SetupFoldersWith(routes.FoldersView{Folder: f.Path}), Place: foldersPlaceID}
		if f.Amount == nil && kindAt(mounts, f.Path) == storage.Cloud {
			row.Guess = copy.DataCloud
			row.Scan = &ui.Action{Label: copy.DataScanNow, Of: format.Path(f.Path), URL: routes.Scan(), Name: fieldCloud, Value: "true", Target: "#" + dataUndecidedID}
		}
	}
	return vm
}

// kindAt returns the kind of the mount that has a folder.
func kindAt(mounts []storage.Mount, path string) storage.Kind {
	var of storage.Mount
	for _, m := range mounts {
		if (path == m.Path || strings.HasPrefix(path, m.Path+"/")) && len(m.Path) >= len(of.Path) {
			of = m
		}
	}
	return of.Kind
}

// DataLeftVM says how many folders are undecided.
type DataLeftVM struct {
	Text string
	Warn bool
}

func newDataLeft(changes *collection.NASChanges) DataLeftVM {
	n := len(changes.NotInCollection.Folders) + changes.NotInCollection.More
	switch {
	case n > 0:
		return DataLeftVM{copy.DataUndecided(format.Count(n), n == 1), true}
	case changes.ScannedAt == nil:
		return DataLeftVM{}
	}
	return DataLeftVM{Text: copy.DataAllDecided}
}
