package summaries

import (
	"net/url"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// A link from the page Find and restore has the words of its search, and the view in the frame
// begins with the same. Like the tape, they are a part of the argument of a fragment.

// searching returns the argument of a fragment with a search.
func searching(argument, text string) string {
	text = app.PlainSearch(strings.ToValidUTF8(text, ""))
	if some := []rune(text); len(some) > catalog.MaxSearch {
		text = string(some[:catalog.MaxSearch])
	}
	if text == "" {
		return argument
	}
	sep := "?"
	if strings.Contains(argument, "?") {
		sep = "&"
	}
	return argument + sep + "q=" + url.QueryEscape(text)
}

// searchIn is the opposite of searching.
func searchIn(argument string) string {
	_, rest, _ := strings.Cut(argument, "?")
	query, _ := url.ParseQuery(rest)
	return query.Get("q")
}

// framed is the address of a view that begins with a search. Every view of tapeshelf reads it, and
// one that an exporter has brought can.
func framed(view, text string) string {
	if text == "" {
		return view
	}
	return view + "#q=" + strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
}
