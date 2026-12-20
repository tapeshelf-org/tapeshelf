package preview

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// This file makes the pictures of the entries that exporters describe, and keeps them. The
// package collection/describing has what the exporters have sent and decides what is made.

// EntryPx is the longest side of the picture of an entry.
const EntryPx = 400

// maxEntryTries is how often a picture may fail. Once is not enough to be sure that it is to
// blame: a program is killed too when the computer has no memory left.
const maxEntryTries = 3

// EntryPicture makes a small JPEG from a picture that an exporter has sent. The file can be
// anything. Only a JPEG, PNG or WebP of a size that can be trusted gets to a program. failure
// says what is wrong with the file, and err that the program does not work at all.
func (t Tools) EntryPicture(ctx context.Context, file *os.File) (content []byte, failure string, err error) {
	m := t.maker()
	if err = usable(file); err == nil {
		content, err = m.shrinkEntry(ctx, file)
	}
	if blames(err) {
		return nil, err.Error(), nil
	}
	return content, "", err
}

// CheckEntryPictures says whether EntryPicture works. It needs only one of the programs.
func (t Tools) CheckEntryPictures(ctx context.Context) error {
	m := t.maker()
	var gray bytes.Buffer
	if err := jpeg.Encode(&gray, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		return err
	}
	file, err := fromMemory(gray.Bytes())
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := m.shrinkEntry(ctx, file); err != nil {
		return fmt.Errorf("%s does not work: %w", m.VipsThumbnail, err)
	}
	return nil
}

// withoutModules lets libvips find none of its modules. They are for types such as HEIC and PDF,
// which no entry can have, and loading them takes a quarter of the time of a small picture.
var withoutModules = []string{"VIPSHOME=/nonexistent"}

func (m *maker) shrinkEntry(ctx context.Context, file *os.File) ([]byte, error) {
	content, err := m.run(ctx, m.PictureLimit, maxPicture, file, withoutModules, m.VipsThumbnail, "stdin", "--vips-concurrency=1",
		// As for a photo, and what is transparent becomes white, because a logo is often black.
		// Of an animated picture, libvips takes the first one.
		"--size", fmt.Sprintf("%dx%d>", EntryPx, EntryPx), "--export-profile", "srgb",
		"-o", fmt.Sprintf(".jpg[Q=%d,strip,background=255]", quality))
	if err != nil {
		return nil, err
	}
	return content, check(content, EntryPx)
}

// usable looks at the beginning of a file before any program gets it. A few bytes can stand
// for a picture that needs all the memory there is. The file is at its beginning afterwards.
func usable(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if most := summary.DefaultLimits().Picture; info.Size() > most {
		return failed("it has %d bytes, and %d are allowed", info.Size(), most)
	}
	head := make([]byte, 30)
	n, err := file.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return err
	}
	width, height, err := 0, 0, nil
	switch kind := summary.PictureType(head[:n]); {
	case kind == "":
		return failed("it is not a JPEG, PNG or WebP")
	case kind == "image/jpeg":
		width, height, err = jpegSize(bufio.NewReader(io.NewSectionReader(file, 2, info.Size())))
	case n < len(head):
	case kind == "image/png":
		width, height = int(binary.BigEndian.Uint32(head[16:])), int(binary.BigEndian.Uint32(head[20:]))
	default:
		width, height = webpSize(head)
	}
	if err != nil {
		return err
	}
	if width == 0 || height == 0 {
		return failed("it is damaged, because it does not say how large it is")
	}
	if width > summary.MaxPixels/height {
		return failed("it has %d x %d pixels, and %d million are allowed", width, height, summary.MaxPixels/1_000_000)
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}

// jpegSize looks for the segment with the size, as a decoder does. Without one, the size is 0.
func jpegSize(in *bufio.Reader) (width, height int, err error) {
	ended := func(err error) error {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		return err
	}
	for {
		b, err := in.ReadByte()
		if err != nil {
			return 0, 0, ended(err)
		}
		if b != 0xff {
			continue
		}
		for b == 0xff {
			if b, err = in.ReadByte(); err != nil {
				return 0, 0, ended(err)
			}
		}
		if b == 0x00 || b == 0x01 || b >= 0xd0 && b <= 0xd8 {
			continue // these have no content
		}
		if b == 0xd9 || b == 0xda {
			return 0, 0, nil // the end, or the pixels
		}
		var segment [7]byte
		if _, err := io.ReadFull(in, segment[:2]); err != nil {
			return 0, 0, ended(err)
		}
		length := int(binary.BigEndian.Uint16(segment[:])) - 2
		if b >= 0xc0 && b <= 0xcf && b != 0xc4 && b != 0xc8 && b != 0xcc {
			if _, err := io.ReadFull(in, segment[2:]); err != nil {
				return 0, 0, ended(err)
			}
			return int(binary.BigEndian.Uint16(segment[5:])), int(binary.BigEndian.Uint16(segment[3:])), nil
		}
		if length < 0 {
			return 0, 0, nil
		}
		if _, err := in.Discard(length); err != nil {
			return 0, 0, ended(err)
		}
	}
}

