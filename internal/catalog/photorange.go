package catalog

import (
	"math"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file has the photos of many months at once, for a restore. It knows only those that a
// tape has.

// PhotoRange are the photos of some months. A field without a value leaves nothing out.
type PhotoRange struct {
	First, Last Month
	Tape        int64 // that of the first copy that counts
}

func (r PhotoRange) last() int64 {
	if r.Last == 0 {
		return math.MaxInt64
	}
	return int64(r.Last)
}

func (r PhotoRange) has(month, tape int64) bool {
	return tape > 0 && (r.Tape == 0 || r.Tape == tape) && month >= int64(r.First) && month <= r.last()
}

// PhotosIn returns the sums of a range, by the tape.
func (t Tx) PhotosIn(collection int64, r PhotoRange) (map[int64]Amount, error) {
	months, err := t.q.ListPhotoMonths(t.ctx, collection)
	sums := map[int64]Amount{}
	for _, m := range months {
		if r.has(m.Month, m.TapeID) {
			sum := sums[m.TapeID]
			sum.Add(Amount{Files: m.Files, Bytes: m.Bytes})
			sums[m.TapeID] = sum
		}
	}
	return sums, err
}

// PhotoPlace says where a photo is on the page Photos.
type PhotoPlace struct {
	Collection int64
	Tape       int64 // 0 without one
	Size       int64 // of the version that is shown
	month      int64
}

// In says whether a photo is in a range of its collection.
func (p PhotoPlace) In(r PhotoRange) bool { return r.has(p.month, p.Tape) }

// PhotoPlaces returns those of some files that are on the page Photos.
func (t Tx) PhotoPlaces(files []int64) (map[int64]PhotoPlace, error) {
	places := make(map[int64]PhotoPlace, len(files))
	for part := range slices.Chunk(distinct(files), 1000) {
		rows, err := t.q.ListPhotoRows(t.ctx, part)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			places[r.FileID] = PhotoPlace{r.CollectionID, r.TapeID, r.Size, r.Month}
		}
	}
	return places, nil
}

type afterPhotoFile struct {
	File int64 `json:"photo"`
}

// PhotoFiles returns a page of the files of a range. Nobody has to begin again if photos
// change between two pages.
func (t Tx) PhotoFiles(collection int64, r PhotoRange, page paging.Request) (result paging.Page[File], err error) {
	var after afterPhotoFile
	if err := page.After(&after); err != nil {
		return result, err
	}
	ids, err := t.q.ListPhotosOnTapes(t.ctx, gen.ListPhotosOnTapesParams{
		After: after.File, Collection: collection, FirstMonth: int64(r.First), LastMonth: r.last(), Tape: r.Tape, Count: int64(page.Limit + 1),
	})
	if err != nil {
		return result, err
	}
	cut := paging.Cut(ids, page.Limit, func(id int64) any { return afterPhotoFile{id} })
	result.Next = cut.Next
	result.Items, err = t.FilesByID(cut.Items)
	return result, err
}
