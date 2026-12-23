package web

import (
	"context"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// changedApp is the sample data with other collections and tapes. Several pages show the same
// thing, and these tests compare what they say about it.
type changedApp struct {
	*fixture.App
	collections func([]collection.Collection)
	tapes       func([]library.Tape)
}

func (a changedApp) Collections(ctx context.Context) ([]collection.Collection, error) {
	all, err := a.App.Collections(ctx)
	if a.collections != nil {
		a.collections(all)
	}
	return all, err
}

func (a changedApp) Collection(ctx context.Context, id string) (*collection.Collection, error) {
	all, err := a.Collections(ctx)
	if i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == id }); err == nil && i >= 0 {
		return &all[i], nil
	}
	return a.App.Collection(ctx, id)
}

func (a changedApp) Tapes(ctx context.Context) ([]library.Tape, error) {
	all, err := a.App.Tapes(ctx)
	if a.tapes != nil {
		a.tapes(all)
	}
	return all, err
}

func (a changedApp) CopiesNotQueued(context.Context) ([]app.CopyDue, error) { return nil, nil }

var (
	tag    = regexp.MustCompile(`<[^>]*>`)
	spaces = regexp.MustCompile(`\s+`)
)

// textOf returns the element with an id of a page as text, also what only a screen reader says.
// The text begins after from and ends before until.
func textOf(t *testing.T, pages http.Handler, url, from, until string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	pages.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	_, body, found := strings.Cut(rec.Body.String(), from)
	if rec.Code != http.StatusOK || !found {
		t.Fatalf("%s has the status %d and has %q: %t", url, rec.Code, from, found)
	}
	if body, _, found = strings.Cut(body, until); !found {
		t.Fatalf("%s does not have %q after %q", url, until, from)
	}
	return html.UnescapeString(spaces.ReplaceAllString(tag.ReplaceAllString(body, " "), " "))
}

func pagesOf(a App) http.Handler {
	return accesstest.As(accesstest.Owner, DemoRoutes(slog.New(slog.DiscardHandler), Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()}))
}

