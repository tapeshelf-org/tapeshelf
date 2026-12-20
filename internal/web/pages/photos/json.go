package photos

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// What the grid loads. The names are those of "Photos and previews" in docs/api.md, so
// that the grid can also read the answers of the API, which have more fields.

type list[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

type bucket struct {
	Month     string           `json:"month"`
	Tape      string           `json:"tape"`
	Files     int64            `json:"files"`
	SizeBytes int64            `json:"size_bytes"`
	Version   int64            `json:"version"`
	Previews  app.PreviewState `json:"previews"`
	// PreviewsTape is the one to load from.
	PreviewsTape string `json:"previews_tape"`
}

type photo struct {
	File    file    `json:"file"`
	Day     string  `json:"day"`
	Preview picture `json:"preview"`
}

type file struct {
	ID         int64              `json:"id"`
	Path       string             `json:"path"`
	SizeBytes  int64              `json:"size_bytes"`
	ModifiedAt time.Time          `json:"modified_at"`
	NASStatus  catalog.NASStatus  `json:"nas_status"`
	TapeStatus catalog.TapeStatus `json:"tape_status"`
	Meta       *meta              `json:"meta"`
}

type meta struct {
	DurationSeconds int64 `json:"duration_seconds"`
}

type picture struct {
	FileID    int64            `json:"file_id"`
	Pixels    int              `json:"px"`
	URL       string           `json:"url"` // "" if it is not here
	Available app.PreviewState `json:"available"`
}

// listOf converts a page. Its items are never null.
func listOf[T, U any](page paging.Page[T], convert func(T) U) list[U] {
	result := list[U]{Items: make([]U, 0, len(page.Items))}
	if page.Next != "" {
		result.NextCursor = &page.Next
	}
	for _, one := range page.Items {
		result.Items = append(result.Items, convert(one))
	}
	return result
}

func newBucket(m app.PhotoMonth) bucket {
	return bucket{m.Month, m.Tape, m.Files, m.Bytes, m.Version, m.Previews, m.PreviewsTape}
}

func newPhoto(p app.Photo) photo {
	result := photo{
		Day: p.Day,
		File: file{
			ID: p.ID, Path: p.Path, SizeBytes: p.Size, ModifiedAt: p.ModTime.UTC(), NASStatus: p.NAS, TapeStatus: p.TapeStatus,
		},
		Preview: picture{FileID: p.ID, Pixels: p.Pixels, Available: p.Preview},
	}
	if p.File.Photo != nil {
		result.File.Meta = &meta{DurationSeconds: p.File.Photo.Seconds()}
	}
	if p.Preview == app.PreviewLocal {
		result.Preview.URL = routes.Preview(p.ID, p.Pixels, p.Tag)
	}
	return result
}
