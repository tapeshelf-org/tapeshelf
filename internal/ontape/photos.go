package ontape

import (
	"archive/zip"
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/media"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file writes what only a tape with photos has: the previews, and a page that shows
// them in any browser. "Tapes with photos" in docs/tape-format.md says what each file is.
//
// All of it comes after the rest of the description, which is complete by then. So whatever
// goes wrong here costs previews and nothing else.
//
// The pictures are never written a second time, because a tape does not get the space of a
// replaced file back: each Write adds files with the pictures that are new, and lists those
// that are there already. It finds them in the list on the tape itself, so it does not matter
// whether tapeshelf still has them. Everything that is small is written anew.
//
// The files in the folder photos and the zip files get a name that no file had before. They
// count when tape.json lists them, so they need no ".new", and tidy deletes the others.

// Names. previews.zip is followed by previews-2.zip.
const (
	photosKind    = "photos" // of a collection
	pageFile      = "index.html"
	previewsFile  = "previews.csv.zst"
	photosFolder  = "photos/"
	pictureEnding = ".jpg" // in a zip file, after the hash of the photo
)

var (
	zipName    = regexp.MustCompile(`^previews(?:-([1-9][0-9]{0,8}))?\.zip$`)
	photosName = regexp.MustCompile(`^photos/(?:page-[0-9a-f]+\.(?:css|js)|(?:list|pictures)-([0-9]{4,9})\.js)$`)
)

func zipFile(n int64) string {
	if n == 1 {
		return "previews.zip"
	}
	return fmt.Sprintf("previews-%d.zip", n)
}
func picturesFile(n int64) string { return fmt.Sprintf(photosFolder+"pictures-%04d.js", n) }
func listFile(n int64) string     { return fmt.Sprintf(photosFolder+"list-%04d.js", n) }

// ofPhotos says whether a file of the folder is one of those in this file, and returns its
// number, or 0.
func ofPhotos(name string) (number int64, yes bool) {
	if name == pageFile || name == previewsFile {
		return 0, true
	}
	for _, pattern := range []*regexp.Regexp{zipName, photosName} {
		if m := pattern.FindStringSubmatch(name); m != nil {
			number, _ = strconv.ParseInt(m[1], 10, 64)
			if pattern == zipName {
				number = max(number, 1)
			}
			return number, true
		}
	}
	return 0, false
}

// These limits are variables for the tests.
var (
	// maxPictures is the size of a script with pictures. A page loads a whole one, also if it
	// needs only a few of them; and each is a file for which the tape may have to wind.
	maxPictures int64 = 3 << 20
	// maxZipped and maxZipBytes keep a zip file so small that every program can read it,
	// also one that does not know ZIP64, and that writing it needs little memory.
	maxZipped         = 50_000
	maxZipBytes int64 = 2e9
	// maxListed is how many photos one script with names has.
	maxListed = 5000
)

// Photos is what a Writer needs for tapes with photos.
type Photos struct {
	Log *slog.Logger
	// Previews are those that tapeshelf has. nil means none.
	Previews Previews
	// Page writes the page, and Assets are its scripts and its style sheet. Their names have
	// no folder, and begin with "page-" and something that changes with their content.
	Page   func(io.Writer, Page) error
	Assets map[string][]byte
}

// Previews finds the previews of a collection by its id.
type Previews interface {
	Of(ctx context.Context, collection string) (CollectionPreviews, error)
}

// CollectionPreviews are the previews of one collection.
type CollectionPreviews interface {
	// Known returns the size of the preview of some contents, or why there is none.
	Known(context.Context, []catalog.SHA256) (map[catalog.SHA256]Preview, error)
	// JPEG returns the preview, or nil if there is none any more.
	JPEG(context.Context, catalog.SHA256) ([]byte, error)
}

// Preview is what is known of a preview. Bytes is 0 if there is none.
type Preview struct {
	Bytes   int64
	Missing Missing
}

// Missing says why a tape has no preview of a photo, as previews.csv.zst has it.
type Missing string

const (
	// NotMade means that nobody had made one when the tape was written. That can change until
	// something is added to the tape.
	NotMade Missing = "not_made"
	// Unreadable means that none can be made of the file.
	Unreadable Missing = "unreadable"
	// Elsewhere means that only another tape has it.
	Elsewhere Missing = "elsewhere"
	// NoRoom means that the tape was too full.
	NoRoom Missing = "no_room"
)

// PhotoCount is how many photos and videos a tape has.
type PhotoCount struct {
	Files    int64 `json:"files"`    // also those that are there only with the name of a duplicate
	Previews int64 `json:"previews"` // how many of them have a preview
}

// Page is what index.html shows besides the photos, which are in scripts.
type Page struct {
	Info
	// Months begin with the newest one, as the photos in the scripts.
	Months []PhotoMonth
	// Lists are the numbers of the scripts with the photos.
	Lists []PhotoList
	// Missing is how many photos have no preview, by the reason.
	Missing map[Missing]int64
	// Style and Script are the addresses of the assets, and Folder is where the scripts are.
	Style, Script, Folder string
}

// PhotoMonth are the photos of a month.
type PhotoMonth struct {
	Month          string // such as 2019-12
	Files, Missing int64
}

// PhotoList is a script with some of the photos.
type PhotoList struct {
	Number int64
	First  int64 // the number of its first photo, from 0 on
}

// photo is a photo or a video on the tape.
type photo struct {
	path    string
	sha256  catalog.SHA256
	size    int64
	taken   int64 // what a clock on the wall showed, as Unix seconds in UTC
	seconds int64 // the length of a video
	kind    Kind
	file    string // on the tape
	inside  string // the name in it, if it is a pack
}

// held is where a tape has the preview of a content.
type held struct {
	zip, pictures int64 // the numbers of the files, or 0
	index         int64 // in the script with the pictures
	missing       Missing
}

// photoWork is the work for one Write.
type photoWork struct {
	*Photos
	w          *Writer
	v          tape.Volume
	collection string
	before     *Folder         // what the tape says until now, or nil
	carry      []File          // of it, what is listed in this file
	names      map[string]bool // everything of it that is on the tape, listed or not
	parts      map[string]bool // the files in parts of which there was one

	// The photos on the tape are in a temporary file, because there can be hundreds of
	// thousands.
	temp   *os.File
	out    *bufio.Writer
	length int64
	order  []entry
	text   int64 // about what they take in the lists
	batch  []photo
	owner  int64 // the collection of batch in the catalog

	held map[catalog.SHA256]held
	next int64 // the number of the next file in the folder photos
	zips int64 // the number of the last zip file
}

// entry is a photo in the temporary file.
type entry struct {
	taken, at int64
	length    int32
}

// newPhotos returns nil if the tape is none with photos. Otherwise its files stay listed
// until there are newer ones.
func (w *Writer) newPhotos(ctx context.Context, v tape.Volume, t library.Tape, c Collection) (*photoWork, error) {
	if w.Photos == nil || c.Kind != photosKind {
		return nil, nil
	}
	p := &photoWork{Photos: w.Photos, w: w, v: v, collection: c.ID, held: map[catalog.SHA256]held{},
		names: map[string]bool{}, parts: map[string]bool{}}
	before, err := Open(ctx, v)
	if err != nil && (final(ctx, err) || !errors.Is(err, ErrNone) && !errors.Is(err, ErrDamaged)) {
		return nil, err
	}
	if before != nil && before.VolumeUUID == t.UUID {
		for _, f := range before.Files {
			if _, ok := ofPhotos(f.Name); ok && before.names[f.Name] == f.Name {
				p.carry = append(p.carry, f)
			}
		}
		p.before = before
	}
	if p.temp, err = tempFile(w.TempDir); err != nil {
		return nil, err
	}
	p.out = bufio.NewWriter(p.temp)
	return p, nil
}

func (p *photoWork) close() {
	if p != nil {
		p.temp.Close()
	}
}

// note keeps a path of the tape if it is a photo or a video. p may be nil.
func (p *photoWork) note(ctx context.Context, c catalog.TapePath, l *Line) error {
	// The page shows every photo once: where it was last, in the newest version that the tape
	// has, and without the other parts of a video that is larger than a tape.
	if p == nil || l.Outdated || c.File.NAS == catalog.Moved || media.KindOf(l.Path) == media.Other || c.Version().SHA256 == nil {
		return nil
	}
	if l.Length != l.Size {
		if p.parts[l.Path] {
			return nil
		}
		p.parts[l.Path] = true
	}
	one := photo{path: l.Path, sha256: *c.Version().SHA256, size: l.Size, taken: onTheWall(l.Modified.Local()), kind: l.Kind, file: l.Name}
	switch {
	case l.Kind == Part:
	case c.Location.Pack != 0:
		one.kind, one.inside = Packed, cmp.Or(l.WrittenAs, l.Path)
	case l.Kind == Same && l.Length != l.Size:
		one.kind = Part
	default:
		one.kind = Whole
	}
	p.owner = c.File.Collection
	p.batch = append(p.batch, one)
	if len(p.batch) < 500 {
		return nil
	}
	return p.flush(ctx)
}

// onTheWall returns what a clock shows at a moment, as Unix seconds of the same digits in
// UTC. The details of a photo have such times.
func onTheWall(at time.Time) int64 {
	_, offset := at.Zone()
	return at.Unix() + int64(offset)
}

// flush puts the photos that were added into the temporary file, with what is known of
// them. Where they were taken stays at home: nobody on this way looks at it.
func (p *photoWork) flush(ctx context.Context) error {
	if len(p.batch) == 0 {
		return nil
	}
	hashes := make([]catalog.SHA256, len(p.batch))
	for i := range p.batch {
		hashes[i] = p.batch[i].sha256
	}
	details, err := p.w.Catalog.PhotoDetailsByHash(ctx, p.owner, hashes)
	if err != nil {
		return err
	}
	for _, one := range p.batch {
		if d, ok := details[one.sha256]; ok {
			one.taken, one.seconds = d.Taken.Unix(), d.Seconds()
		}
		content := one.encode()
		p.order = append(p.order, entry{one.taken, p.length, int32(len(content))})
		p.length += int64(len(content))
		p.text += 200 + 2*int64(len(one.path)) + int64(len(one.file)+len(one.inside))
		if _, err := p.out.Write(content); err != nil {
			return err
		}
	}
	p.batch = p.batch[:0]
	return nil
}

func (p *photo) encode() []byte {
	b := append([]byte(nil), p.sha256[:]...)
	for _, n := range []int64{p.size, p.taken, p.seconds} {
		b = binary.AppendVarint(b, n)
	}
	for _, text := range []string{p.path, string(p.kind), p.file, p.inside} {
		b = append(binary.AppendUvarint(b, uint64(len(text))), text...)
	}
	return b
}

func decodePhoto(b []byte) (p photo) {
	b = b[copy(p.sha256[:], b):]
	for _, to := range []*int64{&p.size, &p.taken, &p.seconds} {
		n, length := binary.Varint(b)
		*to, b = n, b[length:]
	}
	var kind string
	for _, to := range []*string{&p.path, &kind, &p.file, &p.inside} {
		n, length := binary.Uvarint(b)
		*to, b = string(b[length:][:n]), b[length+int(n):]
	}
	p.kind = Kind(kind)
	return p
}

// each calls do for every photo, the newest first.
func (p *photoWork) each(ctx context.Context, do func(photo) error) error {
	return p.some(ctx, p.order, do)
}

func (p *photoWork) some(ctx context.Context, entries []entry, do func(photo) error) error {
	var content []byte
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		content = slices.Grow(content[:0], int(e.length))[:e.length]
		if _, err := p.temp.ReadAt(content, e.at); err != nil {
			return err
		}
		if err := do(decodePhoto(content)); err != nil {
			return err
		}
	}
	return nil
}

