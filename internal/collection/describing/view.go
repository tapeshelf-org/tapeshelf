package describing

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// This file has what the frame with a summary loads. The view in it can be the page of an
// exporter, so it gets an address that nobody else knows and nothing more: the browser sends
// no cookie from the frame, and the key in the address takes its place.

// View is the page that shows the last good summary of a collection, or what one tape of it has.
type View struct {
	// Key is another one for other data. Only who has seen the page of the collection knows
	// it, and it is worth nothing after a new summary and after the next start. It also says
	// which tape the view is of, so nothing of another one can come under it.
	Key string
	// Own means that the exporter has brought the page. Otherwise it is that of tapeshelf.
	Own bool

	s    *Service
	c    collection.Described
	last *catalog.Summary
	made bool // no picture is still to be made
	// tape is nil for the whole collection. count is how many entries the tape had when the key
	// was made.
	tape  *library.Tape
	count int64
}

// ErrNoView says that a view shows something that does not count any more. It is no mistake
// of anybody: the page around it gets the key of the next one at the same moment.
var ErrNoView = fault.New(fault.NotFound, "This is not the current summary any more. Load the page again.")

var errNoViewFile = fault.New(fault.NotFound, "The summary has no such file.")

func newSecret() []byte {
	secret := make([]byte, 32)
	rand.Read(secret) // never fails
	return secret
}

// View returns the view of a collection, or nil if there is no entry that it could show.
func (s *Service) View(ctx context.Context, id string) (*View, error) { return s.view(ctx, id, nil, 0) }

// TapeView returns the view of one tape of a collection, or nil if the tape has no entry. A
// tape that the collection does not have is a fault.NotFound.
func (s *Service) TapeView(ctx context.Context, id, tape string) (*View, error) {
	of, err := s.OfTape(ctx, id, tape)
	if err != nil || of.Entries == 0 {
		return nil, err
	}
	return s.view(ctx, id, &of.Tape, of.Entries)
}

func (s *Service) view(ctx context.Context, id string, tape *library.Tape, count int64) (*View, error) {
	c, last, err := s.summarized(ctx, id)
	if last == nil || err != nil {
		return nil, err
	}
	v := &View{s: s, c: c, last: last, tape: tape, count: count}
	s.mu.Lock()
	n, known := s.counted[id]
	s.mu.Unlock()
	v.made = s.Pictures == nil || known && n.run == v.last.Run && n.waiting == 0
	if c.Exporter != nil {
		_, err := os.Stat(filepath.Join(v.folder(), summary.ViewIndex))
		if v.Own = err == nil; err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	mac, name := hmac.New(sha256.New, s.secret), strconv.FormatInt(v.last.Run, 10)
	fmt.Fprintln(mac, c.Row, v.last.Run, v.last.Entries, v.last.Kept, v.made, v.Own)
	if tape != nil {
		fmt.Fprintln(mac, tape.Row, tape.ID, count)
		name += "." + tape.ID + "." + strconv.FormatInt(count, 10)
	}
	v.Key = name + "-" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
	return v, nil
}

// OpenView returns the view if this is its key, and ErrNoView otherwise.
//
// The key of one tape says how many entries the page has counted. Counting them again for each
// file would take too long, and would change nothing: the data always has what the tape has now,
// and the page gets another key as soon as that is something else.
func (s *Service) OpenView(ctx context.Context, id, key string) (*View, error) {
	name, _, _ := strings.Cut(key, "-")
	var tape *library.Tape
	var count int64
	var err error
	if parts := strings.Split(name, "."); len(parts) == 3 {
		var one library.Tape
		one, err = s.tape(ctx, id, parts[1])
		tape = &one
		count, _ = strconv.ParseInt(parts[2], 10, 64) // the comparison below notices what is no number
	}
	var v *View
	if err == nil {
		v, err = s.view(ctx, id, tape, count)
	}
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return nil, ErrNoView // nobody learns here which collections there are
	}
	if err == nil && (v == nil || !hmac.Equal([]byte(key), []byte(v.Key))) {
		return nil, ErrNoView
	}
	return v, err
}

func (v *View) folder() string {
	return filepath.Join(v.s.folder(v.c.ID).run(strconv.FormatInt(v.last.Run, 10)), viewFolder)
}

// File returns a file of the page that the exporter has brought. All of them together are
// small; see summary.Limits.
func (v *View) File(name string) ([]byte, error) {
	if !v.Own || !summary.IsViewFile(name) {
		return nil, errNoViewFile
	}
	root, err := os.OpenRoot(v.folder())
	if err == nil {
		defer root.Close()
		var info fs.FileInfo
		if info, err = root.Stat(name); err == nil && !info.Mode().IsRegular() {
			err = fs.ErrNotExist
		}
	}
	var content []byte
	if err == nil {
		content, err = root.ReadFile(name)
	}
	for _, none := range []error{fs.ErrNotExist, syscall.ENOTDIR, syscall.ENAMETOOLONG} {
		if errors.Is(err, none) {
			return nil, errNoViewFile
		}
	}
	return content, err
}

