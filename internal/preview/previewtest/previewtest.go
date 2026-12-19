// Package previewtest makes small photos for tests, with what a camera writes into them.
// Nobody is in them, and all places and cameras are made up.
package previewtest

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
)

// These are test pictures of ffmpeg, made by ffmpeg and libvips:
//
//	src="color=black:s=96x64:r=10:d=0.1[a];testsrc2=s=96x64:r=10:d=0.9[b];[a][b]concat=n=2:v=1:a=0"
//	ffmpeg -filter_complex "$src" -c:v libx264 -crf 40 -g 2 -pix_fmt yuv420p -fflags +bitexact <metadata> camera.mp4
//	ffmpeg -f lavfi -i testsrc2=s=320x240 -frames:v 1 f.png; vips copy f.png 'phone.heic[Q=30,strip]'
var (
	// Camera is a video of 1 s with 96x64 pixels. It says that it was made on
	// 2024-12-31 23:30:00 UTC at 10.5, -20.25. Its first frame is black.
	//go:embed testdata/camera.mp4
	Camera []byte
	// Phone is the same from a phone called "Example Phone", made on 2024-07-01 00:30:00
	// in the zone +02:00, which was 2024-06-30 in UTC.
	//go:embed testdata/phone.mov
	Phone []byte
	// HEIC is a picture with 320x240 pixels.
	//go:embed testdata/phone.heic
	HEIC []byte
)

// Photo is what a photo says about itself. Fields without a value are left out.
type Photo struct {
	Width, Height int
	Make, Model   string
	Orientation   int
	// Taken and Digitized are like "2024:05:01 12:30:00", and Offset like "+02:00".
	Taken, Offset, Digitized string
	// Latitude and Longitude are in degrees.
	Latitude, Longitude float64
}

// JPEG returns a photo. Its left half is red and its right half is blue, so that one can
// see how it was turned.
func (p Photo) JPEG() []byte {
	content := picture(p.Width, p.Height)
	if body := p.exif(nil); body != nil {
		body = append([]byte("Exif\x00\x00"), body...)
		segment := append(binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(len(body)+2)), body...)
		content = bytes.Join([][]byte{content[:2], segment, content[2:]}, nil)
	}
	return content
}

// NEF returns a file like the RAW files of Nikon, with the photo as a JPEG inside but
// without the data of a sensor. The photo inside does not say how it has to be turned.
func (p Photo) NEF() []byte {
	if p.Make == "" {
		p.Make = "NIKON CORPORATION"
	}
	return p.exif(picture(p.Width, p.Height))
}