// errNoRoom means that the tape has no room for even the page.
var errNoRoom = errors.New("the tape has no room for a page with photos")

// write puts the previews and the page on the tape and describes it again, with them. info
// and facts are what the tape says about itself already, and that stays so if this does not
// work. Only an error of the tape itself is one for the caller.
func (p *photoWork) write(ctx context.Context, info Info, facts *facts) (Info, error) {
	next, err := p.add(ctx, info, facts)
	if err == nil {
		// As in Write, the set is whole, whatever names it has.
		if err := finish(p.v, next.Files); err != nil && !errors.Is(err, tape.ErrNoSpace) {
			return Info{}, err
		}
		return next, nil
	}
	if final(ctx, err) || errors.Is(err, tape.ErrMedia) && !errors.Is(err, ErrDamaged) {
		return Info{}, err
	}
	p.Log.WarnContext(ctx, "a tape gets no new previews", "tape", info.Tape, "err", err)
	if err := removeUnfinished(p.v); err != nil && !errors.Is(err, tape.ErrNoSpace) {
		return Info{}, err
	}
	return info, nil
}

// add writes everything under its first name. The result is worth something only if there is
// no error.
func (p *photoWork) add(ctx context.Context, info Info, facts *facts) (Info, error) {
	if err := errors.Join(p.flush(ctx), p.out.Flush()); err != nil {
		return info, err
	}
	if len(p.order) == 0 {
		return info, nil
	}
	slices.SortFunc(p.order, func(a, b entry) int { return cmp.Or(cmp.Compare(b.taken, a.taken), cmp.Compare(b.at, a.at)) })

	next := info
	next.Files = slices.DeleteFunc(slices.Clone(info.Files), func(f File) bool { _, ok := ofPhotos(f.Name); return ok || f.Name == readmeFile })
	pictures, err := p.known(ctx)
	if err != nil {
		return info, err
	}
	added, err := p.writePictures(ctx, info.WrittenAt)
	if err != nil {
		return info, err
	}
	next.Files = append(append(next.Files, pictures...), added...)

	list, err := tempFile(p.w.TempDir)
	if err != nil {
		return info, err
	}
	defer list.Close()
	next.Photos = &PhotoCount{Files: int64(len(p.order))}
	missing, err := p.csv(ctx, list)
	if err != nil {
		return info, err
	}
	for _, n := range missing {
		next.Photos.Previews -= n
	}
	next.Photos.Previews += next.Photos.Files
	if p.unchanged(info, added, list) {
		return info, nil
	}
	csv, err := create(ctx, p.v, previewsFile, info.WrittenAt, func(out io.Writer) error { _, err := io.Copy(out, list); return err })
	if err != nil {
		return info, err
	}
	next.Files = append(next.Files, csv)

	page := Page{Info: next, Missing: missing, Folder: photosFolder}
	lists, err := p.writeLists(ctx, info.WrittenAt, &page)
	if err != nil {
		return info, err
	}
	next.Files = append(next.Files, lists...)
	assets, err := p.writeAssets(ctx, info.WrittenAt, &page)
	if err != nil {
		return info, err
	}
	next.Files = append(next.Files, assets...)
	index, err := create(ctx, p.v, pageFile, info.WrittenAt, func(out io.Writer) error { return p.Page(out, page) })
	if err != nil {
		return info, err
	}
	next.Files = append(next.Files, index)
	return next, p.w.describe(ctx, p.v, &next, facts)
}

