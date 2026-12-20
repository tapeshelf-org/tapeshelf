package api

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// SummaryEntry is an entry that a search in the summaries has found, in JSON.
type SummaryEntry struct {
	Collection string `json:"collection"`
	Path       string `json:"path"`    // absolute
	File       *int64 `json:"file_id"` // null for a folder
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	Year       *int   `json:"year"`
	// Group is the same for all versions of one thing, in one collection.
	Group   string        `json:"group"`
	Edition string        `json:"edition"`
	Picture *string       `json:"picture"` // the address; null without one
	Tapes   []SummaryTape `json:"tapes"`
	OnNAS   bool          `json:"on_nas"`
	Kept    bool          `json:"kept"`
}

// SummaryTape is a tape that has something of an entry, in JSON.
type SummaryTape struct {
	Tape      string            `json:"tape"`
	Name      string            `json:"name"`
	Condition library.Condition `json:"condition"`
}

func (a *API) searchSummaries(r *http.Request) (*response, error) {
	page, err := readPage(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	search := collection.Search{Text: query.Get("q"), Collection: query.Get("collection"), Tape: query.Get("tape"), Gone: true}
	found, err := a.app.SearchSummaries(r.Context(), search, page)
	if err != nil {
		return nil, err
	}
	return okPage(found, func(e collection.SummaryEntry) SummaryEntry {
		entry := SummaryEntry{
			Collection: e.Collection, Path: e.Path, Title: e.Title, Subtitle: e.Subtitle, Group: e.Group, Edition: e.Edition, Tapes: []SummaryTape{}, OnNAS: e.OnNAS, Kept: e.Kept,
		}
		if e.File != 0 {
			entry.File = &e.File
		}
		if e.Year != 0 {
			entry.Year = &e.Year
		}
		if e.PictureTag != "" {
			address := fmt.Sprintf("/api/v1/collections/%s/summary/pictures/%s?v=%s", url.PathEscape(e.Collection), e.PictureHash, url.QueryEscape(e.PictureTag))
			entry.Picture = &address
		}
		for _, t := range e.Tapes {
			entry.Tapes = append(entry.Tapes, SummaryTape{Tape: t.ID, Name: t.Name, Condition: t.Condition})
		}
		return entry
	})
}
