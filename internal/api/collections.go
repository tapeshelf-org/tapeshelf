package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// Collection is a collection in JSON. The settings of other kinds are null.
type Collection struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Kind       collection.Kind   `json:"kind"`
	State      collection.State  `json:"state"`
	Version    int64             `json:"version"`
	Folders    []Folder          `json:"folders"`
	Copies     int               `json:"copies"`
	CopyPlaces []string          `json:"copy_places"`
	LabelName  string            `json:"label_name"`
	Color      label.Colour      `json:"color"`
	Archive    *ArchiveSettings  `json:"archive"`
	Snapshot   *SnapshotSettings `json:"snapshot"`
	Photos     *PhotoSettings    `json:"photos"`
	Exporter   *ExporterSettings `json:"exporter"` // null without one
	Stats      CollectionStats   `json:"stats"`
	Volumes    []Volume          `json:"volumes"`
	TooLarge   *[]TooLargeItem   `json:"too_large"` // null where nobody makes a plan
}

func toTooLarge(i collection.TooLargeItem) TooLargeItem { return TooLargeItem{i.Path, i.Size, i.Room} }

// TooLargeItem is an item that does not fit on an empty tape, in JSON.
type TooLargeItem struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"` // on a tape
	RoomBytes int64  `json:"room_bytes"`
}

// Folder is a folder of a collection in JSON.
type Folder struct {
	ID                int64        `json:"id"`
	Path              string       `json:"path"`
	IncludeSubfolders bool         `json:"include_subfolders"`
	SizeBytes         *int64       `json:"size_bytes"` // null before the first scan
	MountKind         storage.Kind `json:"mount_kind"`
}

// ArchiveSettings are the settings of the kinds archive and photos in JSON.
type ArchiveSettings struct {
	ItemDepth     int    `json:"item_depth"`
	PackBelow     int64  `json:"pack_below_bytes"`
	PackMax       int64  `json:"pack_max_bytes"`
	StartVolumeAt int64  `json:"start_volume_at_bytes"`
	KeepOpenAbove int64  `json:"keep_open_above_bytes"`
	FillGaps      bool   `json:"fill_gaps"`
	NewItems      string `json:"new_items"` // now or later
}

// SnapshotSettings are the settings of the kind snapshot in JSON.
type SnapshotSettings struct {
	EveryMonths int        `json:"every_months"`
	Mode        string     `json:"mode"`
	PreCommand  string     `json:"pre_command"`
	ChainTapes  int        `json:"chain_tapes"`
	NextAt      *time.Time `json:"next_at"` // null while nothing is scheduled
}

// PhotoSettings are the settings of the kind photos in JSON.
type PhotoSettings struct {
	PreviewPx int    `json:"preview_px"`
	KeepLocal string `json:"keep_local"`
	SaveGPS   bool   `json:"save_gps"`
}

// CollectionStats are the numbers of a collection in JSON.
type CollectionStats struct {
	OnTapeBytes  int64 `json:"on_tape_bytes"`
	WaitingBytes int64 `json:"waiting_bytes"`
	LaterItems   int64 `json:"later_items"` // that the user keeps for later
	LaterBytes   int64 `json:"later_bytes"`
	Items        int64 `json:"items"`
	Files        int64 `json:"files"`
	Volumes      int   `json:"volumes"` // with a tape
}

// collectionBody are the fields of a request that creates or changes a collection.
// One that is missing is nil.
type collectionBody struct {
	Version    *int64            `json:"version"` // only to change
	Folders    *[]newFolder      `json:"folders"` // only to create
	Name       *string           `json:"name"`
	LabelName  *string           `json:"label_name"`
	Color      *label.Colour     `json:"color"`
	Kind       *collection.Kind  `json:"kind"`
	State      *collection.State `json:"state"`
	Copies     *int              `json:"copies"`
	CopyPlaces *[]string         `json:"copy_places"`
	Archive    *archiveChanges   `json:"archive"`
	Snapshot   *snapshotChanges  `json:"snapshot"`
	Photos     *photoChanges     `json:"photos"`
	Exporter   exporterChanges   `json:"exporter"`
}

