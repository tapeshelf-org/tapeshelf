package ontape

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file writes what the exporter of a collection has said about the files of a tape: the
// entries, and a page that shows them in any browser. "Tapes with a summary" in
// docs/tape-format.md says what each file is.
//
// As with the photos, all of it comes after a description without it is complete. So whatever
// goes wrong here, the tape keeps the summary that it had before, or has none.
//
// The files with pictures are never written a second time. Each Write adds one with the
// pictures that are new. Which ones the tape has is in a list on the tape itself, so a picture
// also counts whose entry was gone for a while. Everything else is first written to the disk:
// nothing that is the same as on the tape takes its room again, and an error of the database
// costs the tape nothing.

// Names.
const (
	entriesFile   = "summary.jsonl.zst"
	summaryFolder = "summary/"
	// pictureList says in which file a picture is. No view can have a file of this name,
	// because docs/exporters.md keeps everything that begins with "pictures-" for tapeshelf.
	pictureList = summaryFolder + "pictures-list.csv"

	// SummaryPage is the address of the page in the folder.
	SummaryPage = summaryFolder + summary.ViewIndex
)

var picturesName = regexp.MustCompile(`^pictures-([0-9]{3,9})\.js$`)

// ofSummary says whether a file of the folder is one of those in this file.
func ofSummary(name string) bool {
	return name == entriesFile || strings.HasPrefix(name, summaryFolder)
}

// pictureNumber returns the number of a file with pictures, or 0.
func pictureNumber(name string) int {
	number := 0
	if m := picturesName.FindStringSubmatch(strings.TrimPrefix(name, summaryFolder)); m != nil && strings.HasPrefix(name, summaryFolder) {
		number, _ = strconv.Atoi(m[1])
	}
	return number
}

// Summaries is what a Writer needs for the summaries of collections.
type Summaries struct {
	Log *slog.Logger
	// Of returns the one of a collection for a tape, or nil if the collection has no entries.
	// An error of it or of what it returns with catalog.ErrOtherRun means that there are newer
	// entries by now, and then it is asked again.
	Of func(ctx context.Context, collection string, t library.Tape) (*Summary, error)
}

// Summary is what is known about the files of one tape.
type Summary struct {
	// Header is for the page. Its Tape is this one.
	Header summary.ViewHeader
	// View has the files of the page, except for those with the data. OwnView says that the
	// exporter has brought them. It is foreign content, so it is written as it is.
	View    map[string][]byte
	OwnView bool
	// Ended means that the collection has no exporter any more. A tape that has a summary
	// keeps it then.
	Ended bool
	// Entries returns the entries that come after a path and of which the tape has content,
	// and fewer than limit at the end.
	Entries func(ctx context.Context, after string, limit int) ([]SummaryEntry, error)
	// Pictures returns the sizes of those pictures that there are, and JPEG returns one, or nil.
	Pictures func(context.Context, []catalog.SHA256) (map[catalog.SHA256]int64, error)
	JPEG     func(context.Context, catalog.SHA256) ([]byte, error)
}

// SummaryEntry is an entry. Nothing in ViewEntry says where its picture is.
type SummaryEntry struct {
	summary.ViewEntry
	// Hash is that of the picture as the exporter sent it, or nil.
	Hash *catalog.SHA256
}

// SummaryInfo says what summary a tape has.
type SummaryInfo struct {
	Exporter        string    `json:"exporter"`
	ExporterVersion string    `json:"exporter_version"`
	GeneratedAt     time.Time `json:"generated_at"`
	Entries         int64     `json:"entries"`
	Pictures        int64     `json:"pictures"` // how many of them have one on the tape
	OwnView         bool      `json:"own_view"` // the exporter has made the page
}

// entriesAtOnce is how many entries are in memory. It is a variable for the tests.
var entriesAtOnce = 500

// maxPicturesListed is far more than a tape can have pictures. One collection has at most 200,000
// entries.
const maxPicturesListed = 2_000_000

// errNoRoomForSummary means that the tape has no room for even the entries.
var errNoRoomForSummary = errors.New("the tape has no room for a summary")

// summaryWork is the work for one Write.
type summaryWork struct {
	*Summaries
	w     *Writer
	v     tape.Volume
	at    time.Time
	old   []File         // that the tape has, as far as they are there
	files []File         // those of them with pictures, and the new ones
	held  map[string]int // the number of the file with a picture, by its id
	last  int            // the number of the last of these files
	// The files that were only made so far.
	made []made
}

// made is a file that is still on the disk, or in memory.
type made struct {
	File
	from io.ReadSeeker
}

// carried returns the files of a summary that the tape has from before.
func (f *Folder) carried(of func(string) bool) (files []File) {
	if f == nil {
		return nil
	}
	for _, file := range f.Files {
		if of(file.Name) && f.names[file.Name] == file.Name {
			files = append(files, file)
		}
	}
	return files
}

