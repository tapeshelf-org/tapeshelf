package preview

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

var here = time.FixedZone("here", 2*3600)

// These are the rules under "Photos and previews" in docs/product.md.
func TestWhenAPhotoWasTaken(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	file := File{ModTime: time.Date(2020, 1, 31, 23, 30, 0, 5, time.UTC)}
	const fromFile = "2020-02-01 01:30:00 file"
	for _, test := range []struct {
		name  string
		kind  mediaKind
		found tags
		want  string
	}{
		{"nothing", picture, nil, fromFile},
		{"the camera's clock", picture, tags{"ExifIFD:DateTimeOriginal": "2024:05:01 23:30:00"}, "2024-05-01 23:30:00 photo"},
		{"with its zone", picture, tags{"ExifIFD:DateTimeOriginal": "2024:05:01 23:30:00", "ExifIFD:OffsetTimeOriginal": "-05:00"}, "2024-05-01 23:30:00 photo -5h0m0s"},
		{"a zone in the date", picture, tags{"XMP-exif:DateTimeOriginal": "2024:05:01 23:30:00.25+05:30"}, "2024-05-01 23:30:00 photo 5h30m0s"},
		{"a zone that is none", picture, tags{"ExifIFD:DateTimeOriginal": "2024:05:01 23:30:00", "ExifIFD:OffsetTimeOriginal": "   :  "}, "2024-05-01 23:30:00 photo"},
		{"the zone of another field", picture, tags{"ExifIFD:DateTimeOriginal": "2024:05:01 23:30:00", "ExifIFD:OffsetTimeDigitized": "+09:00"}, "2024-05-01 23:30:00 photo"},
		{"a scan", picture, tags{"ExifIFD:CreateDate": "2024:05:01 23:30:00"}, "2024-05-01 23:30:00 photo"},
		{"taken wins over digitized", picture, tags{"ExifIFD:CreateDate": "2024:05:01 23:30:00", "ExifIFD:DateTimeOriginal": "1975:06:01 00:00:00"}, "1975-06-01 00:00:00 photo"},
		{"the camera wins over an editor", picture, tags{"XMP-xmp:CreateDate": "2025:01:01 01:01:01", "ExifIFD:CreateDate": "2024:05:01 23:30:00"}, "2024-05-01 23:30:00 photo"},
		{"only a program says it", picture, tags{"XMP-photoshop:DateCreated": "2024:05:01 23:30"}, "2024-05-01 23:30:00 photo"},
		{"only a day", picture, tags{"XMP-photoshop:DateCreated": "2024:05:01"}, fromFile},
		{"zeros", picture, tags{"ExifIFD:DateTimeOriginal": "0000:00:00 00:00:00"}, fromFile},
		{"blanks", picture, tags{"ExifIFD:DateTimeOriginal": "    :  :     :  :  "}, fromFile},
		{"zeros, then a date", picture, tags{"ExifIFD:DateTimeOriginal": "0000:00:00 00:00:00", "ExifIFD:CreateDate": "2024:05:01 23:30:00"}, "2024-05-01 23:30:00 photo"},
		{"no such day", picture, tags{"ExifIFD:DateTimeOriginal": "2023:02:30 12:00:00"}, fromFile},
		{"before photography", picture, tags{"ExifIFD:DateTimeOriginal": "1825:12:31 23:59:59"}, fromFile},
		{"the first year of photography", picture, tags{"ExifIFD:DateTimeOriginal": "1826:01:01 00:00:00"}, "1826-01-01 00:00:00 photo"},
		{"1980", picture, tags{"ExifIFD:DateTimeOriginal": "1980:01:01 00:00:00"}, fromFile},
		{"after the 1980 clock start", picture, tags{"ExifIFD:DateTimeOriginal": "1980:01:01 00:00:01"}, "1980-01-01 00:00:01 photo"},
		{"a clock that was never set", picture, tags{"ExifIFD:DateTimeOriginal": "2000:01:01 00:00:00"}, fromFile},
		{"new year", picture, tags{"ExifIFD:DateTimeOriginal": "2000:01:01 00:00:01"}, "2000-01-01 00:00:01 photo"},
		{"a number", picture, tags{"ExifIFD:DateTimeOriginal": 20240501.0}, fromFile},
		{"today, further east", picture, tags{"ExifIFD:DateTimeOriginal": "2026:12:19 02:00:00"}, "2026-12-19 02:00:00 photo"},
		{"the future", picture, tags{"ExifIFD:DateTimeOriginal": "2036:12:19 02:00:00"}, fromFile},

		{"a video in UTC", video, tags{"QuickTime:CreateDate": "2024:12:31 22:30:00"}, "2025-01-01 00:30:00 video"},
		{"a phone", video, tags{"QuickTime:CreateDate": "2024:12:31 22:30:00", "Keys:CreationDate": "2024:12:31 17:30:00-05:00"}, "2024-12-31 17:30:00 photo -5h0m0s"},
		{"a camera with tape", video, tags{"RIFF:DateTimeOriginal": "2004:12:31 22:30:00"}, "2004-12-31 22:30:00 photo"},
		{"a camera with a zone", video, tags{"H264:DateTimeOriginal": "2014:07:31 22:30:00+02:00 DST"}, "2014-07-31 22:30:00 photo 2h0m0s"},
		{"UTC in Matroska", video, tags{"Matroska:DateTimeOriginal": "2024:12:31 22:30:00Z"}, "2025-01-01 00:30:00 video"},
		{"1904", video, tags{"QuickTime:CreateDate": "1904:01:01 00:00:00"}, fromFile},
		{"1970", video, tags{"QuickTime:CreateDate": "1970:01:01 00:00:00"}, fromFile},
	} {
		d := photoDetails(test.found, file, Want{Details: true}, test.kind, now, here)
		got := d.Taken.Format("2006-01-02 15:04:05 ") + []string{"photo", "video", "file"}[d.TakenFrom]
		if d.UTCOffset != nil {
			got += " " + d.UTCOffset.String()
		}
		if got != test.want || d.Taken.Location() != time.UTC {
			t.Errorf("%s: %s, want %s", test.name, got, test.want)
		}
	}
}

