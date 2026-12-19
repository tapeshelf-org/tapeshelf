package store

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/media"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// photosAtOnce is how many files addPhotos looks at with one set of queries.
const photosAtOnce = 500

// addPhotos brings the table photos up to date with everything that the transaction has
// changed. Triggers note the files in photo_changes, so no code can change a file, its
// details or a tape and forget the page Photos. It has these rules:
//
//   - A file that is on the NAS is shown, in its current version.
//   - One that is gone is shown as long as a tape has it and no file on the NAS has the
//     same content. Of several with the same content, only the last one is. If the tape
//     has only an earlier version, that one is shown.
//   - One that was moved is shown at its new path.
func addPhotos(ctx context.Context, q *gen.Queries) error {
	if any, err := q.AnyPhotoChange(ctx); err != nil || !any {
		return err
	}
	for after := int64(0); ; {
		files, err := q.ListPhotoChanges(ctx, gen.ListPhotoChangesParams{After: after, Count: photosAtOnce})
		if err != nil {
			return fmt.Errorf("list the photos that have changed: %w", err)
		}
		if len(files) == 0 {
			return q.ForgetPhotoChanges(ctx)
		}
		after = files[len(files)-1].ID
		if err := renewPhotos(ctx, q, files); err != nil {
			return fmt.Errorf("bring the photos up to date: %w", err)
		}
	}
}