// addSummary puts the summary on the tape and describes it again, with it. info and facts are
// what the tape says about itself already, and that stays so if this does not work. full means
// that the tape takes no more changes. Only an error of the tape itself is one for the caller.
func (w *Writer) addSummary(ctx context.Context, v tape.Volume, t library.Tape, before *Folder, info Info, facts *facts) (_ Info, full bool, err error) {
	if w.Summaries == nil {
		return info, false, nil
	}
	s := &summaryWork{Summaries: w.Summaries, w: w, v: v, at: info.WrittenAt, old: before.carried(ofSummary)}
	defer s.drop()
	next, err := s.add(ctx, t, before, info, facts)
	if err == nil && slices.Equal(next.Files, info.Files) {
		// Pictures can have been written for entries that nobody has any more.
		if err := removeUnfinished(ctx, v); err != nil && !errors.Is(err, tape.ErrNoSpace) {
			return Info{}, false, err
		}
		return info, false, nil
	}
	if err == nil {
		// As in Write, the set is whole, whatever names it has.
		if err = finish(ctx, v, next.Files); err != nil && !errors.Is(err, tape.ErrNoSpace) {
			return Info{}, false, err
		}
		return next, err != nil, nil
	}
	if final(ctx, err) || errors.Is(err, tape.ErrMedia) && !errors.Is(err, ErrDamaged) {
		return Info{}, false, err
	}
	s.Log.WarnContext(ctx, "a tape gets no new summary", "tape", info.Tape, "err", err)
	if err := removeUnfinished(ctx, v); err != nil && !errors.Is(err, tape.ErrNoSpace) {
		return Info{}, false, err
	}
	return info, false, nil
}

// drop deletes what is on the disk.
func (s *summaryWork) drop() {
	for _, m := range s.made {
		if f, ok := m.from.(*os.File); ok {
			f.Close()
		}
	}
	s.made = nil
}

// add writes everything under its first name. The result is worth something only if there is
// no error.
func (s *summaryWork) add(ctx context.Context, t library.Tape, before *Folder, info Info, facts *facts) (Info, error) {
	if err := s.known(ctx, before); err != nil {
		return info, err
	}
	var next Info
	var err error
	// An exporter can give a new answer in the middle of this, but not all the time.
	for range 3 {
		var of *Summary
		if of, err = s.Of(ctx, info.Collection.ID, t); err == nil {
			if of == nil || of.Ended && len(s.old) > 0 {
				return info, nil
			}
			next, err = s.put(ctx, of, info, facts)
		}
		if !errors.Is(err, catalog.ErrOtherRun) {
			break
		}
	}
	return next, err
}

// known reads which pictures the tape has.
func (s *summaryWork) known(ctx context.Context, before *Folder) error {
	s.held = map[string]int{}
	listed := false
	for _, f := range s.old {
		if n := pictureNumber(f.Name); n > 0 {
			s.files, s.last = append(s.files, f), max(s.last, n)
		}
		listed = listed || f.Name == pictureList
	}
	if len(s.files) == 0 {
		return nil
	}
	err := error(damaged(pictureList, errors.New("it is missing")))
	if listed {
		err = before.file(ctx, pictureList, func(in io.Reader) error { return s.readList(in) })
	}
	if errors.Is(err, ErrDamaged) && !final(ctx, err) {
		s.Log.WarnContext(ctx, "the list of the pictures on a tape is damaged, so they are written again", "tape", before.Tape, "err", err)
		s.files, s.held = nil, map[string]int{}
		return nil
	}
	return err
}

// readList reads the list of the pictures. The tape is foreign input, as everywhere in this
// package. What it says counts only for files that are there.
func (s *summaryWork) readList(in io.Reader) error {
	lines := bufio.NewScanner(in)
	for n := 0; lines.Scan(); n++ {
		id, file, ok := strings.Cut(lines.Text(), ",")
		if n == 0 {
			if !ok || id != "id" || file != "file" {
				return damaged(pictureList, errors.New("it has another header"))
			}
			continue
		}
		if !ok || n > maxPicturesListed {
			return damaged(pictureList, fmt.Errorf("line %d is wrong", n))
		}
		if slices.ContainsFunc(s.files, func(f File) bool { return f.Name == summaryFolder+file }) {
			s.held[id] = pictureNumber(summaryFolder + file)
		}
	}
	if err := lines.Err(); err != nil {
		return damaged(pictureList, err)
	}
	return nil
}

