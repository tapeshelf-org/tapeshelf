package routes

import (
	"net/url"
	"strconv"
)

// The pages about collections.

func Collections() string { return "/collections" }

// collection is what the URLs of everything about one collection begin with.
func collection(id string) string { return Collections() + "/" + url.PathEscape(id) }

// Collection is what changes or deletes a collection. Its page is CollectionSettings.
func Collection(id string) string { return collection(id) }

// CollectionStop ends the archiving of a collection.
func CollectionStop(id string) string { return collection(id) + "/stop" }

func CollectionNew() string { return "/collections/new" }

// CollectionNewWith is CollectionNew with a folder that is already chosen.
func CollectionNewWith(folder string) string {
	return CollectionNew() + "?" + url.Values{"folder": {folder}}.Encode()
}

// CollectionPreview says what the form for a new collection would do.
func CollectionPreview() string { return "/collections/preview" }

// CollectionPreviewOf says the same of a form with other settings for a collection.
func CollectionPreviewOf(id string) string {
	return CollectionPreview() + "?" + url.Values{"collection": {id}}.Encode()
}

func CollectionSettings(id string) string { return collection(id) + "/settings" }

// CollectionItems is the page on which the user chooses what goes on tape.
func CollectionItems(id string) string { return collection(id) + "/items" }

func CollectionFolders(id string) string { return collection(id) + "/folders" }

// CollectionFolder is one of the folders, by its number.
func CollectionFolder(id string, folder int64) string {
	return CollectionFolders(id) + "/" + strconv.FormatInt(folder, 10)
}

// CollectionArchive writes what waits now, whatever the settings say about when.
func CollectionArchive(id string) string { return collection(id) + "/archive" }

// Exclusions are the folders that are left out on purpose.
func Exclusions() string { return "/storage/exclusions" }

// Changes is the page What changed.
func Changes() string { return "/changes" }

// ChangesView is what the page What changed lists. An empty field leaves nothing out.
type ChangesView struct {
	Change     string // a catalog.ChangeKind
	Collection string
	Path       string // a folder
	Cursor     string // where the list goes on
}

// ChangesWith is the page What changed with a part of the files.
func ChangesWith(v ChangesView) string {
	q := url.Values{}
	for name, value := range map[string]string{"change": v.Change, "collection": v.Collection, "path": v.Path, "cursor": v.Cursor} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if len(q) == 0 {
		return Changes()
	}
	return Changes() + "?" + q.Encode()
}