// viewedAtOnce is how many entries one transaction reads.
const viewedAtOnce = 500

// WriteData writes data.js. tapes has those that a file can still be on, by their numbers in
// the catalog. If another run takes the place of this one meanwhile, there is an error, and
// what was written is of no use.
func (v *View) WriteData(ctx context.Context, w io.Writer, tapes map[int64]summary.Named) error {
	placed, err := v.place(ctx)
	if errors.Is(err, catalog.ErrOtherRun) {
		return ErrNoView
	}
	if err != nil {
		return err
	}
	tapes = v.names(tapes)
	h := v.header()
	h.Panel = true // the page Summary shows a chosen entry itself, and nobody else does
	err = summary.WriteViewData(w, h, func(yield func(summary.ViewEntry, error) bool) {
		for after := ""; ; {
			some, err := v.entries(ctx, after, viewedAtOnce)
			if err != nil {
				yield(summary.ViewEntry{}, err)
				return
			}
			there, err := v.there(ctx, some)
			if err != nil {
				yield(summary.ViewEntry{}, err)
				return
			}
			for _, e := range some {
				after = e.Path
				one := viewEntry(e, tapes)
				if e.PictureHash != nil && there(*e.PictureHash) {
					if file, ok := placed.file[*e.PictureHash]; ok {
						one.Picture = &summary.ViewPicture{File: summary.PicturesFile(file), ID: summary.PictureID(*e.PictureHash)}
					}
				}
				if !yield(one, nil) {
					return
				}
			}
			if len(some) < viewedAtOnce {
				return
			}
		}
	})
	if errors.Is(err, catalog.ErrOtherRun) {
		return ErrNoView
	}
	return err
}

// entries returns the entries that the view shows and that come after a path. For one tape, it is
// what the tape itself gets.
func (v *View) entries(ctx context.Context, after string, limit int) ([]catalog.ViewedEntry, error) {
	if v.tape == nil {
		return v.s.Catalog.ViewedEntries(ctx, v.c.Row, v.last.Run, after, limit)
	}
	return v.s.Catalog.SummaryEntriesOnTape(ctx, v.c.Row, v.last.Run, v.tape.Row, after, limit)
}

// names returns the tapes to name, with the one that the view is of. The catalog may not count
// on that one any more, but whoever looks at it, or has it in hand, reads its name.
func (v *View) names(tapes map[int64]summary.Named) map[int64]summary.Named {
	if v.tape == nil {
		return tapes
	}
	tapes = maps.Clone(tapes)
	if tapes == nil {
		tapes = map[int64]summary.Named{}
	}
	tapes[v.tape.Row] = summary.Named{ID: v.tape.ID, Name: v.tape.Name}
	return tapes
}

func (v *View) header() summary.ViewHeader {
	h := summary.ViewHeader{
		Collection: summary.Named{ID: v.c.ID, Name: v.c.Name}, Exporter: v.last.Exporter, GeneratedAt: v.last.GeneratedAt,
		Entry: v.last.Entry, Fields: v.last.Fields,
	}
	if v.tape != nil {
		h.Tape = &summary.Named{ID: v.tape.ID, Name: v.tape.Name}
	}
	return h
}

// there says which pictures of entries a view can show. While some are still to be made,
// nobody knows, and the entry names a picture that its file may not have.
func (v *View) there(ctx context.Context, entries []catalog.ViewedEntry) (func(catalog.SHA256) bool, error) {
	if v.s.Pictures == nil {
		return func(catalog.SHA256) bool { return false }, nil
	}
	if !v.made {
		return func(catalog.SHA256) bool { return true }, nil
	}
	var hashes []catalog.SHA256
	for _, e := range entries {
		if e.PictureHash != nil {
			hashes = append(hashes, *e.PictureHash)
		}
	}
	have, err := v.s.Pictures.Store.Have(ctx, v.c.Row, hashes)
	return func(hash catalog.SHA256) bool { _, ok := have[hash]; return ok }, err
}

// WritePictures writes the file with pictures that has this name.
func (v *View) WritePictures(ctx context.Context, w io.Writer, name string) error {
	var files [][]catalog.SHA256
	if v.s.Pictures != nil {
		placed, err := v.place(ctx)
		if errors.Is(err, catalog.ErrOtherRun) {
			return ErrNoView
		}
		if err != nil {
			return err
		}
		files = placed.hashes
	}
	i := 0
	for i < len(files) && summary.PicturesFile(i+1) != name {
		i++
	}
	if i == len(files) {
		return errNoViewFile
	}
	return summary.WriteViewPictures(w, name, func(yield func(summary.SmallPicture, error) bool) {
		for _, hash := range files[i] {
			jpeg, err := v.s.Pictures.Store.JPEG(ctx, v.c.Row, hash)
			if jpeg == nil && err == nil {
				continue // it cannot be made, or not yet
			}
			if !yield(summary.SmallPicture{ID: summary.PictureID(hash), JPEG: jpeg}, err) || err != nil {
				return
			}
		}
	})
}