// put makes all files for a summary and writes those that the tape does not have.
func (s *summaryWork) put(ctx context.Context, of *Summary, info Info, facts *facts) (Info, error) {
	s.drop()
	for name := range of.View {
		if folded := strings.ToLower(name); !summary.IsViewFile(name) || folded == summary.ViewData || strings.HasPrefix(folded, "pictures-") {
			return info, fmt.Errorf("a file of the page has the name %q", name)
		}
	}
	found, err := s.look(ctx, of)
	if err != nil || found.entries == 0 && len(s.old) == 0 {
		return info, err
	}
	if err := s.writePictures(ctx, of, found); err != nil {
		return info, err
	}
	next := info
	next.Summary = &SummaryInfo{
		Exporter: of.Header.Exporter.Name, ExporterVersion: of.Header.Exporter.Version, GeneratedAt: of.Header.GeneratedAt.UTC(), OwnView: of.OwnView,
	}
	if err := s.make(ctx, of, next.Summary); err != nil {
		return info, err
	}
	size := int64(0)
	for _, m := range s.made {
		if !slices.Contains(s.old, m.File) {
			size += m.Size
		}
	}
	if room, err := s.room(); err != nil || size > room {
		return info, cmp.Or(err, errNoRoomForSummary)
	}
	next.Files = slices.DeleteFunc(slices.Clone(info.Files), func(f File) bool { return ofSummary(f.Name) || f.Name == readmeFile })
	next.Files = append(next.Files, s.files...)
	for _, m := range s.made {
		next.Files = append(next.Files, m.File)
		if slices.Contains(s.old, m.File) {
			continue // it keeps its place
		}
		if _, err := create(ctx, s.v, m.Name, s.at, func(out io.Writer) error { _, err := io.Copy(out, m.from); return err }); err != nil {
			return info, err
		}
	}
	if info.Summary != nil && *info.Summary == *next.Summary && sameFiles(s.old, next.Files) {
		return info, nil // a job has described the tape twice
	}
	return next, s.w.describe(ctx, s.v, &next, facts)
}

// sameFiles says whether a set has exactly these files of a summary.
func sameFiles(old, all []File) bool {
	left := slices.DeleteFunc(slices.Clone(all), func(f File) bool { return !ofSummary(f.Name) })
	return len(left) == len(old) && !slices.ContainsFunc(left, func(f File) bool { return !slices.Contains(old, f) })
}

// room is what the tape has for these files. The rest is for README.txt and tape.json, which
// come once more, and for an estimate that is not exact. If the tape ended here, all of this
// would be lost.
func (s *summaryWork) room() (int64, error) {
	usage, err := s.v.Usage()
	return usage.Free - usage.Capacity/1000 - 64<<10 - 400*int64(len(s.files)), err
}

// each calls do for every entry of the tape.
func (s *summaryWork) each(ctx context.Context, of *Summary) iter.Seq2[SummaryEntry, error] {
	return func(yield func(SummaryEntry, error) bool) {
		for after := ""; ; {
			some, err := of.Entries(ctx, after, entriesAtOnce)
			if err != nil {
				yield(SummaryEntry{}, err)
				return
			}
			for _, e := range some {
				after = e.Path
				if !yield(e, nil) {
					return
				}
			}
			if len(some) < entriesAtOnce {
				return
			}
		}
	}
}

// looked is what one pass through the entries finds.
type looked struct {
	entries, text int64 // how many there are, and about how many bytes their files have
	pictures      []titled
}

// titled is a picture that the tape does not have yet.
type titled struct {
	title string
	hash  catalog.SHA256
	bytes int64
}

func (s *summaryWork) look(ctx context.Context, of *Summary) (found looked, err error) {
	seen := map[string]bool{}
	for e, err := range s.each(ctx, of) {
		if err != nil {
			return found, err
		}
		found.entries++
		// Once in data.js and once in the list, where it is compressed. The rest is for where its
		// picture is.
		text, err := json.Marshal(e.ViewEntry)
		if err != nil {
			return found, err
		}
		found.text += int64(2*len(text)) + 200
		if e.Hash == nil {
			continue
		}
		if id := summary.PictureID(*e.Hash); s.held[id] == 0 && !seen[id] {
			seen[id] = true
			found.pictures = append(found.pictures, titled{title: summary.TitleOrder(e.Title), hash: *e.Hash})
		}
	}
	for _, content := range of.View {
		found.text += int64(len(content))
	}
	// As a view shows them, so that one screen needs few files.
	slices.SortStableFunc(found.pictures, func(a, b titled) int { return strings.Compare(a.title, b.title) })
	return found, nil
}

