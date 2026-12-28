package catalog

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/media"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file lists the photos and videos of a collection by month, for the page Photos.
// store.addPhotos decides which files are there, and in which month.

// Month is a month of a year, such as 201912.
type Month int64

func (m Month) String() string { return fmt.Sprintf("%04d-%02d", int64(m)/100, int64(m)%100) }

// ParseMonth reads what String writes.
func ParseMonth(text string) (Month, error) {
	at, err := time.Parse("2006-01", text)
	if err != nil {
		return 0, fault.Invalid("month", "must be a month such as 2019-12.")
	}
	return Month(at.Year()*100 + int(at.Month())), nil
}

// NoTape is the tape of the photos that no tape has completely.
const NoTape int64 = -1

// PhotoFilter says which photos to list. A field without a value leaves nothing out.
type PhotoFilter struct {
	Month Month
	Tape  int64 // that of the first copy that counts, or NoTape
	// Text has words that must all be in the path, as in a Search.
	Text string
}

func (f PhotoFilter) fits(m gen.PhotoMonth) bool {
	return (f.Month == 0 || f.Month == Month(m.Month)) && (f.Tape == 0 || max(f.Tape, 0) == m.TapeID)
}

func (f PhotoFilter) words(collection int64) (words, error) {
	if strings.TrimSpace(f.Text) == "" {
		return words{}, nil
	}
	return parse(f.Text, collection)
}

// PhotoMonth are the photos of one month with the first copy that counts on the same
// tape. Each is counted once.
type PhotoMonth struct {
	Month Month
	Tape  int64 // 0 without one
	Files int64
	Bytes int64
	Gone  int64 // of Files, those that only a tape has
	// Version is another one after each change of the photos in it, whatever the filter
	// is, also if there were none in between.
	Version int64
	// Some are the contents of one or two of them, to say how it is with the previews. It
	// is empty if nobody has read those files.
	Some []SHA256
}

type afterPhotoCount struct {
	Filter string `json:"months"`
	File   int64  `json:"file"`
}

// countAtOnce is how many blocks one request counts: 25,600 files.
const countAtOnce = 400

// PhotoMonths returns how many photos a collection has in each month, the newest month
// first, and in a month those without a tape first. Without a text, that is one page. With
// one, a request looks through a part of the files, so that it takes no time that anybody
// notices. Whoever wants the sums adds up the same month and tape of all pages.
func (t Tx) PhotoMonths(collection int64, f PhotoFilter, cursor string) (page paging.Page[PhotoMonth], err error) {
	w, err := f.words(collection)
	if err != nil {
		return page, err
	}
	after := afterPhotoCount{Filter: fmt.Sprintf("%d %q %d %d", collection, w.list, f.Month, f.Tape)}
	same := after.Filter
	if err := (paging.Request{Cursor: cursor}).After(&after); err != nil {
		return page, err
	}
	if after.Filter != same || after.File < 0 {
		return page, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	rows, err := t.photoMonths(collection, f)
	if err != nil {
		return page, err
	}
	var found map[bucket]counted
	if len(w.list) > 0 && len(rows) > 0 {
		var more bool
		if found, after.File, more, err = t.countPhotos(collection, w, f, after.File); err != nil {
			return page, err
		}
		if more {
			page.Next = paging.Cursor(after)
		}
	}
	if len(w.list) == 0 {
		samples, err := t.q.ListPhotoMonthSamples(t.ctx, collection)
		if err != nil {
			return page, err
		}
		found = make(map[bucket]counted, len(samples))
		for _, s := range samples {
			found[bucket{s.Month, s.TapeID}] = counted{first: s.Newest, last: s.Oldest}
		}
	}
	var contents []int64
	for _, m := range rows {
		c := found[bucket{m.Month, m.TapeID}]
		one := PhotoMonth{Month: Month(m.Month), Tape: m.TapeID, Files: m.Files, Bytes: m.Bytes, Gone: m.GoneFiles, Version: m.Version}
		if len(w.list) > 0 {
			one.Files, one.Bytes, one.Gone = c.files, c.bytes, c.gone
		}
		if one.Files > 0 {
			contents = append(contents, c.first, c.last)
			page.Items = append(page.Items, one)
		}
	}
	hashes, err := t.hashes(contents)
	for i := range page.Items {
		for _, content := range contents[2*i : 2*i+2] {
			if hash, ok := hashes[content]; ok {
				page.Items[i].Some = append(page.Items[i].Some, hash)
			}
		}
	}
	return page, err
}

// hashes returns the hashes of some contents. 0 is none.
func (t Tx) hashes(contents []int64) (map[int64]SHA256, error) {
	hashes := make(map[int64]SHA256, len(contents))
	for part := range slices.Chunk(distinct(contents), 1000) {
		rows, err := t.q.ListHashes(t.ctx, part)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			hashes[r.ID] = SHA256(r.Sha256)
		}
	}
	return hashes, nil
}

