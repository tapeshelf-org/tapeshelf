package fixture

import (
	"cmp"
	"context"
	"encoding/hex"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// The exporters that the owner of the mockups has: one for Retro Games, and one that reads a
// spreadsheet about Family archive.
const (
	romm     = "http://romm-exporter:8080"
	scanList = "http://scan-list:8080"
)

// closedWith is the summary that came right before the last write to T007.
var closedWith = at(2026, time.December, 12, 20, 14)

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
		games.Run, games.At, games.GeneratedAt = 3, closedWith, closedWith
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
		h.collection(id).Settings.Exporter = &collection.ExporterSettings{Address: s.Address, TimeLimit: 10, MaxBundle: 8 << 30}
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
		things := map[string]bool{} // with the same group, two entries are one
		for _, e := range a.home.entriesOf(id) {
			things[cmp.Or(e.Group, e.Path)] = true
		}
		copied.Things = int64(len(things))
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

// demoKey is the key of every view here, because there is no secret to keep. That of a tape has
// its number behind it.
const demoKey = "demo"

// SummaryView returns the view of tapeshelf with made-up entries.
func (a *App) SummaryView(ctx context.Context, id, tape string) (*app.SummaryView, error) {
	if a.home.summaries[id] == nil {
		return nil, nil
	}
	if tape == "" {
		return &app.SummaryView{Key: demoKey}, nil
	}
	of, err := a.SummaryOfTape(ctx, id, tape)
	if err != nil || of.Entries == 0 {
		return nil, err
	}
	return &app.SummaryView{Key: demoKey + "." + tape}, nil
}

// SummaryTapes returns the tapes that have something of what an exporter has described.
func (a *App) SummaryTapes(_ context.Context, id string) (some []library.Tape, err error) {
	for _, t := range a.home.tapes {
		if t.Collection == id && len(a.home.entriesOnTape(t)) > 0 {
			some = append(some, t)
		}
	}
	return some, nil
}

func (a *App) TapeHasSummary(_ context.Context, t library.Tape) (bool, error) {
	return len(a.home.entriesOnTape(t)) > 0, nil
}

// SummaryOfTape says what the mockup has about T007: it was closed with the summary of that
// day, and the exporter has answered again since.
func (a *App) SummaryOfTape(ctx context.Context, id, tape string) (*describing.OfTape, error) {
	t, err := a.Tape(ctx, tape)
	if err != nil || t.Collection != id {
		return nil, fault.New(fault.NotFound, "The collection has no such tape.")
	}
	of := &describing.OfTape{Tape: t, Entries: int64(len(a.home.entriesOnTape(t)))}
	if t.ID == t007 {
		of.Own = &catalog.TapeSummary{GeneratedAt: closedWith, Entries: 1604}
	}
	return of, nil
}

func (a *App) SummaryFile(_ context.Context, id, key, name string) (*app.SummaryFile, error) {
	last := a.home.summaries[id]
	key, tape, ofTape := strings.Cut(key, ".")
	if last == nil || key != demoKey {
		return nil, describing.ErrNoView
	}
	entries := a.home.entriesOf(id)
	var named *summary.Named
	if ofTape {
		i := slices.IndexFunc(a.home.tapes, func(t library.Tape) bool { return t.ID == tape && t.Collection == id })
		if i < 0 {
			return nil, describing.ErrNoView
		}
		named = &summary.Named{ID: tape, Name: a.home.tapes[i].Name}
		entries = a.home.entriesOnTape(a.home.tapes[i])
	}
	switch {
	case name == summary.ViewData:
		h := summary.ViewHeader{
			Collection: summary.Named{ID: id, Name: a.home.collection(id).Name}, Exporter: last.Exporter, GeneratedAt: last.GeneratedAt, Entry: last.Entry, Fields: last.Fields, Tape: named, Panel: true,
		}
		return &app.SummaryFile{Write: func(w io.Writer) error {
			return summary.WriteViewData(w, h, func(yield func(summary.ViewEntry, error) bool) {
				for _, e := range entries {
					if !yield(e, nil) {
						return
					}
				}
			})
		}}, nil
	case strings.HasPrefix(name, "pictures-"):
		pictures := covers(entries, name)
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

// SummaryEntry takes the files from the samples, like the pages about files.
func (a *App) SummaryEntry(ctx context.Context, id, at string) (*app.EntryDetails, error) {
	if a.home.summaries[id] == nil {
		return nil, nil
	}
	all := a.home.entriesOf(id)
	i := slices.IndexFunc(all, func(e summary.ViewEntry) bool { return e.Path == at })
	if i < 0 {
		return nil, nil
	}
	same := []catalog.SummaryEntry{}
	for n, e := range all {
		if e.Path == at || e.Group != "" && e.Group == all[i].Group {
			same = append(same, catalog.SummaryEntry{ID: int64(n + 1), Entry: e.Entry, Kept: e.Kept, PictureHash: pictureHash(e.Picture)})
		}
	}
	app.SortVersions(same)
	result := &app.EntryDetails{Collection: id, Fields: a.home.summaries[id].Fields}
	for _, e := range same {
		files, err := a.AtPath(ctx, e.Path)
		if err != nil {
			return nil, err
		}
		one := app.EntryFiles{Entry: e, Files: files}
		if e.Path == at {
			result.EntryFiles = one
			if e.PictureHash != nil {
				result.PictureTag = "demo"
			}
		}
		if len(same) > 1 {
			result.Versions = append(result.Versions, one)
		}
	}
	return result, nil
}

// RestoreReads takes the tapes in the order of their numbers. None of those with an entry is in the
// drive.
func (a *App) RestoreReads(ctx context.Context, s collection.Selection) (*restoring.Reading, error) {
	selected, err := a.Selected(ctx, s)
	return &restoring.Reading{Selected: selected}, err
}

// described returns the folder of a game that only the summary knows. Its size is made up.
func (a *App) described(id, at string) (*found, bool) {
	if a.home.summaries[id] == nil {
		return nil, false
	}
	for i, e := range a.home.entriesOf(id) {
		if path.Join(storageDir, e.Path) != path.Clean(at) {
			continue
		}
		size := int64(40+i*37%600) * 1_000_000
		has := facts{waiting: contents{size, 1, 2}}
		if len(e.Tapes) > 0 {
			has = onto(e.Tapes[0].ID, size, 1, 2)
		}
		return &found{collection: id, path: path.Clean(at), before: 900_000_000 + int64(i)*10, item: 2*firstItem + int64(i), node: &node{name: path.Base(at), facts: has, item: true}}, true
	}
	return nil, false
}

// pictureHash stands for the SHA-256 of the picture of an entry, which is made up too.
func pictureHash(p *summary.ViewPicture) *catalog.SHA256 {
	if p == nil {
		return nil
	}
	n, _ := strconv.Atoi(p.ID)
	hash := catalog.SHA256{31: byte(n), 30: byte(n >> 8)}
	return &hash
}

// EntryPictures says that all pictures are there.
func (a *App) EntryPictures(_ context.Context, _ string, hashes []catalog.SHA256) (map[catalog.SHA256]string, error) {
	tags := map[catalog.SHA256]string{}
	for _, h := range hashes {
		tags[h] = "demo"
	}
	return tags, nil
}

// EntryPicture returns the same picture as the frame gets.
func (a *App) EntryPicture(_ context.Context, id, hash string) (app.PreviewImage, error) {
	if raw, err := hex.DecodeString(hash); err == nil && len(raw) == 32 && a.home.summaries[id] != nil {
		for _, e := range a.home.entriesOf(id) {
			if h := pictureHash(e.Picture); h != nil && *h == catalog.SHA256(raw) {
				n, _ := strconv.Atoi(e.Picture.ID)
				return app.PreviewImage{Tag: "demo", Content: coverNumber(n - 1)}, nil
			}
		}
	}
	return app.PreviewImage{}, fault.New(fault.NotFound, "There is no such picture.")
}
