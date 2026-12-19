package routes

import "net/url"

// The pages about collections.

func Collections() string { return "/collections" }

// collection is what the URLs of everything about one collection begin with.
func collection(id string) string { return Collections() + "/" + url.PathEscape(id) }

func CollectionNew() string { return "/collections/new" }

// CollectionNewWith is CollectionNew with a folder that is already chosen.
func CollectionNewWith(folder string) string {
	return CollectionNew() + "?" + url.Values{"folder": {folder}}.Encode()
}

// CollectionPreview says what the form for a new collection would do.
func CollectionPreview() string { return "/collections/preview" }

func CollectionSettings(id string) string { return collection(id) + "/settings" }

// CollectionItems is the page on which the user chooses what goes on tape.
func CollectionItems(id string) string { return collection(id) + "/items" }

func CollectionFolders(id string) string { return collection(id) + "/folders" }

// CollectionArchive writes what waits now, whatever the settings say about when.
func CollectionArchive(id string) string { return collection(id) + "/archive" }

// Exclusions are the folders that are left out on purpose.
func Exclusions() string { return "/storage/exclusions" }

func Changes() string { return "/changes" }