// These have the fields of the structs in collection, so that Go converts them.
type (
	archiveChanges struct {
		ItemDepth     *int    `json:"item_depth"`
		PackBelow     *int64  `json:"pack_below_bytes"`
		PackMax       *int64  `json:"pack_max_bytes"`
		StartVolumeAt *int64  `json:"start_volume_at_bytes"`
		KeepOpenAbove *int64  `json:"keep_open_above_bytes"`
		FillGaps      *bool   `json:"fill_gaps"`
		NewItems      *string `json:"new_items"`
	}
	snapshotChanges struct {
		EveryMonths *int    `json:"every_months"`
		Mode        *string `json:"mode"`
		PreCommand  *string `json:"pre_command"`
		ChainTapes  *int    `json:"chain_tapes"`
	}
	photoChanges struct {
		PreviewPx *int    `json:"preview_px"`
		KeepLocal *string `json:"keep_local"`
		SaveGPS   *bool   `json:"save_gps"`
	}
)

func (c collectionBody) toDomain() collection.Changes {
	return collection.Changes{
		Name: c.Name, LabelName: c.LabelName, Colour: c.Color, Kind: c.Kind, State: c.State, Copies: c.Copies, CopyPlaces: c.CopyPlaces,
		Archive: (*collection.ArchiveChanges)(c.Archive), Snapshot: (*collection.SnapshotChanges)(c.Snapshot), Photos: (*collection.PhotoChanges)(c.Photos),
		Exporter: c.Exporter.ExporterChanges,
	}
}

// newFolder is a folder in a request. Without include_subfolders it has them.
type newFolder struct {
	Path              string `json:"path"`
	IncludeSubfolders *bool  `json:"include_subfolders"`
}

func (f newFolder) toDomain() collection.NewFolder {
	return collection.NewFolder{Path: f.Path, IncludeSubfolders: f.IncludeSubfolders == nil || *f.IncludeSubfolders}
}

func toFolder(f collection.Folder) Folder {
	return Folder{ID: f.ID, Path: f.Path, IncludeSubfolders: f.IncludeSubfolders, SizeBytes: f.Size, MountKind: f.MountKind}
}

func toCollection(c collection.Collection) Collection {
	result := Collection{
		ID: c.ID, Name: c.Name, Kind: c.Kind, State: c.State, Version: c.Version, Folders: each(c.Folders, toFolder),
		Copies: c.Copies, CopyPlaces: each(c.CopyPlaces, same[string]), LabelName: c.LabelName, Color: c.Colour,
		Archive: (*ArchiveSettings)(c.Settings.Archive), Photos: (*PhotoSettings)(c.Settings.Photos),
		Exporter: (*ExporterSettings)(c.Settings.Exporter),
		Stats: CollectionStats{
			OnTapeBytes: c.Statistics.OnTapeBytes, WaitingBytes: c.Statistics.WaitingBytes,
			LaterItems: c.Statistics.LaterItems, LaterBytes: c.Statistics.LaterBytes,
			Items: c.Statistics.Items, Files: c.Statistics.Files,
		},
		Volumes: each(c.Volumes, toVolume),
	}
	for _, v := range c.Volumes {
		if v.State != library.VolumePlanned {
			result.Stats.Volumes++
		}
	}
	result.Snapshot = toSnapshotSettings(c.Settings.Snapshot)
	if !c.NextSnapshot.IsZero() {
		result.Snapshot.NextAt = utc(&c.NextSnapshot)
	}
	return result
}

func toSnapshotSettings(s *collection.SnapshotSettings) *SnapshotSettings {
	if s == nil {
		return nil
	}
	return &SnapshotSettings{EveryMonths: s.EveryMonths, Mode: s.Mode, PreCommand: s.PreCommand, ChainTapes: s.ChainTapes}
}

