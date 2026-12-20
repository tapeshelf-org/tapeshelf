package fixture

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// The exporters that the owner of the mockups has: one for Retro Games, and one that reads a
// spreadsheet about Family archive.
const (
	romm     = "http://romm-exporter:8080"
	scanList = "http://scan-list:8080"
)

// describe gives two collections the exporters of the mockups. With failing, the one of Retro
// Games has given no answer today.
func (h *household) describe(failing bool) {
	games := catalog.Summary{
		Run: 4, At: on(19, 0), Reason: summary.ForUpdate, Took: 48 * time.Second, Address: romm, Exporter: summary.Program{Name: "romm", Version: "0.1"},
		GeneratedAt: on(19, 0), Entry: summary.Noun{One: "game", Many: "games"}, Entries: 1790, Pictures: 1716, ItemsWithout: 256,
		Fields: []summary.Field{
			{Name: "platform", Label: "Platform", Filter: true}, {Name: "genre", Label: "Genre", Filter: true},
			{Name: "developer", Label: "Developer"}, {Name: "publisher", Label: "Publisher", Detail: true}, {Name: "players", Label: "Players", Detail: true},
			{Name: "region", Label: "Region", Detail: true}, {Name: "language", Label: "Language", Detail: true},
		},
	}
	if failing {
		games.Run, games.At, games.GeneratedAt = 3, at(2026, time.December, 12, 20, 14), at(2026, time.December, 12, 20, 14)
		games.Entries, games.Pictures, games.ItemsWithout = 1722, 1650, 324
		games.Reason = summary.ForWrite
		games.Failure = &catalog.SummaryFailure{At: on(19, 0), Reason: summary.ForUpdate, Took: 10 * time.Minute, Message: "No answer from the exporter romm after 10 minutes."}
	}
	documents := catalog.Summary{
		Run: 2, At: on(18, 20), Reason: summary.ForUpdate, Took: 3 * time.Second, Address: scanList, Exporter: summary.Program{Name: "scan-list", Version: "1.2"},
		GeneratedAt: on(18, 20), Entry: summary.Noun{One: "document", Many: "documents"}, Entries: 2318, ItemsWithout: 4201,
		Fields: []summary.Field{
			{Name: "kind", Label: "Kind", Filter: true}, {Name: "person", Label: "Person", Filter: true}, {Name: "place", Label: "Place"},
			{Name: "year", Label: "Year"}, {Name: "pages", Label: "Pages"}, {Name: "original", Label: "Original", Detail: true},
		},
	}
	h.summaries = map[string]*catalog.Summary{retro: &games, family: &documents}
	for id, s := range h.summaries {
		h.collection(id).Settings.Exporter = &collection.ExporterSettings{Address: s.Address, TimeLimit: 10, MaxBundle: 2 << 30}
	}
}

// Summary returns what the exporter of a collection has said. Only two have one.
func (a *App) Summary(ctx context.Context, id string) (*describing.Summary, error) {
	c, err := a.Collection(ctx, id)
	if err != nil {
		return nil, err
	}
	s := &describing.Summary{Collection: id, Exporter: c.Settings.Exporter}
	if last := a.home.summaries[id]; last != nil {
		copied := *last
		s.Last = &copied
	}
	return s, nil
}

func (a *App) UpdateSummary(context.Context, string) (*describing.Summary, error) {
	return nil, Refused()
}

func (a *App) TestExporter(context.Context, string, *string) (*describing.Tested, error) {
	return nil, Refused()
}

// demoKey is the key of every view here, because there is no secret to keep.
const demoKey = "demo"

// SummaryView returns the view of tapeshelf with made-up entries.
func (a *App) SummaryView(_ context.Context, id string) (*app.SummaryView, error) {
	if a.home.summaries[id] == nil {
		return nil, nil
	}
	return &app.SummaryView{Key: demoKey}, nil
}

func (a *App) SummaryFile(_ context.Context, id, key, name string) (*app.SummaryFile, error) {
	last := a.home.summaries[id]
	if last == nil || key != demoKey {
		return nil, describing.ErrNoView
	}
	switch {
	case name == summary.ViewData:
		h := summary.ViewHeader{
			Collection: summary.Named{ID: id, Name: a.home.collection(id).Name}, Exporter: last.Exporter, GeneratedAt: last.GeneratedAt, Entry: last.Entry, Fields: last.Fields,
		}
		return &app.SummaryFile{Write: func(w io.Writer) error {
			return summary.WriteViewData(w, h, func(yield func(summary.ViewEntry, error) bool) {
				for _, e := range a.home.entriesOf(id) {
					if !yield(e, nil) {
						return
					}
				}
			})
		}}, nil
	case strings.HasPrefix(name, "pictures-"):
		pictures := covers(a.home.entriesOf(id), name)
		if len(pictures) == 0 {
			return nil, fault.New(fault.NotFound, "The summary has no such file.")
		}
		return &app.SummaryFile{Write: func(w io.Writer) error {
			return summary.WriteViewPictures(w, name, func(yield func(summary.SmallPicture, error) bool) {
				for _, p := range pictures {
					if !yield(p, nil) {
						return
					}
				}
			})
		}}, nil
	}
	return &app.SummaryFile{}, nil
}

func (a *App) SummaryEntry(_ context.Context, id, path string) (*catalog.SummaryEntry, error) {
	if a.home.summaries[id] == nil {
		return nil, nil
	}
	for _, e := range a.home.entriesOf(id) {
		if e.Path == path {
			return &catalog.SummaryEntry{Entry: e.Entry, Kept: e.Kept}, nil
		}
	}
	return nil, nil
}