// unchanged says whether the page on the tape shows the same already. That is so if a job
// describes a tape twice.
func (p *photoWork) unchanged(info Info, added []File, list io.ReadSeeker) bool {
	if p.before == nil || !p.before.whole() || len(added) > 0 || info.Content != p.before.Content || info.Collection != p.before.Collection || info.Tape != p.before.Tape {
		return false
	}
	names := namesOf(p.carry)
	for asset := range p.Assets {
		if !slices.Contains(names, photosFolder+asset) {
			return false
		}
	}
	sum := sha256.New()
	size, err := io.Copy(sum, list)
	_, seekErr := list.Seek(0, io.SeekStart)
	return errors.Join(err, seekErr) == nil && slices.Contains(p.carry, File{previewsFile, size, Hash(sum.Sum(nil))})
}

// known reads which previews the tape has, and returns the files with them. If the list is
// damaged, the previews are written again as far as tapeshelf has them.
func (p *photoWork) known(ctx context.Context) ([]File, error) {
	names := map[string]bool{}
	for _, f := range p.carry {
		names[f.Name] = true
	}
	// Also those that are in no description, after an interruption.
	for name := range p.names {
		if n, _ := ofPhotos(name); strings.HasPrefix(name, photosFolder) {
			p.next = max(p.next, n)
		} else {
			p.zips = max(p.zips, n)
		}
	}
	p.next++
	pictures := func(f File) bool { return strings.HasPrefix(f.Name, photosFolder+"pictures-") }
	zipped := func(f File) bool { return zipName.MatchString(f.Name) }
	if !names[previewsFile] {
		return filter(p.carry, zipped), nil
	}
	err := p.before.previews(ctx, func(hash catalog.SHA256, h held) {
		if h.zip > 0 && names[zipFile(h.zip)] && h.pictures > 0 && names[picturesFile(h.pictures)] {
			p.held[hash] = h
		}
	})
	if errors.Is(err, ErrDamaged) && !final(ctx, err) {
		p.Log.WarnContext(ctx, "the list of the previews on a tape is damaged, so they are written again", "tape", p.before.Tape, "err", err)
		p.held = map[catalog.SHA256]held{}
		// Nobody may have the pictures in a zip file any more, and it needs no list.
		return filter(p.carry, zipped), nil
	}
	if err != nil {
		return nil, err
	}
	return filter(p.carry, func(f File) bool { return zipped(f) || pictures(f) }), nil
}

