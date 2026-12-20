package files

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
)

// This file has what the page Photos selects: whole months, and many photos in one field.
// photogrid.js writes both.

// maxPicked is how many photos one field can have. The server looks each of them up whenever
// the form changes.
const maxPicked = 5000

// photosField is the value of a field for whole months: "photos:2010-01..2021-12:T003", with
// ":" and the ids of the photos that stay out behind it, as readPicked reads them. An empty
// month or tape leaves nothing out.
func photosField(p collection.SelectedPhotos) string {
	value := p.Collection + ":" + p.FirstMonth + ".." + p.LastMonth + ":" + p.Tape
	if len(p.Except) > 0 {
		value += ":" + writePicked(p.Except)
	}
	return value
}

// selectedPhotos is the opposite of photosField. What cannot be read is in no catalog.
func selectedPhotos(value string) (p collection.SelectedPhotos) {
	parts := append(strings.SplitN(value, ":", 4), "", "", "")
	p.Collection, p.Tape, p.Except = parts[0], parts[2], readPicked(parts[3])
	p.FirstMonth, p.LastMonth, _ = strings.Cut(parts[1], "..")
	return p
}

// writePicked writes the ids of files, the lowest first, each as the distance from the one
// before it, in the base 36: "2k.1.1.5". Files of a folder mostly follow each other, so a
// distance of 1 comes only once, with how often it is there: "2k.1-2.5".
func writePicked(ids []int64) string {
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	var parts []string
	before := int64(0)
	for i := 0; i < len(ids); i++ {
		part, more := strconv.FormatInt(ids[i]-before, 36), i
		if ids[i]-before == 1 {
			for more+1 < len(ids) && ids[more+1] == ids[more]+1 {
				more++
			}
			if more > i {
				part += "-" + strconv.FormatInt(int64(more-i+1), 36)
			}
		}
		i, before = more, ids[more]
		parts = append(parts, part)
	}
	return strings.Join(parts, ".")
}

// readPicked is the opposite of writePicked. It stops at what it cannot read, and after one more
// than maxPicked.
func readPicked(text string) (ids []int64) {
	at := int64(0)
	for part := range strings.SplitSeq(text, ".") {
		distance, often, many := strings.Cut(part, "-")
		by, err := strconv.ParseInt(distance, 36, 48)
		times := int64(1)
		if err == nil && many {
			times, err = strconv.ParseInt(often, 36, 48)
		}
		if err != nil || by <= 0 {
			return ids
		}
		for range times {
			if len(ids) > maxPicked {
				return ids
			}
			at += by
			ids = append(ids, at)
		}
	}
	return ids
}

// monthsOf says in words which photos are selected.
func monthsOf(p collection.SelectedPhotos, names map[string]string) string {
	month := func(text string) string {
		at, err := time.Parse("2006-01", text)
		if err != nil {
			return text
		}
		return at.Format("January 2006")
	}
	name := names[p.Collection]
	if name == "" {
		name = p.Collection
	}
	return copy.RestorePhotos(name, month(p.FirstMonth), month(p.LastMonth), p.Tape)
}

// pickedHit is one line for all photos in the field with many of them.
func pickedHit(ask request, entries []collection.SelectedEntry) HitVM {
	line := HitVM{ID: "also-picked", Name: "picked", Value: ask.Picked, Checked: true, Path: copy.RestorePicked(format.Count(len(ask.picked)))}
	bytes, none := int64(0), 0
	for _, e := range entries {
		if e.File == nil {
			continue
		}
		if _, ok := slices.BinarySearch(ask.picked, e.File.ID); !ok {
			continue
		}
		bytes += e.Bytes
		if e.Files == 0 {
			none++
		}
	}
	line.Size = format.Bytes(bytes)
	if none > 0 {
		line.Note = copy.RestorePickedNone(format.Count(none), none == 1)
	}
	return line
}