// placed says in which file the pictures of a run are, from 1 on.
type placed struct {
	run, entries, count int64
	hashes              [][]catalog.SHA256 // of each file
	file                map[catalog.SHA256]int
}

// shown is a collection, and one tape of it or 0, by their numbers in the catalog.
type shown struct{ collection, tape int64 }

// placedTapes is of how many tapes the service remembers where the pictures are. For 200,000
// pictures that takes about 20 MB.
const placedTapes = 3

// place puts the pictures into files in the order in which a view shows them, so that one
// screen needs one file and not one of each folder.
func (v *View) place(ctx context.Context) (*placed, error) {
	s, of := v.s, shown{collection: v.c.Row}
	if v.tape != nil {
		of.tape = v.tape.Row
	}
	s.placing.Lock()
	defer s.placing.Unlock()
	if p := s.placed[of]; p != nil && p.run == v.last.Run && p.entries == v.last.Entries && p.count == v.count {
		return p, nil
	}
	type picture struct {
		key  string
		hash catalog.SHA256
	}
	var all []picture
	err := v.pictures(ctx, func(p catalog.TitledPicture) {
		all = append(all, picture{summary.TitleOrder(p.Title), p.Hash})
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(all, func(a, b picture) int { return strings.Compare(a.key, b.key) })
	p := &placed{run: v.last.Run, entries: v.last.Entries, count: v.count, file: make(map[catalog.SHA256]int, len(all))}
	for _, one := range all {
		if p.file[one.hash] != 0 {
			continue
		}
		if n := len(p.hashes); n == 0 || len(p.hashes[n-1]) == summary.PicturesInFile {
			p.hashes = append(p.hashes, nil)
		}
		last := len(p.hashes) - 1
		p.hashes[last] = append(p.hashes[last], one.hash)
		p.file[one.hash] = last + 1
	}
	if s.placed[of] == nil && of.tape != 0 {
		if s.placedT = append(s.placedT, of); len(s.placedT) > placedTapes {
			delete(s.placed, s.placedT[0])
			s.placedT = s.placedT[1:]
		}
	}
	s.placed[of] = p
	return p, nil
}

// pictures calls each for the pictures of the entries that the view shows.
func (v *View) pictures(ctx context.Context, each func(catalog.TitledPicture)) error {
	if v.tape == nil {
		return v.s.Catalog.PicturesOfRun(ctx, v.c.Row, v.last.Run, each)
	}
	for after := ""; ; {
		some, err := v.entries(ctx, after, viewedAtOnce)
		if err != nil {
			return err
		}
		for _, e := range some {
			if after = e.Path; e.PictureHash != nil {
				each(catalog.TitledPicture{Path: e.Path, Title: e.Title, Hash: *e.PictureHash})
			}
		}
		if len(some) < viewedAtOnce {
			return nil
		}
	}
}

// Entry returns the entry for a path of the collection as the catalog writes it, and the summary
// that it belongs to, or nil for both.
func (s *Service) Entry(ctx context.Context, id, path string) (*catalog.SummaryEntry, *catalog.Summary, error) {
	c, last, err := s.summarized(ctx, id)
	if last == nil || err != nil {
		return nil, nil, err
	}
	e, err := s.Catalog.SummaryEntry(ctx, c.Row, path)
	if e == nil || err != nil {
		return nil, nil, err
	}
	return e, last, nil
}

// Versions returns the entries of a collection with a group, in no order.
func (s *Service) Versions(ctx context.Context, id, group string, limit int) ([]catalog.SummaryEntry, error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.Catalog.SummaryVersions(ctx, c.Row, group, limit)
}

// PictureTags returns which of some pictures of a collection are there, with a tag for each
// that is another one for another picture.
func (s *Service) PictureTags(ctx context.Context, id string, hashes []catalog.SHA256) (map[catalog.SHA256]string, error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil || s.Pictures == nil {
		return nil, err
	}
	return s.Pictures.Store.Tags(ctx, c.Row, hashes)
}

// Picture returns a small picture with its tag, or nil if it is not there.
func (s *Service) Picture(ctx context.Context, id string, hash catalog.SHA256) (content []byte, tag string, err error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil || s.Pictures == nil {
		return nil, "", err
	}
	return s.Pictures.Store.Picture(ctx, c.Row, hash)
}