func filter(files []File, keep func(File) bool) []File {
	return slices.DeleteFunc(slices.Clone(files), func(f File) bool { return !keep(f) })
}

// fresh is a preview that the tape does not have yet.
type fresh struct {
	sha256 catalog.SHA256
	bytes  int64
}

// choose returns the previews that are new and have room on the tape, in the order of the
// page.
func (p *photoWork) choose(ctx context.Context, previews CollectionPreviews) ([]fresh, error) {
	usage, err := p.v.Usage()
	if err != nil {
		return nil, err
	}
	// The rest is for the page, for README.txt and tape.json, which come once more, and for
	// an estimate that is not exact. If the tape ended here, all of this would be lost.
	room := usage.Free - usage.Capacity/1000 - p.text - 64<<10 - 400*int64(len(p.carry))
	for _, content := range p.Assets {
		room -= int64(len(content))
	}
	if room < 0 {
		return nil, errNoRoom
	}
	var chosen []fresh
	var batch []catalog.SHA256
	full := false
	look := func() error {
		found := map[catalog.SHA256]Preview{}
		if previews != nil && len(batch) > 0 {
			var err error
			if found, err = previews.Known(ctx, batch); err != nil {
				return err
			}
		}
		for _, hash := range batch {
			one := found[hash]
			if one.Bytes <= 0 {
				p.held[hash] = held{missing: cmp.Or(one.Missing, NotMade)}
				continue
			}
			// Once in the zip file with its names, and once as text in a script.
			need := one.Bytes + 300 + int64(base64.StdEncoding.EncodedLen(int(one.Bytes))) + 10
			if full = full || need > room; full {
				p.held[hash] = held{missing: NoRoom}
				continue
			}
			room -= need
			p.held[hash] = held{missing: NotMade}
			chosen = append(chosen, fresh{hash, one.Bytes})
		}
		batch = batch[:0]
		return nil
	}
	err = p.each(ctx, func(one photo) error {
		if _, ok := p.held[one.sha256]; ok {
			return nil
		}
		p.held[one.sha256] = held{missing: NotMade}
		if batch = append(batch, one.sha256); len(batch) < 500 {
			return nil
		}
		return look()
	})
	return chosen, errors.Join(err, look())
}

