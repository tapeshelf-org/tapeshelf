package app

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// UseRestores sets the kind of the jobs that restore files. Call it before anything else.
func (a *App) UseRestores(k *restoring.Kind) { a.restores = k }

// EntryDetails is an entry of a summary with everything that is known about its files.
type EntryDetails struct {
	EntryFiles
	Collection string
	// PictureTag is that of EntryPictures, or "" without a picture.
	PictureTag string
	// Fields are those of the summary, with their labels, in its order.
	Fields []summary.Field
	// Versions are all entries with the same group, also this one, by edition. It is nil for an
	// entry that stands for itself. MoreVersions means that there are others, which are left out.
	Versions     []EntryFiles
	MoreVersions bool
	// InDrive and CannotRead are the numbers of tapes in EntryFiles.Files.Tapes, as in
	// restoring.Plan.
	InDrive, CannotRead []string
}

// EntryFiles is an entry with its files.
type EntryFiles struct {
	Entry catalog.SummaryEntry
	// Files is what Find and restore selects for the path of the entry. Its Tapes are in the order
	// in which a restore asks for them. There are none if nothing can be restored.
	Files collection.SelectedEntry
}

// OnNAS says whether the NAS still has the file, or anything of the folder.
func (e EntryFiles) OnNAS() bool {
	if f := e.Files.File; f != nil {
		return f.NAS == catalog.Present
	}
	return e.Files.Folder != nil && e.Files.Folder.Files > 0
}

// Size is what can be restored, or what the NAS has, or what tapes had that nobody can read. about
// says that it is an estimate.
func (e EntryFiles) Size() (bytes int64, about bool) {
	switch f := e.Files; {
	case f.Files > 0:
		return f.Bytes, f.About
	case f.File != nil:
		return f.File.Size, false
	case f.Folder != nil && f.Folder.Bytes > 0:
		return f.Folder.Bytes, false
	}
	volumes := map[int]int64{}
	for _, t := range e.Files.Held() {
		volumes[t.Tape.Volume] = max(volumes[t.Tape.Volume], t.Bytes) // its copies have the same
	}
	for _, n := range volumes {
		bytes += n
	}
	return bytes, bytes > 0
}

const (
	// maxVersions is how many versions of one thing are looked up. The largest real ones have
	// about a hundred, and a group with thousands is a mistake of the exporter.
	maxVersions = 200
	// sortedVersions is of how many the first ones are taken.
	sortedVersions = 5000
)

// SummaryEntry returns the entry for a path, with what the catalog knows about its files now, or
// nil. The path can be any text, because a view has sent it.
func (a *App) SummaryEntry(ctx context.Context, id, at string) (*EntryDetails, error) {
	e, s, err := a.summaries.Entry(ctx, id, at)
	if e == nil || err != nil {
		return nil, err
	}
	result := &EntryDetails{Collection: id, Fields: s.Fields}
	if hash := e.PictureHash; hash != nil {
		tags, err := a.EntryPictures(ctx, id, []catalog.SHA256{*hash})
		if err != nil {
			return nil, err
		}
		result.PictureTag = tags[*hash]
	}
	all := []catalog.SummaryEntry{*e}
	if e.Group != "" {
		same, err := a.summaries.Versions(ctx, id, e.Group, sortedVersions)
		if err != nil {
			return nil, err
		}
		// Another run can have taken the place of the one with the entry.
		if slices.ContainsFunc(same, func(v catalog.SummaryEntry) bool { return v.Path == e.Path }) {
			SortVersions(same)
			all, result.MoreVersions = firstVersions(same, e.Path, maxVersions)
		}
	}
	paths := make([]string, len(all))
	for i, v := range all {
		paths[i] = v.Path
	}
	files, err := a.collections.AtPaths(ctx, id, paths)
	if err != nil {
		return nil, err
	}
	reading, err := a.restores.Reads(ctx, whatIsRestorable(files))
	if err != nil {
		return nil, err
	}
	for _, read := range reading.Entries {
		for i, f := range files {
			if f.Path == read.Path && f.Files > 0 && f.Version == read.Version {
				files[i].Tapes = read.Tapes
			}
		}
	}
	for i, v := range all {
		one := EntryFiles{Entry: v, Files: files[i]}
		if v.Path == e.Path {
			result.EntryFiles = one
		}
		if len(all) > 1 {
			result.Versions = append(result.Versions, one)
		}
	}
	result.InDrive, result.CannotRead = reading.InDrive, reading.CannotRead
	return result, nil
}

// RestoreReads says which tapes a restore of a selection would read, in the order in which it asks
// for them. It asks no disk, so a page can show it while somebody still selects.
func (a *App) RestoreReads(ctx context.Context, s collection.Selection) (*restoring.Reading, error) {
	return a.restores.Reads(ctx, s)
}

// whatIsRestorable selects the entries of which Find and restore would restore something.
func whatIsRestorable(entries []collection.SelectedEntry) (s collection.Selection) {
	for _, e := range entries {
		switch {
		case e.Files == 0:
		case e.File != nil:
			s.Files = append(s.Files, collection.SelectedFile{ID: e.File.ID, Version: e.Version})
		case e.Folder != nil:
			s.Folders = append(s.Folders, collection.SelectedFolder{Collection: e.Collection, Path: e.Path})
		}
	}
	return s
}

// SortVersions puts versions of one thing in the order of their editions, and those without one by
// the names of their files. Numbers count as numbers, so "Rev 10" comes after "Rev 9".
func SortVersions(versions []catalog.SummaryEntry) {
	name := func(e catalog.SummaryEntry) string { return cmp.Or(e.Edition, path.Base(e.Path)) }
	slices.SortFunc(versions, func(a, b catalog.SummaryEntry) int {
		return cmp.Or(natural(strings.ToLower(name(a)), strings.ToLower(name(b))), cmp.Compare(a.Path, b.Path))
	})
}

// natural compares two texts, with the numbers in them as numbers.
func natural(a, b string) int {
	for a != "" && b != "" {
		n, m := digits(a), digits(b)
		if n > 0 && m > 0 {
			x, y := strings.TrimLeft(a[:n], "0"), strings.TrimLeft(b[:m], "0")
			if order := cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y), cmp.Compare(n, m)); order != 0 {
				return order
			}
			a, b = a[n:], b[m:]
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

func digits(text string) (n int) {
	for n < len(text) && text[n] >= '0' && text[n] <= '9' {
		n++
	}
	return n
}

// firstVersions returns the first versions, and always the one with a path.
func firstVersions(all []catalog.SummaryEntry, keep string, limit int) (some []catalog.SummaryEntry, more bool) {
	if len(all) <= limit {
		return all, false
	}
	some = all[:limit:limit]
	if i := slices.IndexFunc(all, func(v catalog.SummaryEntry) bool { return v.Path == keep }); i >= limit {
		some[limit-1] = all[i]
	}
	return some, true
}
