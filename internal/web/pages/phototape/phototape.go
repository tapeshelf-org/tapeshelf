// Package phototape is the page index.html on every tape with photos. It is not a page of the
// application: nobody has it as a URL, and it works from a file, without a server and without
// tapeshelf. So nothing in it leads to the application, and it has no script and no style
// sheet but the two that static.PhotoTape puts next to it.
package phototape

import (
	"context"
	"io"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/static"
)

// PageVM is the page.
type PageVM struct {
	Title, Sub    string
	Summary       string // the address of the page with the summary, or empty
	Policy        string
	Style, Script string
	Missing       string   // how many have no preview, or empty
	Reasons       []string // why
	ShowMissing   string   // the choice in the filter, or empty
	Data          any      // for phototape.js
}

// policy lets the page load its own files and nothing else, and go nowhere. Pictures are only
// in data: URLs, so not even the name of a file can make the browser ask for something.
const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src data:; base-uri 'none'; form-action 'none'"

// Assets are the script and the style sheet, for the field with that name.
func Assets() map[string][]byte { return static.PhotoTape() }

// Write writes the page. It fits the field Page of ontape.Photos.
func Write(out io.Writer, p ontape.Page) error {
	return Page(newPage(p)).Render(context.Background(), out)
}

func newPage(p ontape.Page) PageVM {
	files := format.CountOf(p.Photos.Files, copy.PhotosOne, copy.PhotosMany)
	vm := PageVM{
		Title:  p.VolumeName,
		Sub:    copy.PhotoTapeSub(p.Tape, files, years(p.Months), p.WrittenAt.Format("January 2, 2006")),
		Policy: policy, Style: p.Style, Script: p.Script,
	}
	if p.Summary != nil {
		vm.Summary = ontape.SummaryPage
	}
	if n := p.Photos.Files - p.Photos.Previews; n > 0 {
		vm.Missing = copy.PhotoTapeMissing(format.Count(n), n == 1)
		vm.ShowMissing = copy.PhotoTapeShowMissing(format.Count(n))
		for _, reason := range []struct {
			why  ontape.Missing
			text func(string) string
		}{
			{ontape.NotMade, copy.PhotoTapeNotMade}, {ontape.Unreadable, copy.PhotoTapeUnreadable},
			{ontape.Elsewhere, copy.PhotoTapeElsewhere}, {ontape.NoRoom, copy.PhotoTapeNoRoom},
		} {
			if n := p.Missing[reason.why]; n > 0 {
				vm.Reasons = append(vm.Reasons, reason.text(format.Count(n)))
			}
		}
	}
	months, lists := [][3]any{}, [][2]int64{}
	for _, m := range p.Months {
		months = append(months, [3]any{m.Month, m.Files, m.Missing})
	}
	for _, l := range p.Lists {
		lists = append(lists, [2]int64{l.Number, l.First})
	}
	words := map[string]string{"packed": copy.PhotoTapePacked, "part": copy.PhotoTapePart, "more": copy.PhotoTapeMorePlaces}
	for _, why := range []ontape.Missing{ontape.NotMade, ontape.Unreadable, ontape.Elsewhere, ontape.NoRoom} {
		words[string(why)] = copy.PhotoTapeMissingNone
	}
	vm.Data = map[string]any{
		"tape": p.Tape, "folder": p.Folder, "months": months, "lists": lists, "words": words,
		// These are for photogrid.js.
		"names": true, "texts": map[string]string{"no_previews": copy.PhotoTapeNoPreviews, "tape": ""},
	}
	return vm
}

// years returns those of the first and the last photo.
func years(months []ontape.PhotoMonth) string {
	last, first := months[0].Month[:4], months[len(months)-1].Month[:4]
	if first == last {
		return first
	}
	return first + "–" + last
}
