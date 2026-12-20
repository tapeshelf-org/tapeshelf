package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func TestSearchInSummaries(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		s := &seed{workshop: w, catalog: catalog.New(w.store), files: map[string]int64{}}
		const list = "/api/v1/summaries"
		w.must(os.Mkdir(w.storage+"/projects", 0o755))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"PS5","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/games"))
		w.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Books","kind":"archive","folders":[{"path":%q}]}`, w.storage+"/projects"))
		w.want(200, `{"items":[],"next_cursor":null}`, "GET", list+"?q=tomba", "")
		s.scan(map[int64][]string{1: {"games/Tomba! (USA)/disc.bin=disc", "games/film.mkv=film"}, 2: {"projects/tomb.pdf=tomb"}}, nil)
		game, err := s.catalog.Folder(t.Context(), 1, "games/Tomba! (USA)")
		w.must(err)
		inside, err := s.catalog.Files(t.Context(), game.ID, paging.Request{Limit: 1})
		w.must(err)
		s.files["games/Tomba! (USA)/disc.bin"] = inside.Items[0].ID
		first := w.addTape(1, library.Target{Collection: "ps5", Copy: 1}, tape.VolumeInfo{UUID: "u1"})
		s.write(first, true, "games/Tomba! (USA)/disc.bin=disc")
		// The film has a picture. That of the book is not there.
		previews, replaced, err := store.OpenPreviews(t.Context(), t.TempDir())
		w.must(errors.Join(err, replaced))
		defer previews.Close()
		made, cover := &preview.Entries{Store: previews}, catalogtest.Hash("cover")
		w.must(made.Keep(t.Context(), 1, 1, []preview.MadeEntry{{Hash: *cover, JPEG: []byte("a film")}}))
		w.app.UseSummaries(describing.New(describing.Config{Collections: collection.New(w.store, w.bus, storage.New(storage.Config{Root: w.storage, Log: slog.New(slog.DiscardHandler), Bus: w.bus})), Catalog: s.catalog, Bus: w.bus, Pictures: &describing.Pictures{Store: made}}))
		pictures := map[string]*catalog.SHA256{"games/film.mkv": cover, "projects/tomb.pdf": catalogtest.Hash("missing")}
		for collection, entries := range map[int64][]summary.Entry{
			1: {
				{Path: "games/Tomba! (USA)", Title: "Tomba!", Subtitle: "PlayStation", Year: 1998, Group: "tomba", Edition: "USA", Fields: map[string]any{"genre": "Żółw"}},
				{Path: "games/film.mkv", Title: "The making of Tomba"},
			},
			2: {{Path: "projects/tomb.pdf", Title: "Grób", Description: "About tombs"}},
		} {
			run, err := s.catalog.NewSummaryRun(t.Context(), collection)
			w.must(err)
			all := make([]catalog.SummaryEntry, len(entries))
			for i, e := range entries {
				all[i].Entry, all[i].PictureHash = e, pictures[e.Path]
			}
			without, err := run.Add(t.Context(), all)
			w.must(errors.Join(err, run.Finish(t.Context(), catalog.Summary{At: time.Now(), GeneratedAt: time.Now()}, func(catalog.Tx) error { return nil })))
			if without != 0 {
				t.Fatalf("%d entries have no file", without)
			}
		}
		s.scan(nil, map[int64][]string{1: {"games/Tomba! (USA)/disc.bin"}})

		tags, err := w.app.EntryPictures(t.Context(), "ps5", []catalog.SHA256{*cover})
		w.must(err)
		picture := "/api/v1/collections/ps5/summary/pictures/" + cover.String() + "?v=" + tags[*cover]
		if body := w.call("GET", picture, "").Body.String(); body != "a film" {
			t.Errorf("the picture is %s", body)
		}
		const name = "PS5 Vol. 1"
		folder := fmt.Sprintf(`{"collection":"ps5","path":%q,"file_id":null,"title":"Tomba!","subtitle":"PlayStation","year":1998,"group":"tomba","edition":"USA","picture":null,`+
			`"tapes":[{"tape":%q,"name":%q,"condition":"ok"}],"on_nas":false,"kept":false}`, w.storage+"/games/Tomba! (USA)", first, name)
		file := fmt.Sprintf(`{"collection":"ps5","path":%q,"file_id":%d,"title":"The making of Tomba","subtitle":"","year":null,"group":"","edition":"","picture":%q,"tapes":[],"on_nas":true,"kept":false}`,
			w.storage+"/games/film.mkv", s.files["games/film.mkv"], picture)
		book := fmt.Sprintf(`{"collection":"books","path":%q,"file_id":%d,"title":"Grób","subtitle":"","year":null,"group":"","edition":"","picture":null,"tapes":[],"on_nas":true,"kept":false}`,
			w.storage+"/projects/tomb.pdf", s.files["projects/tomb.pdf"])
		for query, want := range map[string][]string{
			"q=tomba": {folder, file}, "q=TOMB": {folder, file, book}, "q=1998+usa": {folder}, "q=zolw": {folder}, "q=grob": {book}, "q=tomb&collection=books": {book},
			"q=tomb&tape=" + first: {folder}, "q=disc": nil, "q=mkv": nil, `q="tomba"`: nil,
		} {
			w.want(200, `{"items":[`+strings.Join(want, ",")+`],"next_cursor":null}`, "GET", list+"?"+query, "")
		}
		var titles []string
		for cursor := ""; ; {
			var page struct {
				Items []SummaryEntry
				Next  *string `json:"next_cursor"`
			}
			w.must(json.Unmarshal(w.call("GET", list+"?q=tomb&limit=1&cursor="+url.QueryEscape(cursor), "").Body.Bytes(), &page))
			for _, e := range page.Items {
				titles = append(titles, e.Title)
			}
			if page.Next == nil {
				break
			}
			cursor = *page.Next
		}
		if got := strings.Join(titles, ", "); got != "Tomba!, The making of Tomba, Grób" {
			t.Errorf("page by page: %s", got)
		}

		for _, wrong := range []string{"", "?q=", "?q=+", "?q=" + strings.Repeat("a", catalog.MaxSearch+1), "?q=a&limit=0", "?q=a&cursor=x"} {
			w.wantError(400, "bad_request", "GET", list+wrong, "")
		}
		w.wantError(404, "not_found", "GET", list+"?q=a&collection=none", "")
		w.wantError(404, "not_found", "GET", list+"?q=a&tape=T999", "")
	})
}
