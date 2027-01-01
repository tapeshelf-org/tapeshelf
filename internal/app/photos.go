package app

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/preview/loading"
)

// What the page Photos shows about a collection of the kind Photos.

// PhotoFilter narrows the photos of a collection.
type PhotoFilter = collection.PhotoFilter

// NoTape stands for the photos that no tape has yet.
const NoTape = collection.NoTape

// PreviewState says where the preview of a photo is.
type PreviewState = preview.Place

const (
	PreviewLocal  = preview.Local
	PreviewOnTape = preview.OnTape
	PreviewNone   = preview.None
)

// PhotoMonth has the photos of one month that are on the same tape. They are counted
// once, also if the NAS does not have them any more or if there are copies of the tape.
type PhotoMonth struct {
	Month string // such as "2019-12", in which they were taken
	Tape  string // that of the first copy that counts; "" if no tape has them
	Files int64
	Bytes int64
	Gone  int64 // of Files, those that the NAS does not have any more
	// Version is another one after each change of these photos.
	Version  int64
	Previews PreviewState // local if some of them have one here
	// PreviewsTape is the tape from which somebody can load those that are missing here. It is
	// "" if nothing is missing that a tape can have.
	PreviewsTape string
}

// Photo is a photo or a video. Its File.Photo has the details of the version that is
// shown.
type Photo struct {
	collection.File
	// Day is when it was taken, on a clock there, or else the time of the file, such as
	// "2019-12-31". Its month is that of the list.
	Day     string
	Preview PreviewState
	Pixels  int // the longer side of the previews of the collection
	// Tag is another one for another picture, and "" if there is none here.
	Tag string
}

// PreviewImage is a picture, always a JPEG.
type PreviewImage struct {
	Tag     string
	Content []byte
}

// ETag is the tag as a header of HTTP.
func (p PreviewImage) ETag() string { return `"` + p.Tag + `"` }

// CacheControl says how long a browser may keep the picture without asking again: for
// ever if the address has the tag, because another picture then has another address.
func (p PreviewImage) CacheControl(tag string) string {
	if tag == p.Tag {
		return "private, max-age=31536000, immutable"
	}
	return "private, no-cache"
}

// Unchanged says whether the client already has the picture. have are the values of the
// header If-None-Match.
func (p PreviewImage) Unchanged(have []string) bool {
	for _, line := range have {
		for one := range strings.SplitSeq(line, ",") {
			if one = strings.TrimPrefix(strings.TrimSpace(one), "W/"); one == "*" || one == p.ETag() {
				return true
			}
		}
	}
	return false
}

// PhotoMonths returns how many photos a collection has in each month, the newest first.
// Only with a text can there be another page, with more photos of the same months. Then
// the sums are those of all pages together.
func (a *App) PhotoMonths(ctx context.Context, id string, filter PhotoFilter, cursor string) (page paging.Page[PhotoMonth], err error) {
	list, err := a.collections.PhotoMonths(ctx, id, filter, cursor)
	if err != nil || len(list.Items) == 0 {
		return paging.Page[PhotoMonth]{Next: list.Next}, err
	}
	var some []catalog.SHA256
	for _, m := range list.Items {
		some = append(some, m.Some...)
	}
	known, err := a.previewsOf(ctx, list.Items[0].Collection, some)
	if err != nil {
		return page, err
	}
	from, err := a.previewSources(ctx)
	page.Next = list.Next
	for _, m := range list.Items {
		one := PhotoMonth{Month: m.Month.String(), Tape: m.Tape, Files: m.Files, Bytes: m.Bytes, Gone: m.Gone, Version: m.Version, Previews: PreviewNone}
		for _, hash := range m.Some {
			if place := known[hash].Place; place == PreviewLocal || place == PreviewOnTape && one.Previews == PreviewNone {
				one.Previews = place
			}
		}
		one.PreviewsTape = from.of(one, m.Some, known)
		page.Items = append(page.Items, one)
	}
	return page, err
}

// previewSources knows from which tape previews can be loaded.
type previewSources struct {
	tapes []library.Tape // that have something and that nobody has lost, the best one first
	known map[string]bool
}

