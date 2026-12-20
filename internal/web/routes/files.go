package routes

import (
	"net/url"
	"strconv"
	"strings"
)

// The pages about files.

// Files is the first collection.
func Files() string { return "/files" }

func CollectionFiles(id string) string { return collection(id) + "/files" }

// FilesView is what the files of a collection are narrowed to. An empty field leaves
// nothing out.
type FilesView struct {
	Folder string // absolute; "/" for all folders of the collection
	Status string // a catalog.Filter
	Open   string // the name of a folder in Folder whose files are shown in the list
	File   int64  // the one with the details
	Cursor string
}

func CollectionFilesWith(id string, v FilesView) string {
	file := ""
	if v.File != 0 {
		file = strconv.FormatInt(v.File, 10)
	}
	return with(CollectionFiles(id), "folder", v.Folder, "status", v.Status, "open", v.Open, "file", file, "cursor", v.Cursor)
}

// FilesOnTape is the first tape.
func FilesOnTape() string { return "/files/tape" }

func TapeFiles(id string) string { return Tape(id) + "/files" }

// TapeFilesView is a part of what a tape has.
type TapeFilesView struct {
	Folder string // absolute
	Order  string // "written", or "" for folders
	Cursor string
}

func TapeFilesWith(id string, v TapeFilesView) string {
	return with(TapeFiles(id), "folder", v.Folder, "order", v.Order, "cursor", v.Cursor)
}

func Restore() string { return "/restore" }

// MaxSelected is how many entries somebody can select one by one for a restore. They are in
// the address, and a proxy refuses one that is longer than 8 KB.
const MaxSelected = 100

// RestoreView is the page Restore: what it looks for, what is selected and where that goes.
type RestoreView struct {
	Text       string
	Collection string
	Include    string // "nas" without the files that are gone from the NAS
	Path, Tape string // only files in a folder or on a tape
	AsOf       string // the time of a snapshot; what is selected comes back as it was then
	// Only shows a part of that snapshot, with the words of catalog.Only: "deleted" are the files
	// that the next one does not have any more.
	Only  string
	To    string // "" for a folder of its own, and "other" for Other
	Other string
	// Files are like "88213", or "88213:2" for the second version. Folders are like
	// "retro-games:/storage/games/retro/psx", or "retro-games%2Fstorage%0A" with everything after
	// the collection encoded, if the path has something in it that no field of a form can have.
	// With AsOf, "projects-docs.deleted:/storage/docs" has only a part of the snapshot.
	Files, Items, Folders []string
	// Photos are whole months, like "photos:2010-01..2021-12:T003", and Picked has many files in
	// one value. The page Photos makes both; the package files says how they are written.
	Photos []string
	Picked string
	// Versions is the thing among the hits in the summaries whose versions are open; see
	// collection.SummaryThing.
	Versions string
}

func RestoreWith(v RestoreView) string { return restoreWith(Restore(), v) }

// RestorePath selects a file or a folder by its path, as the catalog shows it or below the
// storage folder: "/storage/games/retro/psx" or "games/retro/psx". Any page can lead to it
// without knowing the number of the file. Of a file it is the newest version that a tape has.
// If the catalog does not have the path, the page says so and looks for the last part of it.
func RestorePath(path string) string { return with(Restore(), "select", path) }

// RestorePlan is what a restore of the selection would need: the part of the page that asks
// the drives and the disks. It is the same for the same selection and the same folder.
func RestorePlan(v RestoreView) string {
	return restoreWith(Restore()+"/plan", RestoreView{AsOf: v.AsOf, To: v.To, Other: v.Other, Files: v.Files, Items: v.Items, Folders: v.Folders, Photos: v.Photos, Picked: v.Picked})
}

func restoreWith(page string, v RestoreView) string {
	url := with(page, "q", v.Text, "collection", v.Collection, "include", v.Include, "path", v.Path, "tape", v.Tape, "as_of", v.AsOf, "only", v.Only, "to", v.To, "other", v.Other, "versions", v.Versions, "picked", v.Picked)
	for _, list := range []struct {
		name   string
		values []string
	}{{"file", v.Files}, {"item", v.Items}, {"folder", v.Folders}, {"photos", v.Photos}} {
		for _, value := range list.values {
			url = add(url, list.name, value)
		}
	}
	return url
}

// with adds the pairs of names and values that are not empty, in their order.
func with(path string, pairs ...string) string {
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			path = add(path, pairs[i], pairs[i+1])
		}
	}
	return path
}

func add(path, name, value string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + name + "=" + url.QueryEscape(value)
}
