package photos

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// What the grid loads. The names are those of "Photos and previews" in docs/api.md, so
// that the grid can also read the answers of the API. A File there has more fields.

type bucket struct {
	Month     string           `json:"month"`
	Tape      string           `json:"tape"`
	Files     int64            `json:"files"`
	SizeBytes int64            `json:"size_bytes"`
	Previews  app.PreviewState `json:"previews"`
}

type page struct {
	Items      []photo `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

type photo struct {
	File    file    `json:"file"`
	Preview preview `json:"preview"`
}

type file struct {
	ID         int64              `json:"id"`
	Path       string             `json:"path"`
	SizeBytes  int64              `json:"size_bytes"`
	ModifiedAt time.Time          `json:"modified_at"`
	NASStatus  catalog.NASStatus  `json:"nas_status"`
	TapeStatus catalog.TapeStatus `json:"tape_status"`
	Meta       meta               `json:"meta"`
}

type meta struct {
	TakenAt         *time.Time `json:"taken_at"`
	DurationSeconds int64      `json:"duration_seconds"`
}

type preview struct {
	FileID    int64            `json:"file_id"`
	Pixels    int              `json:"px"`
	URL       string           `json:"url"` // "" if it is not here
	Available app.PreviewState `json:"available"`
}

func newBuckets(months []app.PhotoMonth) []bucket {
	all := make([]bucket, 0, len(months)) // an empty list, and not null
	for _, m := range months {
		all = append(all, bucket{m.Month, m.Tape, m.Files, m.Bytes, m.Previews})
	}
	return all
}

func newFiles(photos paging.Page[app.Photo]) page {
	p := page{Items: make([]photo, 0, len(photos.Items))}
	if photos.Next != "" {
		p.NextCursor = &photos.Next
	}
	for _, one := range photos.Items {
		next := photo{
			File: file{
				ID: one.ID, Path: one.Path, SizeBytes: one.Size, ModifiedAt: one.ModTime.UTC(), NASStatus: one.NAS, TapeStatus: one.TapeStatus,
				Meta: meta{TakenAt: one.TakenAt, DurationSeconds: int64(one.Duration / time.Second)},
			},
			Preview: preview{FileID: one.ID, Pixels: one.Pixels, Available: one.Preview},
		}
		if one.Preview == app.PreviewLocal {
			next.Preview.URL = routes.Preview(one.ID, one.Pixels)
		}
		p.Items = append(p.Items, next)
	}
	return p
}