// writePictures writes the pictures that are new, as many as there is room for.
func (s *summaryWork) writePictures(ctx context.Context, of *Summary, found looked) error {
	room, err := s.room()
	if err != nil {
		return err
	}
	if room -= found.text; room < 0 {
		return errNoRoomForSummary
	}
	var chosen []titled
	for some := range slices.Chunk(found.pictures, entriesAtOnce) {
		hashes := make([]catalog.SHA256, len(some))
		for i := range some {
			hashes[i] = some[i].hash
		}
		sizes, err := of.Pictures(ctx, hashes)
		if err != nil {
			return err
		}
		for _, p := range some {
			p.bytes = sizes[p.hash]
			need := int64(base64.StdEncoding.EncodedLen(int(p.bytes))) + 100
			if p.bytes > 0 && need <= room {
				chosen, room = append(chosen, p), room-need
			}
		}
	}
	for some := range slices.Chunk(chosen, summary.PicturesInFile) {
		s.last++
		name := summary.PicturesFile(s.last)
		var written []string
		f, err := create(ctx, s.v, summaryFolder+name, s.at, func(out io.Writer) error {
			return summary.WriteViewPictures(out, name, func(yield func(summary.SmallPicture, error) bool) {
				for _, p := range some {
					jpeg, err := of.JPEG(ctx, p.hash)
					if err == nil && (len(jpeg) == 0 || int64(len(jpeg)) > p.bytes) {
						continue // it was deleted meanwhile, or is another one that may need more room
					}
					id := summary.PictureID(p.hash)
					if written = append(written, id); !yield(summary.SmallPicture{ID: id, JPEG: jpeg}, err) || err != nil {
						return
					}
				}
			})
		})
		if err != nil {
			return err
		}
		for _, id := range written {
			s.held[id] = s.last
		}
		s.files = append(s.files, f)
	}
	return nil
}

// make makes every file except for those with pictures, and counts the entries.
func (s *summaryWork) make(ctx context.Context, of *Summary, info *SummaryInfo) error {
	err := s.spool(entriesFile, func(out io.Writer) error {
		z, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
		if err != nil {
			return err
		}
		defer z.Close() // a second time is no error
		h := of.Header
		header := summary.Header{Exporter: h.Exporter, GeneratedAt: h.GeneratedAt, Entry: h.Entry, Fields: h.Fields, Collection: &h.Collection, Tape: h.Tape}
		return errors.Join(summary.WriteEntries(z, header, func(yield func(summary.Entry, error) bool) {
			for e, err := range s.each(ctx, of) {
				// Not the name in a bundle that nobody has any more.
				if e.Entry.Picture = ""; e.Hash != nil && s.held[summary.PictureID(*e.Hash)] > 0 {
					id := summary.PictureID(*e.Hash)
					e.Entry.Picture = summaryFolder + summary.PicturesFile(s.held[id]) + "#" + id
				}
				if !yield(e.Entry, err) {
					return
				}
			}
		}), z.Close())
	})
	if err != nil {
		return err
	}
	err = s.spool(summaryFolder+summary.ViewData, func(out io.Writer) error {
		info.Entries, info.Pictures = 0, 0
		return summary.WriteViewData(out, of.Header, func(yield func(summary.ViewEntry, error) bool) {
			for e, err := range s.each(ctx, of) {
				if err == nil {
					info.Entries++
				}
				if e.Hash != nil {
					id := summary.PictureID(*e.Hash)
					if n := s.held[id]; n > 0 {
						e.ViewEntry.Picture = &summary.ViewPicture{File: summary.PicturesFile(n), ID: id}
						info.Pictures++
					}
				}
				if !yield(e.ViewEntry, err) {
					return
				}
			}
		})
	})
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(of.View)) {
		s.made = append(s.made, inMemory(summaryFolder+name, of.View[name]))
	}
	if len(s.files) == 0 {
		return nil
	}
	return s.spool(pictureList, func(out io.Writer) error {
		if _, err := io.WriteString(out, "id,file\n"); err != nil {
			return err
		}
		for _, id := range slices.Sorted(maps.Keys(s.held)) {
			if _, err := fmt.Fprintf(out, "%s,%s\n", id, summary.PicturesFile(s.held[id])); err != nil {
				return err
			}
		}
		return nil
	})
}

func inMemory(name string, content []byte) made {
	return made{File{Name: name, Size: int64(len(content)), SHA256: sha256.Sum256(content)}, bytes.NewReader(content)}
}

// spool makes a file on the disk.
func (s *summaryWork) spool(name string, write func(io.Writer) error) error {
	temp, err := tempFile(s.w.TempDir)
	if err != nil {
		return err
	}
	m := made{File: File{Name: name}, from: temp}
	s.made = append(s.made, m) // so that drop closes it
	out := bufio.NewWriterSize(temp, 1<<18)
	if m.File, err = hashed(name, out, write); err != nil {
		return err
	}
	if err := out.Flush(); err != nil {
		return err
	}
	_, err = temp.Seek(0, io.SeekStart)
	s.made[len(s.made)-1] = m
	return err
}