// photoMonths returns the months that fit, without looking at the text, in the order of the
// list.
func (t Tx) photoMonths(collection int64, f PhotoFilter) ([]gen.PhotoMonth, error) {
	months, err := t.q.ListPhotoMonths(t.ctx, collection)
	months = slices.DeleteFunc(months, func(m gen.PhotoMonth) bool { return !f.fits(m) })
	slices.SortFunc(months, func(a, b gen.PhotoMonth) int {
		return cmp.Or(cmp.Compare(b.Month, a.Month), cmp.Compare(a.TapeID, b.TapeID))
	})
	return months, err
}

type bucket struct{ month, tape int64 }

type counted struct {
	files, bytes, gone int64
	first, last        int64 // two contents, 0 if nobody has read them
}

// countPhotos counts the photos after a file whose paths have all words. It returns the
// last file that it has compared, and whether there are more.
func (t Tx) countPhotos(collection int64, w words, f PhotoFilter, after int64) (found map[bucket]counted, last int64, more bool, err error) {
	blocks, err := t.blocksOf(w, countAtOnce)
	if err != nil {
		return nil, 0, false, err
	}
	found = map[bucket]counted{}
	dirs := paths{t.ctx, t.q, map[int64]dirPath{}}
	count := func(first, last int64) error {
		photos, err := t.q.ListPhotosByFile(t.ctx, gen.ListPhotosByFileParams{First: max(first, after+1), Last: last})
		if err != nil {
			return err
		}
		for _, p := range photos {
			if p.CollectionID != collection || !f.fits(gen.PhotoMonth{Month: p.Month, TapeID: p.TapeID}) {
				continue
			}
			dir, err := dirs.of(p.DirID)
			if err != nil {
				return err
			}
			if !w.in(dir.path + "/" + fold(p.Name)) {
				continue
			}
			c := found[bucket{p.Month, p.TapeID}]
			c.files, c.bytes, c.gone = c.files+1, c.bytes+p.Size, c.gone+p.Gone
			c.last = cmp.Or(value(p.ContentID), c.last)
			c.first = cmp.Or(c.first, c.last)
			found[bucket{p.Month, p.TapeID}] = c
		}
		return nil
	}
	// Blocks that follow each other are read at once.
	first, end := int64(0), after
	for blocks.read < countAtOnce {
		block, err := blocks.from(end + 1)
		if err != nil {
			return nil, 0, false, err
		}
		if block == 0 {
			break
		}
		if first != 0 && firstFile(block) != end+1 {
			if err := count(first, end); err != nil {
				return nil, 0, false, err
			}
			first = 0
		}
		if first == 0 {
			first = firstFile(block)
		}
		end = lastFile(block)
	}
	if first != 0 {
		err = count(first, end)
	}
	return found, end, blocks.read == countAtOnce && end < blocks.last, err
}

