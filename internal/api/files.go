package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// File is a file of the catalog in JSON.
type File struct {
	ID         int64              `json:"id"`
	Collection string             `json:"collection"`
	ItemID     *int64             `json:"item_id"`
	Path       string             `json:"path"`
	SizeBytes  int64              `json:"size_bytes"`
	ModifiedAt time.Time          `json:"modified_at"`
	SHA256     string             `json:"sha256"`
	NASStatus  catalog.NASStatus  `json:"nas_status"`
	MovedTo    string             `json:"moved_to"`
	TapeStatus catalog.TapeStatus `json:"tape_status"`
	Versions   []FileVersion      `json:"versions"`
	// Meta is null if nothing of it is known.
	Meta *FileDetails `json:"meta"`
}

// FileVersion is a version of a file in JSON.
type FileVersion struct {
	N          int64      `json:"n"`
	WrittenAt  *time.Time `json:"written_at"`
	Job        *int64     `json:"job"`
	SHA256     string     `json:"sha256"`
	SizeBytes  int64      `json:"size_bytes"`
	ModifiedAt time.Time  `json:"modified_at"`
	Locations  []Location `json:"locations"`
}

// Location is a place on a tape in JSON.
type Location struct {
	Tape       string            `json:"tape"`
	CopyNumber int               `json:"copy_number"`
	Condition  library.Condition `json:"condition"`
	Counts     bool              `json:"counts"`
	Pack       string            `json:"pack"`
	Offset     int64             `json:"offset"`
	Partition  string            `json:"partition"`
	StartBlock int64             `json:"start_block"`
	PartOffset int64             `json:"part_offset"`
	SizeBytes  int64             `json:"size_bytes"`
	WrittenAt  time.Time         `json:"written_at"`
	VerifiedAt *time.Time        `json:"verified_at"`
}

// FolderNode is a folder of a collection, with the totals of everything in it, in JSON.
type FolderNode struct {
	Name         string               `json:"name"`
	Path         string               `json:"path"`
	ItemID       *int64               `json:"item_id"`
	HasFolders   bool                 `json:"has_folders"`
	Status       catalog.FolderStatus `json:"status"`
	Files        int64                `json:"files"`
	SizeBytes    int64                `json:"size_bytes"`
	WaitingFiles int64                `json:"waiting_files"`
	WaitingBytes int64                `json:"waiting_bytes"`
	LaterFiles   int64                `json:"later_files"`
	LaterBytes   int64                `json:"later_bytes"`
	GoneFiles    int64                `json:"gone_files"`
	MovedFiles   int64                `json:"moved_files"`
	OnTapes      []TapeShare          `json:"on_tapes"`
}

// TapeShare is how much of a folder or an item was written to a tape, in JSON.
type TapeShare struct {
	Tape       string            `json:"tape"`
	CopyNumber int               `json:"copy_number"`
	Condition  library.Condition `json:"condition"`
	Files      int64             `json:"files"`
	SizeBytes  int64             `json:"size_bytes"`
}

// FolderEntry is a folder or a file in a list, in JSON. The other one is null.
type FolderEntry struct {
	Folder *FolderNode `json:"folder"`
	File   *File       `json:"file"`
}

// TapeEntry is an entry in the list of what a tape has, in JSON.
type TapeEntry struct {
	FolderEntry
	Version  *int64    `json:"version"`
	Location *Location `json:"location"`
}

// Item is an item in JSON, also in the list of items to choose.
type Item struct {
	ID           int64                `json:"id"`
	Collection   string               `json:"collection"`
	Path         string               `json:"path"`
	Status       catalog.FolderStatus `json:"status"`
	Files        int64                `json:"files"`
	SizeBytes    int64                `json:"size_bytes"`
	WaitingFiles int64                `json:"waiting_files"`
	WaitingBytes int64                `json:"waiting_bytes"`
	LaterFiles   int64                `json:"later_files"`
	LaterBytes   int64                `json:"later_bytes"`
	GoneFiles    int64                `json:"gone_files"`
	// Choice is null if tapes have everything, so that there is nothing to choose.
	Choice    *string     `json:"choice"`
	ChangedAt time.Time   `json:"changed_at"`
	Volume    *int        `json:"volume"`
	OnTapes   []TapeShare `json:"on_tapes"`
}

// orNull returns nil for 0, which no id and no number of a volume is.
func orNull[T int | int64](n T) *T {
	if n == 0 {
		return nil
	}
	return &n
}

func hash(h *catalog.SHA256) string {
	if h == nil {
		return ""
	}
	return h.String()
}