func renewPhotos(ctx context.Context, q *gen.Queries, files []gen.ListPhotoChangesRow) error {
	ids := make([]int64, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	rows, err := q.ListPhotoRows(ctx, ids)
	if err != nil {
		return err
	}
	before := make(map[int64]gen.Photo, len(rows))
	for _, r := range rows {
		before[r.FileID] = r
	}
	shown, err := shownPhotos(ctx, q, files)
	if err != nil {
		return err
	}
	for _, f := range files {
		old, was := before[f.ID]
		now, is := shown[f.ID]
		if was && is && samePhoto(old, now) {
			continue
		}
		if was {
			if err := q.DeletePhoto(ctx, f.ID); err != nil {
				return err
			}
		}
		if is {
			if err := q.AddPhoto(ctx, gen.AddPhotoParams(now)); err != nil {
				return err
			}
		}
	}
	return nil
}

func samePhoto(a, b gen.Photo) bool {
	content := func(p gen.Photo) int64 {
		if p.ContentID == nil {
			return 0
		}
		return *p.ContentID
	}
	same := content(a) == content(b)
	a.ContentID, b.ContentID = nil, nil
	return same && a == b
}

// shownPhotos returns the rows for those of some files that are shown.
func shownPhotos(ctx context.Context, q *gen.Queries, files []gen.ListPhotoChangesRow) (map[int64]gen.Photo, error) {
	shown := make(map[int64]gen.Photo, len(files))
	modified := make(map[int64]int64, len(files))
	var gone []*int64
	var archived []int64 // the contents that tapes have completely
	for _, f := range files {
		if f.Kind != "photos" || f.Nas == 2 || media.KindOf(f.Name) == media.Other {
			continue
		}
		p := gen.Photo{FileID: f.ID, CollectionID: f.CollectionID, Size: f.Size, ContentID: f.ContentID}
		mtime := f.Mtime
		if f.Nas != 0 {
			p.Gone = 1
			if f.Archived == 0 {
				v, err := lastOnTape(ctx, q, f)
				if err != nil {
					return nil, err
				}
				if v == nil {
					continue
				}
				p.Size, p.ContentID, mtime = v.Size, &v.ContentID, v.Mtime
			}
			gone, archived = append(gone, p.ContentID), append(archived, *p.ContentID)
		} else if f.Archived != 0 {
			archived = append(archived, *p.ContentID)
		}
		shown[f.ID], modified[f.ID] = p, mtime
	}
	if len(shown) == 0 {
		return nil, nil
	}
	if err := withoutOthers(ctx, q, shown, gone); err != nil {
		return nil, err
	}

	var contents []int64
	for _, p := range shown {
		if p.ContentID != nil {
			contents = append(contents, *p.ContentID)
		}
	}
	taken := map[int64]int64{}
	if len(contents) > 0 {
		details, err := q.ListTakenOf(ctx, contents)
		if err != nil {
			return nil, err
		}
		for _, d := range details {
			taken[d.ContentID] = d.Taken
		}
	}
	tapes, err := firstTapes(ctx, q, archived)
	if err != nil {
		return nil, err
	}
	for id, p := range shown {
		known := false
		if p.ContentID != nil {
			p.Taken, known = taken[*p.ContentID]
			p.TapeID = tapes[*p.ContentID]
		}
		if !known {
			p.Taken = onTheWall(time.Unix(0, modified[id]))
		}
		year, month, _ := time.Unix(p.Taken, 0).UTC().Date()
		p.Month = int64(year)*100 + int64(month)
		shown[id] = p
	}
	return shown, nil
}

// onTheWall returns what a clock showed at a moment in the time zone of at, as Unix seconds
// of the same digits in UTC. The details of a photo have such times.
func onTheWall(at time.Time) int64 {
	_, offset := at.Zone()
	return at.Unix() + int64(offset)
}

// lastOnTape returns the newest version of a file before the current one that a tape has,
// or nil.
func lastOnTape(ctx context.Context, q *gen.Queries, f gen.ListPhotoChangesRow) (*gen.PastVersion, error) {
	if f.N == 1 {
		return nil, nil
	}
	versions, err := q.ListPastVersions(ctx, []int64{f.ID})
	if err != nil {
		return nil, err
	}
	for _, v := range slices.Backward(versions) {
		contents, err := q.ListContents(ctx, []int64{v.ContentID})
		if err != nil {
			return nil, err
		}
		if len(contents) == 1 && contents[0].Content.Archived != 0 {
			return &v, nil
		}
	}
	return nil, nil
}

// withoutOthers removes the files that are gone and whose content another file shows.
func withoutOthers(ctx context.Context, q *gen.Queries, shown map[int64]gen.Photo, gone []*int64) error {
	if len(gone) == 0 {
		return nil
	}
	files, err := q.ListNamesWithContents(ctx, gone)
	if err != nil {
		return err
	}
	last := map[int64]gen.ListNamesWithContentsRow{}
	for _, f := range files {
		if f.Nas == 2 || media.KindOf(f.Name) == media.Other {
			continue
		}
		// A file on the NAS wins, then the one that was found last.
		old, ok := last[*f.ContentID]
		if !ok || cmp.Or(cmp.Compare(min(old.Nas, 1), min(f.Nas, 1)), cmp.Compare(f.ID, old.ID)) > 0 {
			last[*f.ContentID] = f
		}
	}
	for id, p := range shown {
		if p.Gone == 0 {
			continue
		}
		if f, ok := last[*p.ContentID]; ok && f.ID != id {
			delete(shown, id)
		}
	}
	return nil
}

// firstTapes returns the tape with the first copy that counts of some contents. Of one in
// parts, it is the tape with the first part.
func firstTapes(ctx context.Context, q *gen.Queries, archived []int64) (map[int64]int64, error) {
	if len(archived) == 0 {
		return nil, nil
	}
	nullable := make([]*int64, len(archived))
	for i := range archived {
		nullable[i] = &archived[i]
	}
	type copyOn struct{ copy, tape int64 }
	first := map[int64]copyOn{}
	add := func(content int64, c copyOn) {
		if old, ok := first[content]; !ok || cmp.Or(cmp.Compare(c.copy, old.copy), cmp.Compare(c.tape, old.tape)) < 0 {
			first[content] = c
		}
	}
	direct, err := q.ListReadableDirect(ctx, nullable)
	if err != nil {
		return nil, err
	}
	for _, r := range direct {
		add(*r.ContentID, copyOn{r.Copy, r.TapeID})
	}
	packed, err := q.ListReadablePacked(ctx, archived)
	if err != nil {
		return nil, err
	}
	for _, r := range packed {
		add(r.ContentID, copyOn{r.Copy, r.TapeID})
	}
	tapes := make(map[int64]int64, len(first))
	for content, c := range first {
		tapes[content] = c.tape
	}
	return tapes, nil
}
