package fixture

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/jpeg"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
)

// freeLicences are those under which a picture may be in the repository and on the site,
// whose text and pictures are CC BY-SA 4.0, without a credit next to each picture.
var freeLicences = []string{"CC0 1.0", "Public domain"}

// Every picture of demo mode has a line in previews/CREDITS.md with its source, its author, a
// free licence and what was changed, and every line has its picture.
func TestEveryPreviewHasCredits(t *testing.T) {
	t.Parallel()
	text, err := os.ReadFile("previews/CREDITS.md")
	if err != nil {
		t.Fatal(err)
	}
	credited := map[string]bool{}
	for line := range strings.Lines(string(text)) {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if len(cells) != 6 {
			t.Errorf("%q has %d cells, not 6", line, len(cells))
			continue
		}
		name, shows, source, author, licence, change := strings.Trim(cells[0], "`"), cells[1], cells[2], cells[3], cells[4], cells[5]
		if credited[name] {
			t.Errorf("%s has two lines", name)
		}
		credited[name] = true
		if _, err := fs.Stat(previewFiles, "previews/"+name); err != nil {
			t.Errorf("%s is credited, but there is no such picture: %v", name, err)
		}
		if shows == "" || author == "" || !strings.HasPrefix(source, "https://") || !strings.Contains(change, "resized") {
			t.Errorf("%s: what it shows, its author, its source or the change is missing: %q", name, line)
		}
		if !slices.Contains(freeLicences, licence) {
			t.Errorf("%s has the licence %q, and only %q are allowed", name, licence, freeLicences)
		}
	}
	names, err := fs.Glob(previewFiles, "previews/*.jpg")
	if err != nil || len(names) == 0 {
		t.Fatalf("no pictures: %v", err)
	}
	for _, name := range names {
		if !credited[path.Base(name)] {
			t.Errorf("%s has no line in previews/CREDITS.md", name)
		}
	}
}

// The pictures are as small as the previews of a collection with 160 px, nothing but pixels,
// and there are some for every season.
func TestPreviewPictures(t *testing.T) {
	t.Parallel()
	names, err := fs.Glob(previewFiles, "previews/*.jpg")
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, name := range names {
		content, err := previewFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		size += len(content)
		if c, err := jpeg.DecodeConfig(bytes.NewReader(content)); err != nil || max(c.Width, c.Height) != 160 {
			t.Errorf("%s: %+v, %v", name, c, err)
		}
		if _, err := jpeg.Decode(bytes.NewReader(content)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if extra := metadataIn(content); extra != "" {
			t.Errorf("%s has metadata: %s", name, extra)
		}
		if season, _, _ := strings.Cut(path.Base(name), "-"); !slices.Contains([]string{"any", "winter", "spring", "summer", "autumn"}, season) {
			t.Errorf("%s fits no season", name)
		}
	}
	if size > 120_000 {
		t.Errorf("all pictures have %d bytes", size)
	}
	all := pictures()
	seasons := []string{"winter", "winter", "spring", "spring", "spring", "summer", "summer", "summer", "autumn", "autumn", "autumn", "winter"}
	for i, season := range seasons {
		month := fmt.Sprintf("2019-%02d", i+1)
		if seasonOf(month) != season || len(all[season]) == 0 {
			t.Errorf("%s is in %s, not in %s, or %s has no pictures", month, seasonOf(month), season, season)
		}
		fit, shown := slices.Concat(all["any"], all[season]), map[string]bool{}
		before := []byte(nil)
		for file := range int64(2 * len(fit)) {
			picture := pictureOf(month, file)
			if !slices.ContainsFunc(fit, func(b []byte) bool { return bytes.Equal(b, picture) }) || bytes.Equal(picture, before) {
				t.Errorf("file %d of %s has a picture of another season, or that of the file before it", file, month)
			}
			before, shown[string(picture)] = picture, true
		}
		if len(shown) != len(fit) {
			t.Errorf("%s shows %d of its %d pictures", month, len(shown), len(fit))
		}
	}
}

// metadataIn names the first segment of a JPEG file that is not an image: APP1 to APP15, which
// have Exif, XMP, ICC profiles and the like, and comments. JFIF in APP0 is allowed.
func metadataIn(jpeg []byte) string {
	for at := 2; at+4 <= len(jpeg) && jpeg[at] == 0xFF; {
		marker := jpeg[at+1]
		switch {
		case marker == 0xDA: // the image data follows
			return ""
		case marker >= 0xE1 && marker <= 0xEF:
			return fmt.Sprintf("APP%d", marker-0xE0)
		case marker == 0xFE:
			return "a comment"
		}
		at += 2 + int(binary.BigEndian.Uint16(jpeg[at+2:]))
	}
	return ""
}