func toFile(f collection.File) File {
	return File{
		ID: f.ID, Collection: f.Collection, ItemID: orNull(f.File.Item), Path: f.Path, SizeBytes: f.Size, ModifiedAt: f.ModTime.UTC(), SHA256: hash(f.SHA256),
		NASStatus: f.NAS, MovedTo: f.MovedTo, TapeStatus: f.TapeStatus, Meta: toFileDetails(f.Version, f.Photo),
		Versions: each(f.Versions, func(v collection.FileVersion) FileVersion {
			return FileVersion{
				N: v.N, WrittenAt: utc(v.WrittenAt), Job: orNull(v.Job), SHA256: hash(v.SHA256), SizeBytes: v.Size, ModifiedAt: v.ModTime.UTC(),
				Locations: each(v.Locations, toLocation),
			}
		}),
	}
}

func toLocation(l collection.Location) Location {
	result := Location{
		Tape: l.Tape.ID, CopyNumber: l.Tape.Copy, Condition: l.Tape.Condition, Counts: l.Readable, Offset: l.Offset, Partition: l.Partition,
		StartBlock: l.Block, PartOffset: l.PartOffset, SizeBytes: l.Size, WrittenAt: l.WrittenAt.UTC(), VerifiedAt: utc(l.VerifiedAt),
	}
	if l.Pack != 0 {
		result.Pack = strconv.FormatInt(l.Pack, 10)
	}
	return result
}

func toTapeShare(t collection.OnTapes) TapeShare {
	return TapeShare{Tape: t.Tape.ID, CopyNumber: t.Tape.Copy, Condition: t.Tape.Condition, Files: t.Files, SizeBytes: t.Bytes}
}

func toFolderEntry(e collection.Entry) (result FolderEntry) {
	if e.File != nil {
		f := toFile(*e.File)
		result.File = &f
	}
	if f := e.Folder; f != nil {
		result.Folder = &FolderNode{
			Name: f.Name, Path: f.Path, ItemID: orNull(f.Item), HasFolders: f.HasFolders, Status: f.Status(), Files: f.Files, SizeBytes: f.Bytes,
			WaitingFiles: f.WaitingFiles, WaitingBytes: f.WaitingBytes, LaterFiles: f.LaterFiles, LaterBytes: f.LaterBytes, GoneFiles: f.Gone, MovedFiles: f.Moved, OnTapes: each(f.Tapes, toTapeShare),
		}
	}
	return result
}

func toTapeEntry(e collection.OnTapeEntry) TapeEntry {
	result := TapeEntry{FolderEntry: toFolderEntry(e.Entry), Version: orNull(e.Version)}
	if e.Location != nil {
		l := toLocation(*e.Location)
		result.Location = &l
	}
	return result
}

func toItem(i collection.Item) Item {
	result := Item{
		ID: i.ID, Collection: i.Collection, Path: i.Path, Status: i.Status(), Files: i.Files, SizeBytes: i.Bytes,
		WaitingFiles: i.WaitingFiles, WaitingBytes: i.WaitingBytes, LaterFiles: i.LaterFiles, LaterBytes: i.LaterBytes, GoneFiles: i.Gone,
		ChangedAt: i.ChangedAt.UTC(), Volume: orNull(i.Volume), OnTapes: each(i.Tapes, toTapeShare),
	}
	if i.Open() {
		result.Choice = new(collection.ItemsNow)
		if i.Later {
			result.Choice = new(collection.ItemsLater)
		}
	}
	return result
}

func (a *API) collectionTree(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	filter := collection.FolderFilter{Folder: r.URL.Query().Get("path"), OnlyFolders: true}
	folders, err := a.app.Files(r.Context(), r.PathValue("id"), filter, page)
	if err != nil {
		return nil, err
	}
	return okPage(folders, func(e collection.Entry) *FolderNode { return toFolderEntry(e).Folder })
}

func (a *API) listFiles(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	filter := collection.FolderFilter{Folder: query.Get("path"), Status: catalog.Filter(query.Get("status"))}
	files, err := a.app.Files(r.Context(), r.PathValue("id"), filter, page)
	if err != nil {
		return nil, err
	}
	return okPage(files, toFolderEntry)
}

func (a *API) listTapeFiles(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	order := query.Get("order")
	if order != "" && order != "folder" && order != "written" {
		return nil, fault.Invalid("order", "must be folder or written.")
	}
	files, err := a.app.TapeFiles(r.Context(), r.PathValue("id"), query.Get("path"), order == "written", page)
	if err != nil {
		return nil, err
	}
	return okPage(files, toTapeEntry)
}

func (a *API) getFile(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	f, err := a.app.File(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(toFile(f))
}

func (a *API) getItem(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	i, err := a.app.Item(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return ok(toItem(i))
}

func (a *API) search(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	gone, err := readBool(r, "include_deleted")
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	files, err := a.app.Search(r.Context(), collection.Search{Text: query.Get("q"), Collection: query.Get("collection"), Gone: gone}, page)
	if err != nil {
		return nil, err
	}
	return okPage(files, toFile)
}