// Photo is a photo or a video in the list by month.
type Photo struct {
	File  // File.Photo is that of Shown
	Month Month
	Tape  int64 // 0 without one
	// Taken is the time of the list, on a clock on the wall where it was taken, in UTC.
	// Without details it is the time of the file.
	Taken time.Time
	// Shown is the content of the version that is shown: the current one, or an earlier one
	// if only that is on a tape and the file is gone. It is nil while nobody has read it.
	Shown *SHA256
}

type afterPhoto struct {
	Filter string `json:"photos"`
	// State is that of the photos of the month, if the filter has one.
	State string `json:"state"`
	Month int64  `json:"month"`
	Tape  int64  `json:"tape"`
	Taken int64  `json:"taken"`
	File  int64  `json:"file"`
}

// photosAtOnce is how many photos one request compares with a text.
const photosAtOnce = 5000

// Photos returns a page of photos, from the newest to the oldest. Each month and tape comes
// as a whole, in the order of PhotoMonths.
//
// A photo gets another place in this list when somebody has read its date, or a tape has
// it. With a month in the filter, the next page is then a conflict, and whoever reads the
// list begins again. So such a list has every photo once. Without a month, it goes on, and
// a photo that has moved in between can be there twice or not at all.
func (t Tx) Photos(collection int64, f PhotoFilter, page paging.Request) (none paging.Page[Photo], err error) {
	w, err := f.words(collection)
	if err != nil {
		return none, err
	}
	months, err := t.photoMonths(collection, f)
	if err != nil {
		return none, err
	}
	state := ""
	if f.Month != 0 {
		for _, m := range months {
			state += fmt.Sprint(m.Version, " ")
		}
	}
	same := fmt.Sprintf("%d %q %d %d", collection, w.list, f.Month, f.Tape)
	at := afterPhoto{Filter: same, State: state, Month: math.MaxInt64}
	if err := page.After(&at); err != nil {
		return none, err
	}
	if at.Filter != same {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	if at.State != state {
		return none, fault.New(fault.Conflict, "The photos of this month have changed. Load them again from the first page.")
	}

	result := paging.Fill[gen.Photo](page)
	dirs := paths{t.ctx, t.q, map[int64]dirPath{}}
	compared := 0
	for _, m := range months {
		switch cmp.Or(cmp.Compare(at.Month, m.Month), cmp.Compare(m.TapeID, at.Tape)) {
		case -1: // it was on the pages before
			continue
		case 1:
			at.Month, at.Tape, at.Taken, at.File = m.Month, m.TapeID, math.MaxInt64, 0
		}
		for {
			count := page.Limit + 1
			if len(w.list) > 0 {
				if compared >= photosAtOnce {
					return t.photos(result.Stop(at))
				}
				count = min(1000, photosAtOnce-compared)
			}
			rows, err := t.q.ListPhotosOfMonth(t.ctx, gen.ListPhotosOfMonthParams{
				Collection: collection, Month: m.Month, Tape: m.TapeID, Taken: at.Taken, File: at.File, Count: int64(count),
			})
			if err != nil {
				return none, err
			}
			compared += len(rows)
			for _, r := range rows {
				fits := len(w.list) == 0
				if !fits {
					dir, err := dirs.of(r.DirID)
					if err != nil {
						return none, err
					}
					fits = w.in(dir.path + "/" + fold(r.Name))
				}
				at.Taken, at.File = r.Photo.Taken, r.Photo.FileID
				if fits && !result.Add(r.Photo, at) {
					return t.photos(result.Stop(at))
				}
			}
			if len(rows) < count {
				break
			}
		}
	}
	return t.photos(result.End())
}

// PhotosTaken returns the times by which the page Photos orders some files, as in Photo.Taken.
// One that the page does not show is missing.
func (c *Catalog) PhotosTaken(ctx context.Context, files []int64) (map[int64]time.Time, error) {
	if len(files) == 0 {
		return nil, nil
	}
	rows, err := c.store.Read().ListPhotoRows(ctx, files)
	if err != nil {
		return nil, err
	}
	taken := make(map[int64]time.Time, len(rows))
	for _, r := range rows {
		taken[r.FileID] = time.Unix(r.Taken, 0).UTC()
	}
	return taken, nil
}

// OfVolume says which of some files a job writes to its volume, by the list of the job, and which
// have their first copy on the tape of the volume already.
func (c *Catalog) OfVolume(ctx context.Context, job, tape int64, files []int64) (map[int64]bool, error) {
	if len(files) == 0 {
		return nil, nil
	}
	ids, err := c.store.Read().ListFilesOfVolume(ctx, gen.ListFilesOfVolumeParams{Files: files, Job: job, TapeID: tape})
	if err != nil {
		return nil, err
	}
	of := make(map[int64]bool, len(ids))
	for _, id := range ids {
		of[id] = true
	}
	return of, nil
}

// photos completes a page.
func (t Tx) photos(list paging.Page[gen.Photo]) (page paging.Page[Photo], err error) {
	page.Next = list.Next
	ids := make([]int64, len(list.Items))
	for i, p := range list.Items {
		ids[i] = p.FileID
	}
	rows, err := t.q.ListFilesByID(t.ctx, ids)
	if err != nil {
		return page, err
	}
	current := make(map[int64]*int64, len(rows)) // the contents by file
	for _, r := range rows {
		current[r.File.ID] = r.File.ContentID
	}
	files, err := load(t.ctx, t.q, toRows(rows, func(r gen.ListFilesByIDRow) row { return row(r) }))
	if err != nil {
		return page, err
	}
	byID := make(map[int64]File, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}
	for _, p := range list.Items {
		one := Photo{File: byID[p.FileID], Month: Month(p.Month), Tape: p.TapeID, Taken: time.Unix(p.Taken, 0).UTC()}
		one.Shown = one.SHA256
		if now := current[p.FileID]; p.ContentID != nil && (now == nil || *now != *p.ContentID) {
			if one.Shown, one.File.Photo, err = t.earlier(*p.ContentID); err != nil {
				return page, err
			}
		}
		page.Items = append(page.Items, one)
	}
	return page, nil
}

// earlier returns a content that is not the current one, which is rare.
func (t Tx) earlier(content int64) (*SHA256, *PhotoDetails, error) {
	hashes, err := t.hashes([]int64{content})
	if err != nil {
		return nil, nil, err
	}
	hash := hashes[content]
	details, err := photoDetails(t.ctx, t.q, []int64{content})
	if d, ok := details[content]; ok {
		return &hash, &d, err
	}
	return &hash, nil, err
}

// Picture says what stands for a file in a list of photos.
type Picture struct {
	Collection int64
	Photo      bool // or a video
	// SHA256 is that of the version on the page Photos, or else of the current one. It is
	// nil while nobody has read the file.
	SHA256 *SHA256
}

// PicturesOf returns what stands for some files, by their ids. One that does not exist is
// missing.
func (t Tx) PicturesOf(files []int64) (map[int64]Picture, error) {
	rows, err := t.q.ListPicturesOfFiles(t.ctx, files)
	if err != nil {
		return nil, err
	}
	var contents []int64
	for _, r := range rows {
		if r.ContentID != nil {
			contents = append(contents, *r.ContentID)
		}
	}
	hashes, err := t.hashes(contents)
	pictures := make(map[int64]Picture, len(rows))
	for _, r := range rows {
		p := Picture{Collection: r.CollectionID, Photo: media.KindOf(r.Name) != media.Other}
		if r.ContentID != nil {
			if hash, ok := hashes[*r.ContentID]; ok {
				p.SHA256 = &hash
			}
		}
		pictures[r.ID] = p
	}
	return pictures, err
}

// PictureOf returns what stands for a file.
func (t Tx) PictureOf(file int64) (Picture, error) {
	all, err := t.PicturesOf([]int64{file})
	if p, ok := all[file]; ok || err != nil {
		return p, err
	}
	return Picture{}, errNoSuchFile
}