// previewSources prefers a tape that nobody doubts, then one that is in a drive, then one at
// home, as a restore does.
func (a *App) previewSources(ctx context.Context) (s previewSources, err error) {
	if a.previews == nil {
		return s, nil
	}
	if s.known, err = a.previews.Volumes(ctx); err != nil {
		return s, err
	}
	if s.tapes, err = a.library.Tapes(ctx); err != nil {
		return s, err
	}
	places, err := a.library.Places(ctx)
	if err != nil {
		return s, err
	}
	home := ""
	if i := slices.IndexFunc(places, func(p library.Place) bool { return p.HasDrive }); i >= 0 {
		home = places[i].ID
	}
	inside := map[string]bool{}
	if a.drives != nil {
		for _, d := range a.drives.List() {
			if d.Loaded != nil && d.Loaded.Cartridge.Volume.UUID != "" {
				inside[d.Loaded.Cartridge.Volume.UUID] = true
			}
		}
	}
	s.tapes = slices.DeleteFunc(s.tapes, func(t library.Tape) bool {
		return t.Condition != library.OK && (t.Condition != library.Damaged || t.NoEndAt == nil) || t.UUID == "" || t.WrittenAt == nil
	})
	nearer, rank := collection.Nearer(home), func(t library.Tape) int {
		switch {
		case t.NoEndAt != nil:
			return 3 // it does not count, but its previews can be loaded
		case t.Suspect:
			return 2
		case inside[t.UUID]:
			return 0
		}
		return 1
	}
	slices.SortFunc(s.tapes, func(a, b library.Tape) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), nearer(a, b)) })
	return s, nil
}

// of returns the tape for a month. some are contents of the month, which stand for all.
func (s previewSources) of(m PhotoMonth, some []catalog.SHA256, known map[catalog.SHA256]preview.Known) string {
	if m.Previews == PreviewOnTape {
		best, most := "", 0
		for _, t := range s.tapes {
			has := 0
			for _, content := range some {
				if slices.Contains(known[content].Volumes, t.UUID) {
					has++
				}
			}
			if has > most {
				best, most = t.ID, has
			}
		}
		return best
	}
	// After the database with the previews was lost, nobody knows any more what is on the tapes.
	// The previews of what is on the NAS are made again, and the others only a tape can have.
	i := slices.IndexFunc(s.tapes, func(t library.Tape) bool { return t.ID == m.Tape })
	if m.Gone == 0 || i < 0 {
		return ""
	}
	best := ""
	for _, t := range s.tapes {
		if t.Collection != s.tapes[i].Collection || t.Volume != s.tapes[i].Volume {
			continue
		}
		if t.PartOf != "" && t.ID != m.Tape {
			continue // it need not have all of that tape
		}
		if s.known[t.UUID] {
			return ""
		}
		best = cmp.Or(best, t.ID)
	}
	return best
}

// Photos returns a page of the photos of a collection, from the newest to the oldest. If
// the photos of a month change between two pages of a list with a month, it returns a
// conflict, so that such a list never has a photo twice and misses none.
func (a *App) Photos(ctx context.Context, id string, filter PhotoFilter, request paging.Request) (page paging.Page[Photo], err error) {
	list, err := a.collections.Photos(ctx, id, filter, request)
	if err != nil || len(list.Items) == 0 {
		return paging.Page[Photo]{Next: list.Next}, err
	}
	var shown []catalog.SHA256
	for _, p := range list.Items {
		if p.Shown != nil {
			shown = append(shown, *p.Shown)
		}
	}
	known, err := a.previewsOf(ctx, list.Items[0].File.File.Collection, shown)
	page.Next = list.Next
	for _, p := range list.Items {
		one := Photo{File: p.File, Day: p.Taken.Format(time.DateOnly), Preview: PreviewNone, Pixels: p.Pixels}
		if p.Shown != nil {
			if k, ok := known[*p.Shown]; ok {
				one.Preview, one.Tag = k.Place, k.Tag
			}
		}
		page.Items = append(page.Items, one)
	}
	return page, err
}

// previewsOf returns what there is for some contents of a collection.
func (a *App) previewsOf(ctx context.Context, collection int64, contents []catalog.SHA256) (map[catalog.SHA256]preview.Known, error) {
	if a.previews == nil || len(contents) == 0 {
		return nil, nil
	}
	return a.previews.Known(ctx, collection, contents)
}

// Thumbnail is the preview of a file that is here, for a list of any files.
type Thumbnail struct {
	Pixels int
	Tag    string
}

// Thumbnails returns the previews that are here of some files, by the ids of the files. Only
// files in collections of photos have any.
func (a *App) Thumbnails(ctx context.Context, files []int64) (map[int64]Thumbnail, error) {
	if a.previews == nil || len(files) == 0 {
		return nil, nil
	}
	pictures, err := a.collections.PicturesOf(ctx, files)
	if err != nil || len(pictures) == 0 {
		return nil, err
	}
	contents := map[int64][]catalog.SHA256{} // by the collection
	for _, p := range pictures {
		if p.Photo && p.SHA256 != nil {
			contents[p.Collection] = append(contents[p.Collection], *p.SHA256)
		}
	}
	thumbnails := map[int64]Thumbnail{}
	for of, some := range contents {
		known, err := a.previewsOf(ctx, of, some)
		if err != nil {
			return nil, err
		}
		for file, p := range pictures {
			if p.Collection == of && p.SHA256 != nil && known[*p.SHA256].Place == PreviewLocal {
				k := known[*p.SHA256]
				thumbnails[file] = Thumbnail{k.Pixels, k.Tag}
			}
		}
	}
	return thumbnails, nil
}

