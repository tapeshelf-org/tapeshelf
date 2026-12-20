package catalog

import (
	"context"
	"errors"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// What the view of a summary shows of an entry, besides what the exporter has said. A view
// reads all entries, page after page, while another run can take the place of this one.

// ErrOtherRun says that the entries of a run do not count any more.
var ErrOtherRun = errors.New("there is a newer summary by now")

// ViewedEntry is an entry with what the catalog knows about its file or folder.
type ViewedEntry struct {
	SummaryEntry
	OnNAS bool
	// Tapes has the numbers in the catalog of the tapes that have any version of the file, or
	// something from the folder, the smallest first. What nobody has read back yet does not
	// count for a file. The list also has tapes that are lost.
	Tapes []int64
}

// ViewedEntries returns the entries of a run that come after a path, as SummaryEntries does.
// It returns ErrOtherRun if the run is not the one that counts.
func (c *Catalog) ViewedEntries(ctx context.Context, collection, run int64, after string, limit int) (entries []ViewedEntry, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := In(ctx, q).Summary(collection)
		if err != nil {
			return err
		}
		if s == nil || s.Run != run {
			return ErrOtherRun
		}
		rows, err := q.ListCurrentSummaries(ctx, gen.ListCurrentSummariesParams{Collection: collection, After: after, Count: int64(limit)})
		if err != nil {
			return err
		}
		entries = make([]ViewedEntry, len(rows))
		for i, r := range rows {
			if entries[i].SummaryEntry, err = toSummaryEntry(r); err != nil {
				return err
			}
		}
		return In(ctx, q).places(entries)
	})
	return entries, err
}

// places fills in where the files and folders of entries are.
func (t Tx) places(entries []ViewedEntry) error {
	var files, folders []int64
	for _, e := range entries {
		if e.File != 0 {
			files = append(files, e.File)
		} else {
			folders = append(folders, e.Folder)
		}
	}
	below, err := t.q.ListFilesBelow(t.ctx, folders)
	if err != nil {
		return err
	}
	tapes, err := t.TapesOfFolders(folders)
	if err != nil {
		return err
	}
	onNAS, elsewhere := map[int64]bool{}, map[int64]int64{}
	for _, d := range below {
		onNAS[d.ID] = d.Files > 0
		if len(tapes[d.ID]) > 0 || d.Files > 0 && d.Files == d.WaitingFiles {
			continue
		}
		// A tape has it under a path somewhere else, such as where it was before it was moved.
		// The tapes of one file are enough to say so, and the list of all could be long.
		file, err := t.q.FindFileOnTapeBelow(t.ctx, d.ID)
		if err == nil {
			elsewhere[d.ID] = file
			files = append(files, file)
		} else if ignoreMissing(err) != nil {
			return err
		}
	}
	found, err := t.FilesByID(files)
	if err != nil {
		return err
	}
	fileOnNAS, ofFile := map[int64]bool{}, map[int64][]int64{}
	for _, f := range found {
		fileOnNAS[f.ID] = f.NAS == Present
		var on []int64
		for _, v := range f.Versions {
			if f.NeverHere {
				break
			}
			for _, l := range v.Locations {
				if l.VerifiedAt != nil {
					on = append(on, l.Tape)
				}
			}
		}
		ofFile[f.ID] = distinct(on)
	}
	for i := range entries {
		switch e := &entries[i]; {
		case e.File != 0:
			e.OnNAS, e.Tapes = fileOnNAS[e.File], ofFile[e.File]
		case elsewhere[e.Folder] != 0:
			e.OnNAS, e.Tapes = onNAS[e.Folder], ofFile[elsewhere[e.Folder]]
		default:
			e.OnNAS, e.Tapes = onNAS[e.Folder], slices.Sorted(slices.Values(tapes[e.Folder]))
		}
	}
	return nil
}

// TitledPicture is the picture of an entry with its title.
type TitledPicture struct {
	Path, Title string
	Hash        SHA256
}

// PicturesOfRun calls each for the pictures of the entries of a run, by path. Several entries
// can have the same one. A run whose entries are deleted has none.
func (c *Catalog) PicturesOfRun(ctx context.Context, collection, run int64, each func(TitledPicture)) error {
	for after := ""; ; {
		rows, err := c.store.Read().ListPicturesOfRun(ctx, gen.ListPicturesOfRunParams{Collection: collection, Run: run, After: after, Count: 10 * summaryAtOnce})
		if err != nil {
			return err
		}
		for _, r := range rows {
			each(TitledPicture{r.Path, r.Title, SHA256(r.PictureSha256)})
			after = r.Path
		}
		if len(rows) < 10*summaryAtOnce {
			return nil
		}
	}
}