// Every page that shows a volume says the same about its copies, and none counts one that is not
// finished. PS4 Vol. 2 on T004 keeps two.
func TestEveryPageCountsTheSameCopies(t *testing.T) {
	t.Parallel()
	first := library.Copy{Number: 1, Tape: "T004", Place: "home", State: library.CopyWritten}
	second := func(state library.CopyState, change func(*library.Copy)) []library.Copy {
		c := library.Copy{Number: 2, Tape: "T104", Place: "family-house", State: state}
		if change != nil {
			change(&c)
		}
		return []library.Copy{first, c}
	}
	const without = "Still without a second copy: Vol. 2"
	for _, tt := range []struct {
		name     string
		copies   []library.Copy
		older    []library.OlderCopy
		only     bool
		good     int
		tapes    string // the title in the details of the tape, and the line of the page Files
		list     string // of the page Tapes
		card     string // on the page Collections
		overview string
		settings string // "" if the volume has its copies or a job for them
	}{
		{"complete", second(library.CopyWritten, nil), nil, false, 2, "2 copies, as the collection asks", "2/2", "2 copies", "2 of 2 copies", ""},
		{"queued", second(library.CopyQueued, nil), nil, false, 1, "Copy 2 is in the queue", "1/2 · queued", "copy 2 queued · T104", "1 of 2 copies, the next one is queued", ""},
		{"being written", second(library.CopyWritten, func(c *library.Copy) { c.Incomplete, c.Job, c.Works = true, 57, true }), nil, false,
			1, "Copy 2 is being made", "1/2 · being made", "copy 2 being made", "1 of 2 copies, the next one is being made", without},
		{"its job is paused", second(library.CopyWritten, func(c *library.Copy) { c.Incomplete, c.Job = true, 57 }), nil, false,
			1, "Copy 2 is not finished", "1/2 · job waits", "copy 2 not finished", "1 of 2 copies", without},
		{"cancelled halfway", second(library.CopyWritten, func(c *library.Copy) { c.Incomplete = true }), nil, false,
			1, "Copy 2 is not finished", "1/2 · not finished", "copy 2 not finished", "1 of 2 copies", without},
		{"cancelled halfway in place of a lost one", second(library.CopyQueued, func(c *library.Copy) { c.Incomplete = true }), nil, false,
			1, "Copy 2 is not finished", "1/2 · not finished", "copy 2 not finished", "1 of 2 copies", without},
		{"lost", second(library.CopyLost, nil), nil, false, 1, "Copy 2 is missing", "1/2 · not queued", "copy 2 lost", "1 of 2 copies", without},
		{"only an older one", []library.Copy{{Number: 1, State: library.CopyLost, Tape: "T090"}}, []library.OlderCopy{{Copy: first, Name: "PS4 Vol. 2"}}, true,
			0, "", "–", "", "0 of 1 copy", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := changedApp{App: fixture.Open(fixture.Everyday), collections: func(all []collection.Collection) {
				for i := range all {
					if all[i].ID == "ps4" {
						v := slices.Clone(all[i].Volumes)
						v[1].Copies, v[1].Older, v[1].OnlyOlder = tt.copies, tt.older, tt.only
						if got := v[1].GoodCopies(); got != tt.good {
							t.Errorf("GoodCopies is %d, want %d", got, tt.good)
						}
						all[i].Volumes = v
					}
				}
			}, tapes: func(all []library.Tape) {
				if i := slices.IndexFunc(all, func(one library.Tape) bool { return one.ID == "T004" }); tt.only {
					all[i].PartOf, all[i].PartOfIs = "T090", library.Lost
				}
			}}
			pages := pagesOf(a)
			has := func(page, text, want string) {
				t.Helper()
				if !strings.Contains(text, want) {
					t.Errorf("%s does not say %q: %s", page, want, text)
				}
			}
			panel := textOf(t, pages, routes.TapesWith(routes.TapesView{Tape: "T004"}), `id="tapes-panel-T004"`, "</section>")
			files := textOf(t, pages, routes.TapeFiles("T004"), `id="files-tape-panel-T004"`, "</section>")
			has("Tapes, the details", panel, tt.tapes)
			has("Files", files, tt.tapes)
			if tt.tapes == "" && strings.Contains(files, "Copies") {
				t.Errorf("Files says something about copies that Tapes does not: %s", files)
			}
			if tt.good < 2 && strings.Contains(files, "T104") {
				t.Errorf("Files names the tape of a copy that does not count: %s", files)
			}
			has("Tapes, the list", textOf(t, pages, routes.Tapes(), `id="tapes-list-row-T004"`, "</tr>"), tt.list)
			has("Collections", textOf(t, pages, routes.Collections(), `id="collections-list-ps4"`, "</article>"), tt.card)
			// The words after the number are those about the next copy, or the size of the next volume.
			_, volume, _ := strings.Cut(textOf(t, pages, routes.Overview(), `id="overview-collections-ps4"`, "</section>"), " Vol. 2 ")
			has("Overview", volume, tt.overview)
			if says, about := strings.Contains(tt.overview, "the next one"), strings.Contains(volume, "the next one"); says != about {
				t.Errorf("Overview says something else about the next copy: %s", volume)
			}
			settings := textOf(t, pages, routes.CollectionSettings("ps4"), "<main", "</main>")
			if tt.settings != "" {
				has("the settings", settings, tt.settings)
			} else if strings.Contains(settings, "Still without") {
				t.Errorf("the settings say that a copy is missing")
			}
		})
	}
}

// T001 has to be read back in the sample data, and both pages say so with the same words.
func TestADueCheckIsOnBothPages(t *testing.T) {
	t.Parallel()
	pages := pagesOf(changedApp{App: fixture.Open(fixture.Everyday)})
	const line = "Last check Dec 9, 2025 · written and read back, 96 of 96 items OK. The next one has been due since Dec 9."
	for url, id := range map[string]string{routes.TapesWith(routes.TapesView{Tape: "T001"}): "tapes-panel-T001", routes.TapeFiles("T001"): "files-tape-panel-T001"} {
		if text := textOf(t, pages, url, `id="`+id+`"`, "</section>"); !strings.Contains(text, line) {
			t.Errorf("%s does not say %q: %s", url, line, text)
		}
	}
}