// Preview returns the preview of a file. There is one size for each collection, so pixels
// only has to be one of those that exist, or 0.
func (a *App) Preview(ctx context.Context, file int64, pixels int) (PreviewImage, error) {
	if pixels != 0 && !slices.Contains(collection.PreviewSizes, pixels) {
		return PreviewImage{}, fault.Invalid("px", "must be 96, 160, 256 or 400.")
	}
	of, err := a.collections.PictureOf(ctx, file)
	if err != nil {
		return PreviewImage{}, err
	}
	var known preview.Known
	if of.SHA256 != nil && a.previews != nil {
		picture, k, err := a.previews.Picture(ctx, of.Collection, *of.SHA256)
		if err != nil || picture != nil {
			return PreviewImage{Tag: k.Tag, Content: picture}, err
		}
		known = k
	}
	switch {
	case !of.Photo:
		return PreviewImage{}, noPreview("no_photo", "This file is no photo or video, so it has no preview.")
	case known.Failed:
		return PreviewImage{}, noPreview("not_possible", "tapeshelf cannot read this file, so it has no preview.")
	case known.Place == PreviewOnTape:
		return PreviewImage{}, noPreview("on_tape", "The preview of this file is only on a tape.")
	}
	return PreviewImage{}, noPreview("not_made", "There is no preview of this file yet.")
}

// LoadPreviews adds a job that loads the previews of a collection that are missing here
// from one of its tapes.
func (a *App) LoadPreviews(ctx context.Context, id, tape string) (*job.Job, error) {
	if a.previews == nil {
		return nil, noPreviews()
	}
	spec, err := loading.Spec(id, tape)
	if err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, spec)
}

// PreviewsToDelete says what DeletePreviews would do now.
type PreviewsToDelete struct {
	Collection string // its name
	preview.Deletable
	// LoadedBy is the number of a job that loads previews of the collection, or 0. Nothing can
	// be deleted until it has ended.
	LoadedBy int64
}

// PreviewsToDelete counts the previews of a collection that DeletePreviews would delete, and
// those that would stay.
func (a *App) PreviewsToDelete(ctx context.Context, id string) (d PreviewsToDelete, err error) {
	if a.previews == nil {
		return d, noPreviews()
	}
	c, err := a.collections.Get(ctx, id)
	if err != nil {
		return d, err
	}
	if c.Kind != collection.Photos {
		return d, fault.New(fault.NotFound, "%s is not a collection of photos.", c.Name)
	}
	d.Collection = c.Name
	if d.LoadedBy, err = loading.Unfinished(ctx, a.store, c.ID); err != nil {
		return d, err
	}
	row, err := a.previews.Row(ctx, c.ID)
	if err != nil {
		return d, err
	}
	d.Deletable, err = a.previews.Deletable(ctx, row)
	return d, err
}

// DeletePreviews deletes the previews of a collection here, as far as a tape has them. The
// others stay, because nobody could load them back. Nothing else changes, neither in the
// catalog nor on the tapes.
func (a *App) DeletePreviews(ctx context.Context, id string) error {
	if a.previews == nil {
		return noPreviews()
	}
	c, err := a.collections.Get(ctx, id)
	if err != nil {
		return err
	}
	if c.Kind != collection.Photos {
		return fault.New(fault.NotFound, "%s is not a collection of photos.", c.Name)
	}
	if number, err := loading.Unfinished(ctx, a.store, c.ID); err != nil || number != 0 {
		return cmp.Or(err, error(fault.New(fault.Conflict, "Job #%d loads previews of this collection. Cancel it first.", number)))
	}
	row, err := a.previews.Row(ctx, c.ID)
	if err != nil {
		return err
	}
	deleted, err := a.previews.Delete(ctx, row)
	if err != nil || deleted > 0 {
		return err
	}
	usage, err := a.previews.Usage(ctx)
	if slices.ContainsFunc(usage, func(u preview.Usage) bool { return u.Collection == c.ID && u.Bytes > 0 }) {
		return fault.New(fault.Conflict, "No tape that tapeshelf can rely on has these previews, so they all stay.")
	}
	return err
}

func noPreviews() error {
	return fault.New(fault.Conflict, "This tapeshelf makes no previews.")
}

// noPreview says in the details why, for programs.
func noPreview(reason, message string) error {
	err := fault.New(fault.NotFound, "%s", message)
	err.Details = map[string]any{"reason": reason}
	return err
}
