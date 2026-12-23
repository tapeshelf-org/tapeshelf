package web

import "github.com/tapeshelf-org/tapeshelf/internal/web/routes"

var photosBuilders = map[string]builder{
	"Photos":       {"GET", routes.Photos("a b/c"), "GET /collections/{id}/photos"},
	"PhotosMonths": {"GET", routes.PhotosMonths("a b/c"), "GET /collections/{id}/photos/months"},
	"PhotosFiles":  {"GET", routes.PhotosFiles("a b/c"), "GET /collections/{id}/photos/files"},
	"Preview":      {"GET", routes.Preview(7, 160, "a b"), "GET /previews/{id}"},

	"CollectionPreviews":       {"DELETE", routes.CollectionPreviews("a b/c"), "DELETE /collections/{id}/previews"},
	"CollectionPreviewsDelete": {"GET", routes.CollectionPreviewsDelete("a b/c"), "GET /collections/{id}/previews/delete"},
	"CollectionPreviewsLoad":   {"POST", routes.CollectionPreviewsLoad("a b/c"), "POST /collections/{id}/previews/load"},
}
