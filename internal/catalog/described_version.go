package catalog

import (
	"bytes"
	"cmp"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file decides how old a version of a file is that comes from the description of a tape. Tapes are read in
// any order, so it can belong before, between or behind the versions that the catalog has already.
//
// The evidence, the best first:
//
//  1. What the NAS has is the current version, if somebody has looked there; see stays.
//  2. Two versions on the same tape have the order that this tape says; see Described.Others.
//  3. The number in the manifest is that of the catalog that wrote the tape, and a version never gets another
//     one there without need. So the catalog takes the same number, also if it does not know the versions before
//     it yet. Then tapes that come later find their place, whatever their times are.
//  4. Two contents with the same number come from two catalogs, such as before and after a recovery that did not
//     have all tapes. Then the time of the last change decides, although somebody can have set it back.
//
// Only the last one is a guess. The order of versions that the catalog has already never changes. Their numbers
// do, if a version comes between two of them and there is no number left.

// OtherVersion is another version of a file on the same tape.
type OtherVersion struct {
	SHA256 SHA256
	Newer  bool // than the one that is described
}

// known is a version that the catalog has, and hash that of its content, or nil if nobody has read it.
type known struct {
	version
	hash []byte
}

// newer says whether a was changed after b. Two different contents with the same time have some order, but
// always the same.
func (a known) newer(b known) bool {
	return cmp.Or(cmp.Compare(a.mtime, b.mtime), bytes.Compare(a.hash, b.hash)) > 0
}

// versionsOf returns the versions of a file, the oldest first. The last one is the current one.
func (s *scanWriter) versionsOf(f gen.File) ([]known, error) {
	past, err := s.q.ListPastVersions(s.ctx, []int64{f.ID})
	if err != nil {
		return nil, err
	}
	var all []known
	for _, v := range past {
		all = append(all, known{version: version{n: v.N, size: v.Size, mtime: v.Mtime, content: v.ContentID}})
	}
	all = append(all, known{version: version{n: f.N, size: f.Size, mtime: f.Mtime, content: value(f.ContentID)}})
	ids := make([]int64, len(all))
	for i, v := range all {
		ids[i] = v.content
	}
	rows, err := s.q.ListContents(s.ctx, ids)
	for i := range all {
		if at := slices.IndexFunc(rows, func(r gen.ListContentsRow) bool { return r.Content.ID == all[i].content }); at >= 0 {
			all[i].hash = rows[at].Content.Sha256
		}
	}
	return all, err
}

// stays says whether the current version of a file stays that, whatever a tape says, because the NAS has it. For
// a line that is Unseen, that is always so. Otherwise a scan has to have looked after the content was written to
// the tape, and since the catalog has come back from tapes. A version that was changed later than the current
// one can be newer all the same.
func (s *scanWriter) stays(f gen.File, l *Described) (bool, error) {
	if f.Nas != 0 || l.Unseen {
		return f.Nas == 0, nil
	}
	if nanoseconds(l.ModTime) > f.Mtime {
		return false, nil
	}
	rows, err := s.q.ListFolders(s.ctx, s.batch.Collection)
	if err != nil {
		return false, err
	}
	folder, _ := split(l.Path)
	return slices.ContainsFunc(rows, func(r gen.ListFoldersRow) bool {
		source := toSource(r)
		inside := source.Path == folder || source.IncludeSubfolders && (source.Path == "" || strings.HasPrefix(folder, source.Path+"/"))
		return inside && !source.Unseen && source.ScannedAt != nil && source.ScannedAt.After(l.WrittenAt)
	}), nil
}

// describedAgain records another version of a file that the catalog has, or that it has the same one again.
func (s *scanWriter) describedAgain(f gen.File, l *Described, found Found) error {
	x := known{version{l.Version, l.Size, nanoseconds(l.ModTime), l.content}, l.SHA256[:]}
	if value(f.ContentID) == x.content && x.n <= f.N {
		return nil
	}
	if f.ContentID == nil && f.Size == x.size && f.Mtime == x.mtime { // nobody has read it until now
		read := l.WrittenContent
		read.content = 0
		if _, err := recordContent(s.ctx, s.q, read, true); err != nil {
			return err
		}
		r, err := s.q.GetFile(s.ctx, f.ID)
		if f = r.File; err != nil || x.n <= f.N {
			return err
		}
		return s.setNumber(f, x.n)
	}
	all, err := s.versionsOf(f)
	if err != nil {
		return err
	}
	stays, err := s.stays(f, l)
	if err != nil {
		return err
	}
	top := len(all) // where the newest version can go
	if stays {
		top--
	}
	at := 0
	if last := lastWith(all, x.content); last >= 0 {
		var is bool
		if at, is = again(all, last, top, x.n); is {
			if x.n > all[last].n && at == last {
				return s.renumber(f, all, last, x.n)
			}
			return nil
		}
	} else {
		soft := false // no tape has the current version, so the catalog forgets it when there is a newer one
		if !stays && f.ContentID != nil {
			recorded, err := s.q.ContentIsRecorded(s.ctx, f.ContentID)
			if err != nil {
				return err
			}
			soft = recorded == 0
		}
		at = placeFor(all, x, l.Outdated, soft || f.ContentID == nil)
		beside, err := s.beside(all, l.Others)
		if err != nil {
			return err
		}
		at = within(at, beside, top)
	}
	if at < len(all) {
		return s.addPast(f, all, at, x.version, stays && at == top)
	}
	noItem := func() (string, error) { return "", nil }
	if err := s.found(found, noItem); err != nil {
		return err
	}
	if l.Unseen {
		if err := s.q.SetFileUnseen(s.ctx, f.ID); err != nil {
			return err
		}
	}
	if x.n == 0 {
		return nil
	}
	before := int64(0)
	if v, err := s.q.GetNewestPastVersion(s.ctx, f.ID); err == nil {
		before = v.N
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	r, err := s.q.GetFile(s.ctx, f.ID)
	if err != nil {
		return err
	}
	return s.setNumber(r.File, max(x.n, before+1))
}

func lastWith(all []known, content int64) int {
	for i, v := range slices.Backward(all) {
		if v.content == content {
			return i
		}
	}
	return -1
}

// again decides what it means that a tape has a content with the number n that the catalog has already, the
// last time at the index last. A smaller number is from a tape that did not know yet that the file would be
// the same again. With a larger one, that was the case if there is another version between the two: then is is
// false, and it goes to at. Otherwise it is the same version, and at is last if it can have the number n.
func again(all []known, last, top int, n int64) (at int, is bool) {
	i := last + 1
	for i < top && all[i].n < n {
		i++
	}
	switch taken := i < len(all) && all[i].n <= n; {
	case n <= all[last].n || taken:
		return -1, true
	case i > last+1:
		return i, false
	}
	return last, true
}

// placeFor returns the index of the first version in all that is newer than x.
func placeFor(all []known, x known, outdated, soft bool) int {
	at := len(all)
	if x.n > 0 {
		at = slices.IndexFunc(all, func(v known) bool { return v.n >= x.n })
		switch {
		case at < 0 || at == len(all)-1 && soft:
			return len(all)
		case all[at].n > x.n:
			return at
		}
	} else if outdated {
		at--
	}
	// Only the times are left.
	for at < len(all) && x.newer(all[at]) && (x.n > 0 || !outdated) {
		at++
	}
	for at > 0 && all[at-1].newer(x) {
		at--
	}
	return at
}

// span has the indexes between which a version belongs.
type span struct{ from, to int }

// beside finds the span for a version, because of the others on its tape that the catalog has already.
func (s *scanWriter) beside(all []known, others []OtherVersion) (span, error) {
	b := span{0, len(all)}
	for _, other := range others {
		c, err := s.q.FindContent(s.ctx, gen.FindContentParams{Sha256: other.SHA256[:], CollectionID: s.batch.Collection})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return b, err
		}
		switch i := lastWith(all, c.ID); {
		case i < 0:
		case other.Newer:
			b.to = min(b.to, i)
		default:
			b.from = max(b.from, i+1)
		}
	}
	return b, nil
}

func within(at int, b span, top int) int { return min(max(at, b.from), b.to, top) }

// addPast adds a version before the one at an index. exact means that this one is the current one and has to be
// newer than any number, so the new one keeps its own.
func (s *scanWriter) addPast(f gen.File, all []known, at int, v version, exact bool) error {
	before, next := int64(0), all[at].n
	if at > 0 {
		before = all[at-1].n
	}
	n := max(v.n, before+1)
	if n >= next && !exact {
		n = max(next-1, before+1)
	}
	// From the last one on, so that no two have the same number at any moment.
	need := make([]int64, len(all))
	for i, last := at, n; i < len(all); i++ {
		need[i] = max(all[i].n, last+1)
		last = need[i]
	}
	for i := len(all) - 1; i >= at; i-- {
		if need[i] != all[i].n {
			if err := s.renumber(f, all, i, need[i]); err != nil {
				return err
			}
		}
	}
	return s.q.AddPastVersion(s.ctx, gen.AddPastVersionParams{FileID: f.ID, N: n, Size: v.size, Mtime: v.mtime, ContentID: v.content})
}

// renumber gives a version another number that is free, and between those of its neighbours.
func (s *scanWriter) renumber(f gen.File, all []known, at int, n int64) error {
	if at == len(all)-1 {
		return s.setNumber(f, n)
	}
	return s.q.RenumberPastVersion(s.ctx, gen.RenumberPastVersionParams{To: n, File: f.ID, N: all[at].n})
}

func (s *scanWriter) setNumber(f gen.File, n int64) error {
	if f.N == n {
		return nil
	}
	f.N = n
	return setFile(s.ctx, s.q, f)
}
