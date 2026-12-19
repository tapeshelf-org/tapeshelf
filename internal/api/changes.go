package api

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// Changes are what the storage folder has and the tapes do not know yet, in JSON.
type Changes struct {
	ScannedAt *time.Time `json:"scanned_at"`
	ChangeAmounts
	NotInCollection NotInCollection     `json:"not_in_collection"`
	Collections     []CollectionChanges `json:"collections"`
}

// ChangeAmounts are the sums of changes in JSON.
type ChangeAmounts struct {
	NewOrChanged struct {
		Items int64 `json:"items"`
		catalog.Amount
	} `json:"new_or_changed"`
	Moved            catalog.Amount `json:"moved"`
	Deleted          catalog.Amount `json:"deleted"`
	DeletedNotOnTape catalog.Amount `json:"deleted_not_on_tape"`
}

// NotInCollection is what belongs to no collection, in JSON.
type NotInCollection struct {
	catalog.Amount
	Folders     []UnassignedFolder `json:"folders"`
	MoreFolders int                `json:"more_folders"`
	Loose       catalog.Amount     `json:"loose"`
}

// UnassignedFolder is a folder that belongs to no collection, in JSON.
type UnassignedFolder struct {
	Path      string     `json:"path"`
	Whole     bool       `json:"whole"`
	Files     *int64     `json:"files"`
	Bytes     *int64     `json:"bytes"`
	ScannedAt *time.Time `json:"scanned_at"`
}

// CollectionChanges are the changes of one collection in JSON.
type CollectionChanges struct {
	Collection string           `json:"collection"`
	Name       string           `json:"name"`
	Kind       collection.Kind  `json:"kind"`
	State      collection.State `json:"state"`
	Copies     int              `json:"copies"`
	ScannedAt  *time.Time       `json:"scanned_at"`
	Since      *time.Time       `json:"since"`
	ChangeAmounts
	LaterItems int64    `json:"later_items"` // that the user keeps for later
	LaterBytes int64    `json:"later_bytes"`
	Volumes    []Volume `json:"volumes"`
}

// ChangedFile is a file in the list of changes in JSON.
type ChangedFile struct {
	ID         int64                `json:"id"`
	Collection string               `json:"collection"`
	Path       string               `json:"path"`
	Change     string               `json:"change"`
	FoundAt    time.Time            `json:"found_at"`
	MovedTo    string               `json:"moved_to"`
	SizeBytes  int64                `json:"size_bytes"`
	ModifiedAt time.Time            `json:"modified_at"`
	Version    int64                `json:"version"`
	TapeState  collection.TapeState `json:"tape_state"`
	OnTapes    []OnTape             `json:"on_tapes"`
}

// OnTape is a version of a file on a tape in JSON.
type OnTape struct {
	Version    int64             `json:"version"`
	Tape       string            `json:"tape"`
	CopyNumber int               `json:"copy_number"`
	Condition  library.Condition `json:"condition"`
	WrittenAt  time.Time         `json:"written_at"`
	Verified   bool              `json:"verified"`
}

func toChangeAmounts(a collection.Amounts) (result ChangeAmounts) {
	result.NewOrChanged.Items, result.NewOrChanged.Amount = a.Items, a.NewOrChanged
	result.Moved, result.Deleted, result.DeletedNotOnTape = a.Moved, a.Deleted, a.Unsaved
	return result
}

func toUnassignedFolder(f collection.UnassignedFolder) UnassignedFolder {
	result := UnassignedFolder{Path: f.Path, Whole: f.Whole, ScannedAt: utc(f.ScannedAt)}
	if f.Amount != nil {
		result.Files, result.Bytes = &f.Amount.Files, &f.Amount.Bytes
	}
	return result
}

func toCollectionChanges(c collection.CollectionChanges) CollectionChanges {
	of := c.Collection
	return CollectionChanges{
		Collection: of.ID, Name: of.Name, Kind: of.Kind, State: of.State, Copies: of.Copies, ScannedAt: utc(c.ScannedAt), Since: utc(c.Since),
		ChangeAmounts: toChangeAmounts(c.Amounts), LaterItems: c.Later.Items, LaterBytes: c.Later.Bytes, Volumes: each(of.Volumes, toVolume),
	}
}

func toChangedFile(f collection.ChangedFile) ChangedFile {
	result := ChangedFile{
		ID: f.ID, Collection: f.Collection, Path: f.Path, Change: string(f.Kind), FoundAt: f.FoundAt.UTC(), MovedTo: f.MovedTo,
		SizeBytes: f.Size, ModifiedAt: f.ModTime.UTC(), Version: f.N, TapeState: f.TapeState,
		OnTapes: each(f.OnTapes, func(o collection.OnTape) OnTape {
			return OnTape{
				Version: o.Version, Tape: o.Tape.ID, CopyNumber: o.Tape.Copy, Condition: o.Tape.Condition, WrittenAt: o.WrittenAt.UTC(), Verified: o.Verified,
			}
		}),
	}
	if f.Kind == catalog.NewOrChanged {
		if result.Change = "new"; f.Changed {
			result.Change = "changed"
		}
	}
	return result
}

func (a *API) getChanges(r *http.Request) (*response, error) {
	c, err := a.app.Changes(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(Changes{
		ScannedAt: utc(c.ScannedAt), ChangeAmounts: toChangeAmounts(c.Amounts),
		NotInCollection: NotInCollection{
			Amount: c.NotInCollection.Amount, Folders: each(c.NotInCollection.Folders, toUnassignedFolder), MoreFolders: c.NotInCollection.More,
			Loose: c.NotInCollection.Loose,
		},
		Collections: each(c.Collections, toCollectionChanges),
	})
}

func (a *API) listChangedFiles(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	files, err := a.app.ChangedFiles(r.Context(), collection.ChangeFilter{
		Kind: catalog.ChangeKind(query.Get("change")), Collection: query.Get("collection"), Folder: query.Get("path"),
	}, page)
	if err != nil {
		return nil, err
	}
	return okPage(files, toChangedFile)
}