func (a *API) listCollections(r *http.Request) (*response, error) {
	collections, err := a.app.Collections(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(each(collections, toCollection))
}

func (a *API) getCollection(r *http.Request) (*response, error) {
	c, err := a.app.PlannedCollection(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	result := toCollection(c.Collection)
	result.Volumes = each(c.Volumes, toPlannedVolume)
	result.TooLarge = new(each(c.TooLarge, toTooLarge))
	return ok(result)
}

func (a *API) createCollection(r *http.Request) (*response, error) {
	var body collectionBody
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	if body.Version != nil {
		return nil, fault.Invalid("version", "is not a field of this request.")
	}
	var folders []newFolder
	if body.Folders != nil {
		folders = *body.Folders
	}
	c, err := a.app.CreateCollection(r.Context(), body.toDomain(), each(folders, newFolder.toDomain))
	if err != nil {
		return nil, err
	}
	return created(toCollection(*c))
}

// PlanPreview is what settings that are not stored would do, in JSON. A number that
// nobody knows yet is null.
type PlanPreview struct {
	Folders        []PreviewFolder `json:"folders"`
	Estimated      bool            `json:"estimated"`
	Files          *int64          `json:"files"`
	Bytes          *int64          `json:"bytes"`
	WaitingBytes   *int64          `json:"waiting_bytes"`
	LaterBytes     *int64          `json:"later_bytes"`
	Items          *int64          `json:"items"`
	MarkedItems    *int64          `json:"marked_items"`
	LargestItem    *int64          `json:"largest_item_bytes"`
	PackedFiles    *int64          `json:"packed_files"`
	Packs          *int64          `json:"packs"`
	TapesNeeded    *int64          `json:"tapes_needed"`
	TapeGeneration *string         `json:"tape_generation"`
	TooLargeItems  *int64          `json:"too_large_items"`
	Chain          *ChainOutlook   `json:"chain"` // only of the kind snapshot
}

// ChainOutlook is what settings mean for the chains of a snapshot collection, in JSON. A number
// that nobody can know yet is null.
type ChainOutlook struct {
	ChainTapes          int     `json:"chain_tapes"`
	TapeGeneration      string  `json:"tape_generation"`
	AssumedGeneration   bool    `json:"assumed_generation"`
	FullCopyBytes       int64   `json:"full_copy_bytes"`
	FullCopyTapes       int     `json:"full_copy_tapes"`
	FullCopyFitsFrom    *string `json:"full_copy_fits_from"`
	TooLarge            bool    `json:"too_large"`
	ChangeBytes         *int64  `json:"change_bytes"`
	RoomBytes           *int64  `json:"room_bytes"`
	Snapshots           *int    `json:"snapshots"`
	MoreSnapshots       bool    `json:"more_snapshots"`
	FullCopyEveryMonths *int    `json:"full_copy_every_months"`
	NewTapeEveryMonths  *int    `json:"new_tape_every_months"`
}

func toChainOutlook(o *collection.ChainOutlook) *ChainOutlook {
	if o == nil {
		return nil
	}
	chosen := o.Chosen
	result := &ChainOutlook{
		ChainTapes: chosen.Tapes, TapeGeneration: o.Generation.String(), AssumedGeneration: o.Assumed,
		FullCopyBytes: o.Full.Bytes, FullCopyTapes: o.FullTapes, TooLarge: o.TooLarge, MoreSnapshots: chosen.More,
	}
	if o.FitsFrom != 0 {
		result.FullCopyFitsFrom = new(o.FitsFrom.String())
	}
	if o.Each != nil {
		result.ChangeBytes = &o.Each.Bytes
	}
	if chosen.Fits {
		result.RoomBytes = &chosen.Room
	}
	if chosen.Snapshots > 0 {
		result.Snapshots, result.FullCopyEveryMonths, result.NewTapeEveryMonths = &chosen.Snapshots, &chosen.Months, &chosen.TapeMonths
	}
	return result
}

// PreviewFolder says how much of a folder a PlanPreview is based on, in JSON.
type PreviewFolder struct {
	Path      string           `json:"path"`
	Known     collection.Known `json:"known"`
	ScannedAt *time.Time       `json:"scanned_at"`
}

func toPlanPreview(p app.CollectionPreview) PlanPreview {
	result := PlanPreview{
		Folders: each(p.Folders, func(f collection.PreviewFolder) PreviewFolder {
			return PreviewFolder{f.Path, f.Known, utc(f.ScannedAt)}
		}),
		Estimated: !p.Exact(), Files: p.Files, Bytes: p.Bytes, WaitingBytes: p.Waiting, LaterBytes: p.Later, Items: p.Items, MarkedItems: p.Marked,
		LargestItem: p.LargestItem, PackedFiles: p.Packed, Packs: p.Packs, TapesNeeded: p.TapesNeeded, TooLargeItems: p.TooLarge,
		Chain: toChainOutlook(p.Chain),
	}
	if p.Generation != 0 {
		result.TapeGeneration = new(p.Generation.String())
	}
	return result
}

func (a *API) previewCollection(r *http.Request) (*response, error) {
	var body struct {
		Collection string           `json:"collection"`
		Kind       *collection.Kind `json:"kind"`
		Folders    *[]newFolder     `json:"folders"`
		Archive    *archiveChanges  `json:"archive"`
		Snapshot   *snapshotChanges `json:"snapshot"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	request := collection.PreviewRequest{Collection: body.Collection, Kind: body.Kind, Archive: (*collection.ArchiveChanges)(body.Archive), Snapshot: (*collection.SnapshotChanges)(body.Snapshot)}
	if body.Folders != nil {
		request.Folders = new(each(*body.Folders, newFolder.toDomain))
	}
	preview, err := a.app.PreviewCollection(r.Context(), request)
	if err != nil {
		return nil, err
	}
	return ok(toPlanPreview(*preview))
}

func (a *API) updateCollection(r *http.Request) (*response, error) {
	var body collectionBody
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	if body.Folders != nil {
		return nil, fault.Invalid("folders", "cannot be changed here. Add and remove them one by one.")
	}
	var version int64
	if body.Version != nil {
		version = *body.Version
	}
	c, err := a.app.UpdateCollection(r.Context(), r.PathValue("id"), version, body.toDomain())
	if err != nil {
		return nil, err
	}
	return ok(toCollection(*c))
}

func (a *API) stopCollection(r *http.Request) (*response, error) {
	if err := a.app.StopCollection(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) deleteCollection(r *http.Request) (*response, error) {
	if err := a.app.DeleteCollection(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) addFolder(r *http.Request) (*response, error) {
	var body newFolder
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	folder, err := a.app.AddFolder(r.Context(), r.PathValue("id"), body.toDomain())
	if err != nil {
		return nil, err
	}
	return created(toFolder(*folder))
}

func (a *API) addFolders(r *http.Request) (*response, error) {
	var body struct {
		Folders []newFolder `json:"folders"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	folders, err := a.app.AddFolders(r.Context(), r.PathValue("id"), each(body.Folders, newFolder.toDomain))
	if err != nil {
		return nil, err
	}
	return created(each(folders, toFolder))
}

func (a *API) removeFolder(r *http.Request) (*response, error) {
	folder, err := readID(r, "fid")
	if err != nil {
		return nil, err
	}
	if err := a.app.RemoveFolder(r.Context(), r.PathValue("id"), folder); err != nil {
		return nil, err
	}
	return done()
}

// exclusions are what no collection gets: folders by their paths, and names by patterns.
type exclusions struct {
	Paths    []string `json:"paths"`
	Patterns []string `json:"patterns"`
	LeftOut  leftOut  `json:"left_out"`
}

// leftOut is what the patterns left out at the last scan that has counted it.
type leftOut struct {
	CountedAt *time.Time       `json:"counted_at"`
	Patterns  []leftOutPattern `json:"patterns"`
	Skipped   []string         `json:"skipped"` // see app.Exclusions
	Unread    []string         `json:"unread"`  // the same
}

type leftOutPattern struct {
	Pattern string `json:"pattern"`
	Files   int64  `json:"files"`
	Bytes   int64  `json:"bytes"`
}

func toExclusions(e *app.Exclusions) exclusions {
	out := exclusions{Paths: append([]string{}, e.Paths...), Patterns: append([]string{}, e.Patterns...), LeftOut: leftOut{Patterns: []leftOutPattern{}, Skipped: append([]string{}, e.Skipped...), Unread: append([]string{}, e.Unread...)}}
	if e.CountedAt != nil {
		at := e.CountedAt.UTC()
		out.LeftOut.CountedAt = &at
	}
	for _, c := range e.Counted {
		out.LeftOut.Patterns = append(out.LeftOut.Patterns, leftOutPattern{Pattern: c.Pattern, Files: c.Files, Bytes: c.Bytes})
	}
	return out
}

func (a *API) getExclusions(r *http.Request) (*response, error) {
	e, err := a.app.Exclusions(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toExclusions(e))
}

func (a *API) setExclusions(r *http.Request) (*response, error) {
	var body struct {
		Paths    []string `json:"paths"`
		Patterns []string `json:"patterns"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	if body.Paths == nil && body.Patterns == nil {
		// An empty body must not look as if it had done something.
		return nil, fault.Invalid("paths", "or patterns is required. Send [] to leave out nothing.")
	}
	e, err := a.app.SetExclusions(r.Context(), app.ExclusionsChange{Paths: body.Paths, Patterns: body.Patterns})
	if err != nil {
		return nil, err
	}
	return ok(toExclusions(e))
}