func picture(width, height int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			c := color.RGBA{R: 220, A: 255}
			if x >= width/2 {
				c = color.RGBA{B: 220, A: 255}
			}
			m.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, m, nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// field is an entry of a directory in a TIFF file. The value of one with a directory is
// where that begins.
type field struct {
	tag, kind uint16
	count     int
	value     []byte
	directory []field
}

const (
	byteField = 1
	ascii     = 2
	short     = 3
	long      = 4
	rational  = 5
)

func text(tag uint16, s string) field {
	return field{tag: tag, kind: ascii, count: len(s) + 1, value: append([]byte(s), 0)}
}

func number(tag, kind uint16, n int) field {
	if kind == short {
		return field{tag: tag, kind: kind, count: 1, value: binary.BigEndian.AppendUint16(nil, uint16(n))}
	}
	return field{tag: tag, kind: kind, count: 1, value: binary.BigEndian.AppendUint32(nil, uint32(n))}
}

func degrees(tag uint16, d float64) field {
	var b []byte
	for _, n := range []uint32{uint32(math.Round(math.Abs(d) * 1e6)), 1e6, 0, 1, 0, 1} {
		b = binary.BigEndian.AppendUint32(b, n)
	}
	return field{tag: tag, kind: rational, count: 3, value: b}
}

// exif returns a TIFF file with the details, and with a picture inside if there is one.
func (p Photo) exif(inside []byte) []byte {
	var main, camera []field
	if p.Make != "" {
		main = append(main, text(0x010f, p.Make))
	}
	if p.Model != "" {
		main = append(main, text(0x0110, p.Model))
	}
	if p.Orientation != 0 {
		main = append(main, number(0x0112, short, p.Orientation))
	}
	if inside != nil {
		main = append(main, field{tag: 0x014a, kind: long, count: 1, directory: []field{
			number(0x00fe, long, 1), number(0x0103, short, 6), {tag: 0x0201, kind: long, count: 1}, number(0x0202, long, len(inside)),
		}})
	}
	if p.Taken != "" {
		camera = append(camera, text(0x9003, p.Taken))
	}
	if p.Digitized != "" {
		camera = append(camera, text(0x9004, p.Digitized))
	}
	if p.Offset != "" {
		camera = append(camera, text(0x9011, p.Offset))
	}
	if camera != nil {
		main = append(main, field{tag: 0x8769, kind: long, count: 1, directory: camera})
	}
	if p.Latitude != 0 || p.Longitude != 0 {
		north, east := "N", "E"
		if p.Latitude < 0 {
			north = "S"
		}
		if p.Longitude < 0 {
			east = "W"
		}
		main = append(main, field{tag: 0x8825, kind: long, count: 1, directory: []field{
			{tag: 0, kind: byteField, count: 4, value: []byte{2, 3, 0, 0}},
			text(1, north), degrees(2, p.Latitude), text(3, east), degrees(4, p.Longitude),
		}})
	}
	if main == nil {
		return nil
	}
	const header = 8
	size := directorySize(main)
	out := append([]byte("MM\x00*"), 0, 0, 0, header)
	out = appendDirectory(out, main, header+size)
	return append(out, inside...)
}

// directorySize returns the size with all values and the directories below.
func directorySize(fields []field) int {
	size := 2 + 12*len(fields) + 4
	for _, f := range fields {
		if f.directory != nil {
			size += directorySize(f.directory)
		} else if len(f.value) > 4 {
			size += len(f.value) + len(f.value)%2
		}
	}
	return size
}

// appendDirectory writes a directory at the end of out. The picture will be at inside.
func appendDirectory(out []byte, fields []field, inside int) []byte {
	b := binary.BigEndian
	behind := len(out) + 2 + 12*len(fields) + 4
	var rest []byte
	out = b.AppendUint16(out, uint16(len(fields)))
	for _, f := range fields {
		out = b.AppendUint16(out, f.tag)
		out = b.AppendUint16(out, f.kind)
		out = b.AppendUint32(out, uint32(f.count))
		switch {
		case f.directory != nil:
			out = b.AppendUint32(out, uint32(behind+len(rest)))
			// The offsets inside count from the beginning of the file.
			whole := appendDirectory(make([]byte, behind+len(rest)), f.directory, inside)
			rest = append(rest, whole[behind+len(rest):]...)
		case f.value == nil:
			out = b.AppendUint32(out, uint32(inside))
		case len(f.value) > 4:
			out = b.AppendUint32(out, uint32(behind+len(rest)))
			rest = append(rest, f.value...)
			if len(f.value)%2 == 1 {
				rest = append(rest, 0)
			}
		default:
			out = append(out, append(bytes.Clone(f.value), 0, 0, 0, 0)[:4]...)
		}
	}
	return append(append(out, 0, 0, 0, 0), rest...)
}

// Need stops a test with a clear message if a program for the previews is missing.
func Need(t testing.TB) {
	t.Helper()
	for _, name := range preview.Programs {
		if _, err := exec.LookPath(name); err != nil {
			t.Fatalf("previews need %s. Install all three programs: `brew install exiftool vips ffmpeg` on a Mac, "+
				"`apt-get install libimage-exiftool-perl libvips-tools ffmpeg` on Debian", name)
		}
	}
}

// Script writes a shell script that takes the place of a program, and returns its path.
func Script(t testing.TB, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "program")
	// A program that starts at this moment would inherit the file, and Linux runs no
	// script that somebody can still write to.
	syscall.ForkLock.RLock()
	err := os.WriteFile(path, []byte("#!/bin/sh\n"+strings.Join(lines, "\n")+"\n"), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	return path
}
