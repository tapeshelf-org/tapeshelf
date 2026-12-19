package preview

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// This file reads the details of a photo. "Photos and previews" in docs/product.md has
// the rules for the date.

var (
	dateTags     = []string{"DateTimeOriginal", "OffsetTimeOriginal", "CreateDate", "OffsetTimeDigitized", "DateCreated", "CreationDate"}
	cameraTags   = []string{"Make", "Model"}
	positionTags = []string{"GPSLatitude", "GPSLongitude"}
)

// wanted returns the fields to ask for. Positions are not even asked for if nobody has
// allowed them.
func wanted(w Want) []string {
	names := slices.Concat(dateTags, cameraTags, []string{"Duration"})
	if w.GPS {
		names = append(names, positionTags...)
	}
	return names
}

// photoDetails returns the details of a file. If nothing was found, because the file
// cannot be read, they have only the time of the file.
func photoDetails(found tags, f File, w Want, kind mediaKind, now time.Time, local *time.Location) catalog.PhotoDetails {
	d := catalog.PhotoDetails{Version: Version, Camera: found.camera(), WithGPS: w.GPS}
	if kind == video {
		if s, ok := found.number("Duration"); ok && s > 0 && s < 1e7 {
			d.Duration = time.Duration(s * float64(time.Second)).Round(time.Millisecond)
		}
	}
	if w.GPS {
		d.Position = found.position()
	}
	at, from, offset := found.taken(kind, now, local)
	if at.IsZero() {
		at, from = onTheWall(f.ModTime.In(local)), catalog.TakenFromFile
	}
	d.Taken, d.TakenFrom, d.UTCOffset = at.Truncate(time.Second), from, offset
	return d
}

// taken returns when the camera says that a photo was taken, as a clock on the wall
// showed it there. It is zero if the file has no date that can be true.
func (t tags) taken(kind mediaKind, now time.Time, local *time.Location) (time.Time, catalog.TakenFrom, *time.Duration) {
	// The first field that has a date that can be true wins. An offset belongs to the
	// field next to it.
	fields := []struct{ date, offset string }{
		{"DateTimeOriginal", "OffsetTimeOriginal"}, {"CreateDate", "OffsetTimeDigitized"}, {"DateCreated", ""},
	}
	if kind == video {
		// Only CreationDate has the time zone. A video has CreateDate in UTC.
		fields = []struct{ date, offset string }{{"CreationDate", ""}, {"DateTimeOriginal", "OffsetTimeOriginal"}, {"CreateDate", ""}}
	}
	for _, f := range fields {
		for _, key := range t.keys(f.date) {
			text, _ := t[key].(string)
			at, offset, ok := parseDate(text)
			if !ok || !plausible(at, now) {
				continue
			}
			if kind == video && (f.date == "CreateDate" || strings.HasSuffix(text, "Z")) {
				return onTheWall(at.In(local)), catalog.TakenFromVideo, nil
			}
			if offset == nil && f.offset != "" {
				group, _, _ := strings.Cut(key, ":")
				text, _ := t[group+":"+f.offset].(string)
				offset = parseOffset(text)
			}
			return at, catalog.TakenFromPhoto, offset
		}
	}
	return time.Time{}, 0, nil
}

var date = regexp.MustCompile(`^(\d{4})[:-](\d\d)[:-](\d\d)[ T](\d\d):(\d\d)(?::(\d\d))?(?:\.\d*)? *(Z|[+-]\d\d:?\d\d)?`)

// parseDate reads "2024:05:01 12:30:00", with a time zone behind it if there is one.
func parseDate(text string) (time.Time, *time.Duration, bool) {
	m := date.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return time.Time{}, nil, false
	}
	if m[6] == "" {
		m[6] = "00"
	}
	// Parse refuses a month 13 and a 30 February, which time.Date would change.
	at, err := time.Parse("20060102150405", strings.Join(m[1:7], ""))
	if err != nil {
		return time.Time{}, nil, false
	}
	return at, parseOffset(m[7]), true
}

// parseOffset reads "+02:00". It returns nil for anything that is no time zone.
func parseOffset(text string) *time.Duration {
	text = strings.TrimSpace(text)
	if text == "Z" {
		text = "+00:00"
	}
	for _, layout := range []string{"-07:00", "-0700"} {
		if at, err := time.Parse(layout, text); err == nil {
			_, seconds := at.Zone()
			if offset := time.Duration(seconds) * time.Second; offset.Abs() <= 14*time.Hour {
				return &offset
			}
		}
	}
	return nil
}

// plausible refuses the dates that a camera writes whose clock was never set, and those
// in the future. 1904 and 1970 are where the clocks of QuickTime and Unix begin. Only the
// first second counts, so a scan of an old photo can be from 1970.
func plausible(at, now time.Time) bool {
	if at.Year() < 1826 || at.After(now.Add(26*time.Hour)) { // the oldest photo, and any time zone
		return false
	}
	for _, year := range []int{1904, 1970, 1980, 2000} {
		if at.Equal(time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)) {
			return false
		}
	}
	return true
}

// onTheWall returns a time in UTC that shows what the clock shows at t.
func onTheWall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// keys returns the fields with a name, the block that a camera writes first and what an
// editor has added last.
func (t tags) keys(name string) []string {
	var keys []string
	for key := range t {
		if _, n, _ := strings.Cut(key, ":"); n == name {
			keys = append(keys, key)
		}
	}
	rank := func(key string) string {
		group, _, _ := strings.Cut(key, ":")
		switch {
		case group == "ExifIFD" || group == "Keys" || group == "QuickTime":
			return "0" + key
		case strings.HasPrefix(group, "XMP"):
			return "2" + key
		}
		return "1" + key
	}
	slices.SortFunc(keys, func(a, b string) int { return strings.Compare(rank(a), rank(b)) })
	return keys
}

func (t tags) number(name string) (float64, bool) {
	for _, key := range t.keys(name) {
		if n, ok := t[key].(float64); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
			return n, true
		}
	}
	return 0, false
}

// camera returns the maker and the model, such as "NIKON D750" or "Apple iPhone 15". Many
// makers repeat their name in the model.
func (t tags) camera() string {
	text := func(name string) string {
		for _, key := range t.keys(name) {
			switch v := t[key].(type) {
			case string:
				return clean(v, 100)
			case float64: // a model such as 500
				return clean(fmt.Sprint(v), 100)
			}
		}
		return ""
	}
	maker, model := text("Make"), text("Model")
	first, _, _ := strings.Cut(maker, " ")
	if strings.HasPrefix(strings.ToLower(model), strings.ToLower(first)) {
		return model // also when there is no maker
	}
	return clean(maker+" "+model, 100)
}

// position returns the place in degrees. Only the fields of the group Composite have the
// sign that says north or south.
func (t tags) position() *catalog.Position {
	latitude, ok1 := t["Composite:GPSLatitude"].(float64)
	longitude, ok2 := t["Composite:GPSLongitude"].(float64)
	if !ok1 || !ok2 || math.Abs(latitude) > 90 || math.Abs(longitude) > 180 || latitude == 0 && longitude == 0 {
		return nil // without reception, some cameras write zeros
	}
	return &catalog.Position{Latitude: latitude, Longitude: longitude}
}

// binary returns how many bytes a field has that is a picture.
func (t tags) binary(key string) int {
	text, _ := t[key].(string)
	var n int
	if _, err := fmt.Sscanf(text, "(Binary data %d bytes", &n); err != nil {
		return 0
	}
	return n
}
