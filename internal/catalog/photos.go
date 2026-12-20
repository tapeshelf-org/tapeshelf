package catalog

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// TakenFrom says where the date of a photo comes from. The catalog stores the number.
type TakenFrom int64

const (
	// TakenFromPhoto is the date that the camera wrote.
	TakenFromPhoto TakenFrom = iota
	// TakenFromVideo is the date of a video, which has UTC and so can be one day off.
	TakenFromVideo
	// TakenFromFile is the modification time, because the file says nothing.
	TakenFromFile
)

// PhotoDetails are what a photo or a video says about itself. The catalog has them only
// for collections of the kind Photos.
type PhotoDetails struct {
	Version int // of the program that read them; see preview.Version
	// Taken has the time that a clock on the wall showed there, in UTC. Do not convert it
	// to another time zone: it decides the month in which the photo is shown.
	Taken     time.Time
	TakenFrom TakenFrom
	// UTCOffset is what that clock was ahead of UTC, if the file says it.
	UTCOffset *time.Duration
	Camera    string        // "" if it is not known
	Duration  time.Duration // only of videos
	// WithGPS means that the position was looked for. Position is nil if there is none.
	WithGPS  bool
	Position *Position
}

// Seconds is the length of a video in whole seconds, and 0 for a photo. No video has 0.
func (d PhotoDetails) Seconds() int64 {
	if d.Duration <= 0 {
		return 0
	}
	return max(1, int64(d.Duration.Round(time.Second)/time.Second))
}

// Position is a place on the earth, in degrees.
type Position struct{ Latitude, Longitude float64 }

// PhotoContent is a content, and what is known about the photo in it.
type PhotoContent struct {
	SHA256 SHA256
	// Version is 0 if nobody has read the details.
	Version int
	WithGPS bool
}

// PhotoContents returns some contents by ID.
func (c *Catalog) PhotoContents(ctx context.Context, ids []int64) (map[int64]PhotoContent, error) {
	rows, err := c.store.Read().ListPhotoContents(ctx, ids)
	if err != nil {
		return nil, err
	}
	contents := make(map[int64]PhotoContent, len(rows))
	for _, r := range rows {
		contents[r.ID] = PhotoContent{SHA256: SHA256(r.Sha256), Version: int(r.Version), WithGPS: r.WithGps != 0}
	}
	return contents, nil
}

// PhotoDetails returns the details of some contents, as far as they are known.
func (c *Catalog) PhotoDetails(ctx context.Context, contents []int64) (map[int64]PhotoDetails, error) {
	return photoDetails(ctx, c.store.Read(), contents)
}

func photoDetails(ctx context.Context, q *gen.Queries, contents []int64) (map[int64]PhotoDetails, error) {
	if len(contents) == 0 {
		return nil, nil
	}
	rows, err := q.ListPhotoDetails(ctx, contents)
	if err != nil {
		return nil, err
	}
	details := make(map[int64]PhotoDetails, len(rows))
	for _, r := range rows {
		details[r.ContentID] = detailsOf(r)
	}
	return details, nil
}

// PhotoDetailsByHash returns the details of some contents of a collection, as far as they
// are known.
func (c *Catalog) PhotoDetailsByHash(ctx context.Context, collection int64, hashes []SHA256) (map[SHA256]PhotoDetails, error) {
	blobs := make([][]byte, len(hashes))
	for i := range hashes {
		blobs[i] = hashes[i][:]
	}
	rows, err := c.store.Read().ListPhotoDetailsByHash(ctx, gen.ListPhotoDetailsByHashParams{Collection: collection, Hashes: blobs})
	if err != nil {
		return nil, err
	}
	details := make(map[SHA256]PhotoDetails, len(rows))
	for _, r := range rows {
		details[SHA256(r.Sha256)] = detailsOf(r.PhotoDetail)
	}
	return details, nil
}

func detailsOf(r gen.PhotoDetail) PhotoDetails {
	d := PhotoDetails{
		Version: int(r.Version), Taken: time.Unix(r.Taken, 0).UTC(), TakenFrom: TakenFrom(r.TakenFrom),
		Camera: r.Camera, WithGPS: r.WithGps != 0,
	}
	if r.UtcOffset != nil {
		offset := time.Duration(*r.UtcOffset) * time.Minute
		d.UTCOffset = &offset
	}
	if r.DurationMs != nil {
		d.Duration = time.Duration(*r.DurationMs) * time.Millisecond
	}
	if r.Latitude != nil && r.Longitude != nil {
		d.Position = &Position{*r.Latitude, *r.Longitude}
	}
	return d
}

// SetPhotoDetails stores the details of a content of a collection. It does nothing if
// the content is gone meanwhile. The caller checks that the collection wants them.
func (t Tx) SetPhotoDetails(collection, content int64, d PhotoDetails) error {
	p := gen.SetPhotoDetailsParams{
		Collection: collection, Content: content, Version: int64(d.Version),
		Taken: d.Taken.Unix(), TakenFrom: int64(d.TakenFrom), Camera: d.Camera, WithGps: number(d.WithGPS),
	}
	if d.UTCOffset != nil {
		minutes := int64(d.UTCOffset.Minutes())
		p.UtcOffset = &minutes
	}
	if d.Duration > 0 {
		ms := d.Duration.Milliseconds()
		p.DurationMs = &ms
	}
	if d.WithGPS && d.Position != nil {
		p.Latitude, p.Longitude = &d.Position.Latitude, &d.Position.Longitude
	}
	return t.q.SetPhotoDetails(t.ctx, p)
}

// ForgetPositions deletes where the photos of a collection were taken.
func (t Tx) ForgetPositions(collection int64) error {
	return t.q.DeletePhotoPositions(t.ctx, collection)
}

// ForgetPhotoDetails deletes all details of a collection.
func (t Tx) ForgetPhotoDetails(collection int64) error {
	return t.q.DeletePhotoDetails(t.ctx, collection)
}

// Owner is a content in a collection.
type Owner struct {
	SHA256     SHA256
	Collection int64
}

// Owners returns in which collections the catalog has some contents.
func (c *Catalog) Owners(ctx context.Context, hashes []SHA256) (map[Owner]bool, error) {
	blobs := make([][]byte, len(hashes))
	for i := range hashes {
		blobs[i] = hashes[i][:]
	}
	rows, err := c.store.Read().ListContentOwners(ctx, blobs)
	if err != nil {
		return nil, err
	}
	owners := make(map[Owner]bool, len(rows))
	for _, r := range rows {
		owners[Owner{SHA256(r.Sha256), r.CollectionID}] = true
	}
	return owners, nil
}