func TestCamera(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		maker, model any
		want         string
	}{
		{"NIKON CORPORATION", "NIKON D750", "NIKON D750"}, {"Apple", "iPhone 15", "Apple iPhone 15"}, {"Canon", "Canon EOS R5", "Canon EOS R5"},
		{"samsung", "SM-G990", "samsung SM-G990"}, {"", "X100", "X100"}, {"Sony", "", "Sony"}, {nil, nil, ""}, {"Maker", 500.0, "Maker 500"},
		{"  Padded\x00\x00", "with\n\u202elines ", "Padded with lines"},
	} {
		if got := (tags{"IFD0:Make": test.maker, "IFD0:Model": test.model}).camera(); got != test.want {
			t.Errorf("%v, %v: %q, want %q", test.maker, test.model, got, test.want)
		}
	}
}

func TestPosition(t *testing.T) {
	t.Parallel()
	at := func(latitude, longitude any) tags {
		return tags{"Composite:GPSLatitude": latitude, "Composite:GPSLongitude": longitude}
	}
	allowed := Want{Details: true, GPS: true}
	details := func(found tags, w Want) catalog.PhotoDetails {
		return photoDetails(found, File{}, w, picture, time.Now(), here)
	}
	if p := details(at(-33.5, 18.4), allowed).Position; p == nil || *p != (catalog.Position{Latitude: -33.5, Longitude: 18.4}) {
		t.Errorf("the position is %v", p)
	}
	for name, found := range map[string]tags{
		"zeros": at(0.0, 0.0), "beyond": at(91.0, 1.0), "a half": at(5.0, nil), "text": at("5", "5"),
		"without a sign": {"GPS:GPSLatitude": 33.5, "GPS:GPSLongitude": 18.4},
	} {
		if p := details(found, allowed).Position; p != nil {
			t.Errorf("%s: %v", name, p)
		}
	}
	if asked := strings.Join(wanted(Want{Details: true}), " "); strings.Contains(asked, "GPS") || !strings.Contains(strings.Join(wanted(allowed), " "), "GPS") {
		t.Errorf("it asks for %s", asked)
	}
	// Even if the program said more than it was asked.
	if d := details(at(-33.5, 18.4), Want{Details: true}); d.Position != nil || d.WithGPS {
		t.Errorf("nobody has allowed the position %v", d.Position)
	}
}

func TestTurned(t *testing.T) {
	t.Parallel()
	content := []byte("\xff\xd8\xff\xe0\x00\x04ab\xff\xda\x00\x02...")
	once := turned(content, 6)
	if got := orientationOf(once); got != 6 {
		t.Errorf("the orientation is %d", got)
	}
	if got := orientationOf(turned(once, 8)); got != 6 {
		t.Errorf("what the picture says itself was replaced by %d", got)
	}
	for _, none := range []int{0, 1, 9} {
		if got := turned(content, none); len(got) != len(content) {
			t.Errorf("%d changed the picture", none)
		}
	}
	// Nothing in a broken file makes it panic.
	for i := range once {
		orientationOf(once[:i])
		changed := append([]byte{}, once...)
		changed[i] = 0xff
		orientationOf(changed)
	}
}

func TestKindOf(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]mediaKind{
		"a/b.JPG": picture, "a.nef": raw, "x.MOV": video, "a.txt": other, "jpg": other, ".jpg": picture, "a.jpg/b": other, "a/._b.jpg": other,
	} {
		if got := kindOf(name); got != want {
			t.Errorf("%s is %d, want %d", name, got, want)
		}
	}
}