// webpSize reads the size from the first 30 bytes of a WebP. The canvas of an extended one
// counts: libwebp refuses a picture that is larger.
func webpSize(head []byte) (width, height int) {
	three := func(at int) int { return int(head[at]) | int(head[at+1])<<8 | int(head[at+2])<<16 }
	switch string(head[12:16]) {
	case "VP8X":
		return three(24) + 1, three(27) + 1
	case "VP8L":
		bits := binary.LittleEndian.Uint32(head[21:])
		return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1
	case "VP8 ":
		return int(binary.LittleEndian.Uint16(head[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(head[28:]) & 0x3fff)
	}
	return 0, 0
}

// Entries are the pictures of the entries of all collections. A picture has the SHA-256 of
// what the exporter has sent, which is catalog.SummaryEntry.PictureHash, and is a JPEG that
// tapeshelf has made. A collection is the number of its row in the catalog. Entries is safe
// for concurrent use, but only one may change the pictures of a collection.
type Entries struct{ Store *store.Previews }

// EntryPicture is a picture that is there.
type EntryPicture struct {
	Hash  catalog.SHA256
	Bytes int64 // of the JPEG
}

// JPEG returns the picture of an entry, or nil if there is none, also because nobody has made
// it yet.
func (e *Entries) JPEG(ctx context.Context, collection int64, hash catalog.SHA256) ([]byte, error) {
	content, _, err := e.Picture(ctx, collection, hash)
	return content, err
}

// Picture is JPEG with the tag of the picture, as Tags has it.
func (e *Entries) Picture(ctx context.Context, collection int64, hash catalog.SHA256) (content []byte, tag string, err error) {
	r, err := e.Store.Read().GetEntryPicture(ctx, previews.GetEntryPictureParams{CollectionID: collection, Sha256: hash[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	return r.Jpeg, entryTag(hash, r.Version), err
}

// entryTag is another one for another picture, also if tapeshelf has made it again in another
// way from what the exporter has sent.
func entryTag(hash catalog.SHA256, version int64) string {
	return fmt.Sprintf("%x-%d", hash[:6], version)
}

// List returns at most limit pictures of a collection that come after a hash, or the first
// ones for the zero value. They are in the order of their hashes, which never changes.
func (e *Entries) List(ctx context.Context, collection int64, after catalog.SHA256, limit int) ([]EntryPicture, error) {
	from := after[:]
	if after == (catalog.SHA256{}) {
		from = []byte{}
	}
	rows, err := e.Store.Read().ListEntryPictures(ctx, previews.ListEntryPicturesParams{Collection: collection, After: from, Count: int64(limit)})
	list := make([]EntryPicture, len(rows))
	for i, r := range rows {
		list[i] = EntryPicture{catalog.SHA256(r.Sha256), r.Bytes}
	}
	return list, err
}

// Have returns which of some pictures of a collection are there, with the size of each JPEG.
func (e *Entries) Have(ctx context.Context, collection int64, hashes []catalog.SHA256) (map[catalog.SHA256]int64, error) {
	have := make(map[catalog.SHA256]int64, len(hashes))
	err := e.each(ctx, collection, hashes, func(hash catalog.SHA256, r previews.ListEntryPicturesOfRow) { have[hash] = r.Bytes })
	return have, err
}

// Tags returns which of some pictures of a collection are there, with a tag for each. Another
// picture has another one, so a browser can keep what has the same.
func (e *Entries) Tags(ctx context.Context, collection int64, hashes []catalog.SHA256) (map[catalog.SHA256]string, error) {
	tags := make(map[catalog.SHA256]string, len(hashes))
	err := e.each(ctx, collection, hashes, func(hash catalog.SHA256, r previews.ListEntryPicturesOfRow) { tags[hash] = entryTag(hash, r.Version) })
	return tags, err
}

// each calls found for those of some pictures that are there.
func (e *Entries) each(ctx context.Context, collection int64, hashes []catalog.SHA256, found func(catalog.SHA256, previews.ListEntryPicturesOfRow)) error {
	for part := range slices.Chunk(hashes, pageSize) {
		list := make([][]byte, len(part))
		for i := range part {
			list[i] = part[i][:]
		}
		rows, err := e.Store.Read().ListEntryPicturesOf(ctx, previews.ListEntryPicturesOfParams{Collection: collection, Hashes: list})
		if err != nil {
			return err
		}
		for _, r := range rows {
			found(catalog.SHA256(r.Sha256), r)
		}
	}
	return nil
}

// Usage returns how many pictures of a collection are there, and how many bytes they have.
func (e *Entries) Usage(ctx context.Context, collection int64) (pictures, bytes int64, err error) {
	r, err := e.Store.Read().CountEntryPictures(ctx, collection)
	return r.Pictures, r.Bytes, err
}

// Failed counts the pictures of a collection that could not be made, and returns the first of
// them with the reasons.
func (e *Entries) Failed(ctx context.Context, collection int64, limit int) (count int64, first []summary.Problem, err error) {
	if count, err = e.Store.Read().CountFailedEntryPictures(ctx, collection); err != nil || count == 0 {
		return count, nil, err
	}
	rows, err := e.Store.Read().ListFailedEntryPictures(ctx, previews.ListFailedEntryPicturesParams{CollectionID: collection, Limit: int64(limit)})
	for _, r := range rows {
		first = append(first, summary.Problem{File: r.Name, Reason: *r.Failure})
	}
	return count, first, err
}

// Tried goes through everything of a collection that was tried. done says that nothing is
// left to do for a picture, whose run of the exporter is the given one: it was made by this
// Version, has failed with the answer of this run, or too often.
func (e *Entries) Tried(ctx context.Context, collection, run int64, each func(hash catalog.SHA256, done bool)) error {
	for after := []byte{}; ; {
		rows, err := e.Store.Read().ListEntryPictureTries(ctx, previews.ListEntryPictureTriesParams{Collection: collection, After: after, Count: pageSize})
		if err != nil {
			return err
		}
		for _, r := range rows {
			each(catalog.SHA256(r.Sha256), r.Version == Version && (r.Tries == 0 || r.Tries >= maxEntryTries || r.Run == run))
		}
		if len(rows) < pageSize {
			return nil
		}
		after = rows[len(rows)-1].Sha256
	}
}

// MadeEntry is what came of a picture.
type MadeEntry struct {
	Hash    catalog.SHA256
	JPEG    []byte
	Failure string // why there is no JPEG
	Name    string // of the picture in the bundle
}

// Keep stores what came of some pictures from the answer of a run.
func (e *Entries) Keep(ctx context.Context, collection, run int64, made []MadeEntry) error {
	if len(made) == 0 {
		return nil
	}
	return e.Store.WriteTx(ctx, func(q *previews.Queries) error {
		for _, m := range made {
			if m.Failure != "" {
				if err := q.SetEntryPictureFailure(ctx, previews.SetEntryPictureFailureParams{
					CollectionID: collection, Sha256: m.Hash[:], Version: Version, Run: run, Name: m.Name, Failure: &m.Failure,
				}); err != nil {
					return err
				}
				continue
			}
			id, err := q.AddEntryImage(ctx, m.JPEG)
			if err != nil {
				return err
			}
			if err := q.SetEntryPicture(ctx, previews.SetEntryPictureParams{
				CollectionID: collection, Sha256: m.Hash[:], Version: Version, Run: run, ImageID: &id, Bytes: int64(len(m.JPEG)),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Delete deletes pictures of a collection. Their room is used again, and goes back to the disk
// when the Service tidies up after a scan.
func (e *Entries) Delete(ctx context.Context, collection int64, hashes []catalog.SHA256) error {
	for part := range slices.Chunk(hashes, keepFiles) {
		if err := e.Store.WriteTx(ctx, func(q *previews.Queries) error {
			for _, hash := range part {
				if err := q.DeleteEntryPicture(ctx, previews.DeleteEntryPictureParams{CollectionID: collection, Sha256: hash[:]}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// Collections returns the collections of which something is stored. They can be gone.
func (e *Entries) Collections(ctx context.Context) (all []int64, err error) {
	for after := int64(0); ; {
		after, err = e.Store.Read().NextEntryPictureCollection(ctx, after)
		if errors.Is(err, sql.ErrNoRows) {
			return all, nil
		}
		if err != nil {
			return nil, err
		}
		all = append(all, after)
	}
}

// addEntries adds how much the pictures of entries take to the list of the collections with
// previews. Any kind of collection can have them.
func (s *Service) addEntries(ctx context.Context, list []Usage) ([]Usage, error) {
	var all []catalog.Collection
	if err := s.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		all, err = catalog.In(ctx, q).Collections()
		return err
	}); err != nil {
		return nil, err
	}
	entries := Entries{s.Previews}
	for _, c := range all {
		_, bytes, err := entries.Usage(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if bytes == 0 {
			continue
		}
		i := slices.IndexFunc(list, func(u Usage) bool { return u.Collection == c.Slug })
		if i < 0 {
			i, list = len(list), append(list, Usage{Collection: c.Slug})
		}
		list[i].EntryBytes = bytes
	}
	return list, nil
}
