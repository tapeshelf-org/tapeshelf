package api

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// PhotoDetails is what a photo or a video says about itself, in JSON. It is a part of
// FileDetails.
type PhotoDetails struct {
	// TakenAt has no time zone, because it is what a clock showed there. It is null if the
	// file does not say it.
	TakenAt          *string `json:"taken_at"`
	UTCOffsetMinutes *int    `json:"utc_offset_minutes"`
	Camera           string  `json:"camera"`
	DurationSeconds  int64   `json:"duration_seconds"`
	// GPS is null if the collection does not allow positions, or there is none.
	GPS *GPS `json:"gps"`
}

// GPS is a place on the earth in JSON.
type GPS struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// MonthBucket are the photos of a month that are on the same tape, in JSON.
type MonthBucket struct {
	Month     string           `json:"month"`
	Tape      string           `json:"tape"`
	Files     int64            `json:"files"`
	SizeBytes int64            `json:"size_bytes"`
	GoneFiles int64            `json:"gone_files"`
	Version   int64            `json:"version"`
	Previews  app.PreviewState `json:"previews"`
	// PreviewsTape is the one to load from.
	PreviewsTape string `json:"previews_tape"`
}

// Photo is a photo or a video in JSON.
type Photo struct {
	File    File    `json:"file"`
	Day     string  `json:"day"`
	Preview Preview `json:"preview"`
}

// Preview says where the preview of a file is, in JSON.
type Preview struct {
	FileID    int64            `json:"file_id"`
	Px        int              `json:"px"`
	URL       string           `json:"url"`
	Available app.PreviewState `json:"available"`
}

func toPhotoDetails(d *catalog.PhotoDetails) PhotoDetails {
	if d == nil {
		return PhotoDetails{}
	}
	m := PhotoDetails{Camera: d.Camera, DurationSeconds: d.Seconds()}
	if d.TakenFrom != catalog.TakenFromFile {
		m.TakenAt = new(d.Taken.Format("2006-01-02T15:04:05"))
	}
	if d.UTCOffset != nil {
		m.UTCOffsetMinutes = new(int(*d.UTCOffset / time.Minute))
	}
	if p := d.Position; p != nil {
		m.GPS = &GPS{p.Latitude, p.Longitude}
	}
	return m
}

func toPhoto(p app.Photo) Photo {
	result := Photo{File: toFile(p.File), Day: p.Day, Preview: Preview{FileID: p.ID, Px: p.Pixels, Available: p.Preview}}
	if p.Preview == app.PreviewLocal {
		query := url.Values{"px": {strconv.Itoa(p.Pixels)}, "v": {p.Tag}}
		result.Preview.URL = "/api/v1/previews/" + strconv.FormatInt(p.ID, 10) + "?" + query.Encode()
	}
	return result
}

func readPhotoFilter(r *http.Request) app.PhotoFilter {
	query := r.URL.Query()
	return app.PhotoFilter{Month: query.Get("month"), Tape: query.Get("tape"), Text: query.Get("q")}
}

func (a *API) listPhotoMonths(r *http.Request) (*response, error) {
	filter := readPhotoFilter(r)
	filter.Month = ""
	months, err := a.app.PhotoMonths(r.Context(), r.PathValue("id"), filter, r.URL.Query().Get("cursor"))
	if err != nil {
		return nil, err
	}
	return okPage(months, func(m app.PhotoMonth) MonthBucket {
		return MonthBucket{m.Month, m.Tape, m.Files, m.Bytes, m.Gone, m.Version, m.Previews, m.PreviewsTape}
	})
}

func (a *API) listPhotos(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	photos, err := a.app.Photos(r.Context(), r.PathValue("id"), readPhotoFilter(r), page)
	if err != nil {
		return nil, err
	}
	return okPage(photos, toPhoto)
}

func (a *API) getPreview(r *http.Request) (*response, error) {
	id, err := readID(r, "file_id")
	if err != nil {
		return nil, err
	}
	query, pixels := r.URL.Query(), 0
	if query.Has("px") {
		if pixels, err = strconv.Atoi(query.Get("px")); err != nil || pixels == 0 {
			return nil, fault.Invalid("px", "must be 96, 160, 256 or 400.")
		}
	}
	picture, err := a.app.Preview(r.Context(), id, pixels)
	if err != nil {
		return nil, err
	}
	return asPicture(r, picture)
}

// asPicture answers with a picture, or says that the client has it already.
func asPicture(r *http.Request, picture app.PreviewImage) (*response, error) {
	res := &response{Status: http.StatusOK, ContentType: "image/jpeg", Body: picture.Content}
	if picture.Unchanged(r.Header.Values("If-None-Match")) {
		res = &response{Status: http.StatusNotModified}
	}
	res.Header = map[string]string{"ETag": picture.ETag(), "X-Content-Type-Options": "nosniff", "Cache-Control": picture.CacheControl(r.URL.Query().Get("v"))}
	return res, nil
}

func (a *API) loadPreviews(r *http.Request) (*response, error) {
	var body struct {
		Tape string `json:"tape"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return acceptedJob(a.app.LoadPreviews(r.Context(), r.PathValue("id"), body.Tape))
}

func (a *API) deletePreviews(r *http.Request) (*response, error) {
	if err := a.app.DeletePreviews(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}