// writePictures writes the previews that are new, each twice: into a zip file for
// programs, and into a script for the page, which cannot read a zip file next to it.
func (p *photoWork) writePictures(ctx context.Context, at time.Time) (files []File, err error) {
	var previews CollectionPreviews
	if p.Previews != nil {
		if previews, err = p.Previews.Of(ctx, p.collection); err != nil {
			return nil, err
		}
	}
	chosen, err := p.choose(ctx, previews)
	if err != nil {
		return nil, err
	}
	// The scripts come last, because the rest of the page follows them, so that a drive reads
	// all of it without winding.
	for rest := chosen; len(rest) > 0; {
		p.zips++
		f, err := p.create(ctx, zipFile(p.zips), at, func(out io.Writer) error {
			z := zip.NewWriter(out)
			for count, size := 0, int64(0); len(rest) > 0 && count < maxZipped && size < maxZipBytes; rest = rest[1:] {
				content, err := p.picture(ctx, previews, rest[0])
				if err != nil {
					return err
				}
				if content == nil {
					continue
				}
				// The sizes are in front of the content, so it can also be read without the end
				// of the file.
				entry, err := z.CreateRaw(&zip.FileHeader{
					Name: Hash(rest[0].sha256).String() + pictureEnding, Method: zip.Store, Modified: at,
					CRC32: crc32.ChecksumIEEE(content), CompressedSize64: uint64(len(content)), UncompressedSize64: uint64(len(content)),
				})
				if err == nil {
					_, err = entry.Write(content)
				}
				if err != nil {
					return err
				}
				p.held[rest[0].sha256] = held{zip: p.zips, missing: NotMade}
				count, size = count+1, size+int64(len(content))
			}
			return z.Close()
		})
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	chosen = slices.DeleteFunc(chosen, func(f fresh) bool { return p.held[f.sha256].zip == 0 })
	for rest := chosen; len(rest) > 0; {
		number := p.next
		p.next++
		f, err := p.create(ctx, picturesFile(number), at, func(out io.Writer) error {
			if _, err := fmt.Fprintf(out, "tapeshelf.pictures(%d, [", number); err != nil {
				return err
			}
			before := ""
			for index, size := int64(0), int64(0); len(rest) > 0 && size < maxPictures; rest = rest[1:] {
				content, err := p.picture(ctx, previews, rest[0])
				if err != nil {
					return err
				}
				if content == nil {
					continue
				}
				n, err := io.WriteString(out, before+`"`+base64.StdEncoding.EncodeToString(content)+`"`)
				if err != nil {
					return err
				}
				p.held[rest[0].sha256] = held{zip: p.held[rest[0].sha256].zip, pictures: number, index: index}
				before, index, size = ",\n", index+1, size+int64(n)
			}
			_, err := io.WriteString(out, "]);\n")
			return err
		})
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

// picture returns a preview that was chosen, or nil if it was deleted meanwhile, or another
// one was made that may need more room.
func (p *photoWork) picture(ctx context.Context, previews CollectionPreviews, f fresh) ([]byte, error) {
	content, err := previews.JPEG(ctx, f.sha256)
	if err != nil || len(content) == 0 || int64(len(content)) > f.bytes {
		return nil, err
	}
	return content, nil
}

// previewColumns are the header of previews.csv.zst. As in the manifest, only the name is in
// quotation marks, and a new column comes at the end.
var previewColumns = []string{"sha256", "preview", "pictures", "picture", "missing", "taken", "escaped", "path"}

// csv writes the list of the previews, from its beginning on, and returns how many are
// missing.
func (p *photoWork) csv(ctx context.Context, out *os.File) (map[Missing]int64, error) {
	z, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer z.Close() // a second time is no error
	missing := map[Missing]int64{}
	if _, err := io.WriteString(z, strings.Join(previewColumns, ",")+"\n"); err != nil {
		return nil, err
	}
	err = p.each(ctx, func(one photo) error {
		h := p.held[one.sha256]
		var zipped, pictures, index string
		if h.pictures > 0 {
			zipped, pictures, index, h.missing = zipFile(h.zip), picturesFile(h.pictures), strconv.FormatInt(h.index, 10), ""
		} else {
			missing[h.missing]++
		}
		name, escaped := one.path, "0"
		if odd(name) {
			name, escaped = escape(name), "1"
		}
		_, err := fmt.Fprintf(z, "%s,%s,%s,%s,%s,%s,%s,\"%s\"\n", Hash(one.sha256), zipped, pictures, index, h.missing,
			time.Unix(one.taken, 0).UTC().Format(wallClock), escaped, name)
		return err
	})
	if err := errors.Join(err, z.Close()); err != nil {
		return nil, err
	}
	_, err = out.Seek(0, io.SeekStart)
	return missing, err
}

// wallClock is how a time is written that has no time zone.
const wallClock = "2006-01-02T15:04:05"

// previews reads the list of the previews, as far as it says where they are. The tape is
// foreign input, as everywhere in this package.
func (f *Folder) previews(ctx context.Context, each func(catalog.SHA256, held)) error {
	return f.file(ctx, previewsFile, func(in io.Reader) error {
		z, err := zstd.NewReader(in, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxWindow))
		if err != nil {
			return damaged(previewsFile, err)
		}
		defer z.Close()
		scanner := bufio.NewScanner(z)
		scanner.Buffer(make([]byte, 1<<16), maxLine)
		var fields []string
		var places []int
		most := int64(0)
		if f.Photos != nil {
			most = f.Photos.Files
		}
		for n := int64(0); scanner.Scan(); n++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if fields, err = split(scanner.Text(), fields[:0]); err != nil || n > most {
				return damaged(previewsFile, cmp.Or(err, errors.New("it has too many lines")))
			}
			if n == 0 {
				for _, column := range previewColumns[:4] {
					places = append(places, slices.Index(fields, column))
				}
				if slices.Contains(places, -1) {
					return damaged(previewsFile, errors.New("a column is missing"))
				}
				continue
			}
			if slices.Max(places) >= len(fields) {
				return damaged(previewsFile, fmt.Errorf("line %d is too short", n))
			}
			zipped, pictures := fields[places[1]], fields[places[2]]
			if zipped == "" || pictures == "" {
				continue
			}
			var hash Hash
			var h held
			err := hash.UnmarshalText([]byte(fields[places[0]]))
			h.zip, _ = ofPhotos(zipped)
			h.pictures, _ = ofPhotos(pictures)
			var indexErr error
			h.index, indexErr = strconv.ParseInt(fields[places[3]], 10, 32)
			if err := errors.Join(err, indexErr); err != nil || h.index < 0 {
				return damaged(previewsFile, fmt.Errorf("line %d: %w", n, cmp.Or(err, errors.New("a number below 0"))))
			}
			each(catalog.SHA256(hash), h)
		}
		if err := scanner.Err(); err != nil {
			return damaged(previewsFile, err)
		}
		return nil
	})
}

// writeLists writes the photos for the page, without their pictures, and counts them by
// month.
func (p *photoWork) writeLists(ctx context.Context, at time.Time, page *Page) (files []File, err error) {
	first := int64(0)
	for entries := range slices.Chunk(p.order, maxListed) {
		number := p.next
		p.next++
		f, err := p.create(ctx, listFile(number), at, func(out io.Writer) error {
			before := fmt.Sprintf("tapeshelf.photos(%d, [", number)
			err := p.some(ctx, entries, func(one photo) error {
				h := p.held[one.sha256]
				month := time.Unix(one.taken, 0).UTC().Format("2006-01")
				if n := len(page.Months); n == 0 || page.Months[n-1].Month != month {
					page.Months = append(page.Months, PhotoMonth{Month: month})
				}
				m := &page.Months[len(page.Months)-1]
				m.Files++
				if h.pictures == 0 {
					m.Missing++
				}
				row, err := json.Marshal(one.row(h))
				if err != nil {
					return err
				}
				_, err = io.WriteString(out, before+string(row))
				before = ",\n"
				return err
			})
			if err != nil {
				return err
			}
			_, err = io.WriteString(out, "]);\n")
			return err
		})
		if err != nil {
			return nil, err
		}
		files, page.Lists = append(files, f), append(page.Lists, PhotoList{Number: number, First: first})
		first += int64(len(entries))
	}
	return files, nil
}

// row is a photo in a script. "The page" in docs/tape-format.md has the places. A name that
// is not UTF-8 is shown with a sign for each wrong byte; the manifest has the right one.
func (p *photo) row(h held) []any {
	row := []any{p.path, p.size, time.Unix(p.taken, 0).UTC().Format(wallClock), p.seconds, h.pictures, h.index, h.missing}
	if p.kind != Whole || p.file != p.path {
		row = append(row, p.kind, p.file, p.inside)
	}
	return row
}

// writeAssets returns the scripts and the style sheet of the page, and writes those that the
// tape does not have.
func (p *photoWork) writeAssets(ctx context.Context, at time.Time, page *Page) (files []File, err error) {
	for _, name := range slices.Sorted(maps.Keys(p.Assets)) {
		full := photosFolder + name
		if _, ok := ofPhotos(full); !ok {
			return nil, fmt.Errorf("%q is no name for a part of the page", name)
		}
		if path.Ext(name) == ".css" {
			page.Style = full
		} else {
			page.Script = full
		}
		if i := slices.IndexFunc(p.carry, func(f File) bool { return f.Name == full }); i >= 0 {
			files = append(files, p.carry[i])
			continue
		}
		f, err := p.create(ctx, full, at, func(out io.Writer) error { _, err := out.Write(p.Assets[name]); return err })
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

// see notes what the tape has of the files with photos. p may be nil.
func (p *photoWork) see(files []tape.File) {
	if p == nil {
		return
	}
	for _, f := range files {
		name, ok := strings.CutPrefix(f.Path, folder)
		if _, ours := ofPhotos(name); ok && ours {
			p.names[name] = true
		}
	}
}

// create writes a file with a name that is new, so it has that at once.
func (p *photoWork) create(ctx context.Context, name string, at time.Time, write func(io.Writer) error) (File, error) {
	p.names[name] = true
	return createAs(ctx, p.v, name, "", at, func(out io.Writer) error {
		// Each call is a way into the kernel and back, and a drive wants to be fed.
		buffered := bufio.NewWriterSize(out, 1<<18)
		return errors.Join(write(buffered), buffered.Flush())
	})
}

// removeUnlisted deletes the files that are in no description any more: those that newer
// ones have replaced, and those of a Write that was interrupted or had no room.
func (p *photoWork) removeUnlisted(listed []File) error {
	keep := namesOf(listed)
	for _, name := range slices.Sorted(maps.Keys(p.names)) {
		if slices.Contains(keep, name) {
			continue
		}
		if err := p.v.Remove(folder + name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
