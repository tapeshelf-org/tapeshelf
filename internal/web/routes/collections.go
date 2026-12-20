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

// ItemsView is what CollectionItems shows: a folder, a catalog.Show and a part of the names.
// Changes is a choice that was not saved, as the page itself writes it.
type ItemsView struct{ Folder, Show, Names, Changes string }

// CollectionItemsWith is CollectionItems with one folder open.
func CollectionItemsWith(id string, v ItemsView) string {
	query := url.Values{}
	for name, value := range map[string]string{"path": v.Folder, "show": v.Show, "q": v.Names, "changes": v.Changes} {
		if value != "" {
			query.Set(name, value)
		}
	}
	if len(query) == 0 {
		return CollectionItems(id)
	}
	return CollectionItems(id) + "?" + query.Encode()
}

// CollectionChoice saves what goes on tape.
func CollectionChoice(id string) string { return collection(id) + "/choice" }

func CollectionFolders(id string) string { return collection(id) + "/folders" }

// CollectionFolder is one of the folders, by its number.
func CollectionFolder(id string, folder int64) string {
	return CollectionFolders(id) + "/" + strconv.FormatInt(folder, 10)
}

// CollectionSummary is the page with the summary of a collection.
func CollectionSummary(id string) string { return collection(id) + "/summary" }

// CollectionSummaryOfTape is that page with only what one tape of the collection has.
func CollectionSummaryOfTape(id, tape string) string {
	return with(CollectionSummary(id), "tape", tape)
}

// CollectionSummaryEntryOpen is that page with the panel of an entry, also of a tape if it is not
// "". path is that of the entry in the summary.
func CollectionSummaryEntryOpen(id, tape, path string) string {
	return with(CollectionSummary(id), "tape", tape, "entry", path)
}

// CollectionSummaryFound is that page with the words of a search in its frame, and what is
// selected for a restore. path is that of an entry that is open, or "". Text, Tape and the fields
// for a selection of v count.
func CollectionSummaryFound(id, path string, v RestoreView) string {
	page := restoreWith(CollectionSummary(id), RestoreView{Text: v.Text, Tape: v.Tape, Files: v.Files, Items: v.Items, Folders: v.Folders, Photos: v.Photos, Picked: v.Picked})
	if path != "" {
		page = add(page, "entry", path)
	}
	return page
}

// CollectionSummaryView is the page in the frame there. key is that of an app.SummaryView.
func CollectionSummaryView(id, key string) string {
	return CollectionSummary(id) + "/view/" + url.PathEscape(key) + "/index.html"
}

// CollectionSummaryEntry is the panel of an entry that was chosen in the frame.
func CollectionSummaryEntry(id string) string { return CollectionSummary(id) + "/entry" }

// SummaryPicture is the picture of an entry. hash is that of what the exporter has sent, in
// hexadecimal digits, and tag is another one for another picture, so that a browser can keep each
// address for ever.
func SummaryPicture(id, hash, tag string) string {
	return with(CollectionSummary(id)+"/pictures/"+url.PathEscape(hash), "v", tag)
}

// CollectionSummaryUpdate asks the exporter of a collection now.
func CollectionSummaryUpdate(id string) string { return collection(id) + "/summary/update" }

// CollectionSummaryTest asks the exporter at an address who it is.
func CollectionSummaryTest(id string) string { return collection(id) + "/summary/test" }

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
