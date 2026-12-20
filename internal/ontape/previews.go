package ontape

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// This file reads the previews of a tape back.

// PreviewZip is a zip file with previews.
type PreviewZip struct {
	Number int64 // from 1 on
	Name   string
	Bytes  int64
}

// PreviewZips returns the zip files that the tape lists, in the order in which they are on
// it. One can be damaged, or even gone.
func (f *Folder) PreviewZips() (zips []PreviewZip) {
	for _, file := range f.Files {
		if zipName.MatchString(file.Name) {
			n, _ := ofPhotos(file.Name)
			zips = append(zips, PreviewZip{n, file.Name, file.Size})
		}
	}
	slices.SortFunc(zips, func(a, b PreviewZip) int { return cmp.Compare(a.Number, b.Number) })
	return zips
}

// ListPreviews calls each for every photo whose preview the tape has, with the number of the
// zip file. What it has passed on counts only if there is no error.
func (f *Folder) ListPreviews(ctx context.Context, each func(content catalog.SHA256, zip int64)) error {
	return f.previews(ctx, func(content catalog.SHA256, h held) { each(content, h.zip) })
}

// maxPreview is the size of a preview that is read into memory. It is far more than any has.
const maxPreview = 4 << 20

// ReadPreviews reads a zip file from its beginning to its end and calls each for every
// preview in it that is right by its checksum, also if others are damaged. Then the error is
// ErrDamaged. Without an error the whole file is right. An error of each is returned as it is.
// The picture belongs to each only until it returns.
func (f *Folder) ReadPreviews(ctx context.Context, zip PreviewZip, each func(content catalog.SHA256, jpeg []byte) error) error {
	wrong := 0
	err := f.file(ctx, zip.Name, func(in io.Reader) error {
		return eachZipped(in, func(name string, content []byte, right bool) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var hash Hash
			digits, ok := strings.CutSuffix(name, pictureEnding)
			if !ok || hash.UnmarshalText([]byte(digits)) != nil {
				return nil // something that a newer tapeshelf has added
			}
			if !right {
				wrong++
				return nil
			}
			return each(catalog.SHA256(hash), content)
		}, zip.Name)
	})
	if err == nil && wrong > 0 {
		return damaged(zip.Name, fmt.Errorf("%d pictures are different", wrong))
	}
	return err
}

// The parts of a zip file that writePictures writes. Every number is little-endian.
const (
	zipEntry       = 0x04034b50 // in front of a file
	zipDirectory   = 0x02014b50 // after the last one
	zipEnd         = 0x06054b50 // the same, if there is none
	zipEntryLength = 30
)

// eachZipped calls each for every file in a zip file from its beginning on. The package
// archive/zip would begin at the end, and on a tape that means to wind back and forth.
func eachZipped(in io.Reader, each func(name string, content []byte, right bool) error, file string) error {
	head := make([]byte, zipEntryLength)
	var content bytes.Buffer
	for {
		if _, err := io.ReadFull(in, head[:4]); err != nil {
			return damaged(file, err)
		}
		switch binary.LittleEndian.Uint32(head) {
		case zipEntry:
		case zipDirectory, zipEnd:
			return nil
		default:
			return damaged(file, errors.New("something else is where a picture should begin"))
		}
		if _, err := io.ReadFull(in, head[4:]); err != nil {
			return damaged(file, err)
		}
		flags, method := binary.LittleEndian.Uint16(head[6:]), binary.LittleEndian.Uint16(head[8:])
		sum, packed, size := binary.LittleEndian.Uint32(head[14:]), binary.LittleEndian.Uint32(head[18:]), binary.LittleEndian.Uint32(head[22:])
		nameLength, extra := int64(binary.LittleEndian.Uint16(head[26:])), int64(binary.LittleEndian.Uint16(head[28:]))
		// Bit 3 says that the size comes after the content, so nobody knows where that ends.
		if flags&8 != 0 || method != 0 || packed != size || size > maxPreview {
			return damaged(file, errors.New("a picture has a header that tapeshelf does not write"))
		}
		content.Reset()
		if _, err := io.CopyN(&content, in, nameLength+extra+int64(size)); err != nil {
			return damaged(file, err)
		}
		name := string(content.Next(int(nameLength)))
		content.Next(int(extra))
		if err := each(name, content.Bytes(), crc32.ChecksumIEEE(content.Bytes()) == sum); err != nil {
			return err
		}
	}
}
