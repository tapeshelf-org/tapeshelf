package routes

import (
	"net/url"
	"strconv"
)

// The photos of a collection.

func Photos(id string) string { return collection(id) + "/photos" }

// PhotosMonths and PhotosFiles are what the grid loads, in JSON. They are like
// /collections/{id}/photos/months and /collections/{id}/photos in the API.
func PhotosMonths(id string) string { return Photos(id) + "/months" }

func PhotosFiles(id string) string { return Photos(id) + "/files" }

// Preview is the picture of a file, with a length of its longer side. tag is another one
// for another picture, so that a browser can keep each address for ever.
func Preview(file int64, pixels int, tag string) string {
	return "/previews/" + strconv.FormatInt(file, 10) + "?" + url.Values{"px": {strconv.Itoa(pixels)}, "v": {tag}}.Encode()
}

// CollectionPreviews is deleted to delete the previews in tapeshelf.
func CollectionPreviews(id string) string { return collection(id) + "/previews" }

// CollectionPreviewsLoad reads previews back from a tape.
func CollectionPreviewsLoad(id string) string { return CollectionPreviews(id) + "/load" }

// CollectionPreviewsDelete is the dialog that asks before the previews are deleted.
func CollectionPreviewsDelete(id string) string { return CollectionPreviews(id) + "/delete" }
