package e2e

import (
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// A game that was renamed before a tape had it comes back once, under its new name. One that was
// renamed after that comes back under both, because both are what the tape and the NAS have had.
// tapeshelf still knows where each old name has gone.
func TestRenamedBeforeAndAfterItWasWritten(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		rename := func(from, to string) {
			t.Helper()
			s.must(os.Rename(s.nas.path("games/"+from), s.nas.path("games/"+to)))
			s.scan()
		}
		slug := s.games()
		rename("Game 01 (Europe)", "Game 01 (World)")
		tp := s.blank()
		s.insert(tp)
		s.wait(s.archive(slug), "done")
		rename("Game 02 (Europe)", "Game 02 (World)")
		s.nas.games("games/more", 1) // so that the manifest is written once more
		s.scan()
		s.wait(s.archive(slug), "done")

		restore := func(folder string) (items []string) {
			t.Helper()
			s.wait(s.queue("restore", object{"folders": []object{{"collection": slug, "path": s.nas.path(folder)}}, "to": s.nas.path("back")}), "done")
			for name := range maps.Keys(s.nas.content("back")) {
				items = append(items, strings.Split(strings.TrimPrefix(name, "back/games/"), "/")[0])
			}
			s.must(os.RemoveAll(s.nas.path("back")))
			slices.Sort(items)
			return slices.Compact(items)
		}
		if got, want := restore("games"), []string{"Game 01 (World)", "Game 02 (Europe)", "Game 02 (World)", "more"}; !slices.Equal(got, want) {
			t.Errorf("the folder brings back %q, want %q", got, want)
		}

		var listed []string
		folder, err := ontape.Open(t.Context(), onTape{tp})
		s.must(err)
		s.must(folder.Manifest(t.Context(), func(l ontape.Line) error {
			listed = append(listed, strings.Split(l.Path, "/")[1])
			return nil
		}))
		slices.Sort(listed)
		if got, want := slices.Compact(listed), []string{"Game 01 (World)", "Game 02 (Europe)", "Game 02 (World)", "more"}; !slices.Equal(got, want) {
			t.Errorf("the manifest has %q, want %q", got, want)
		}

		// Whoever looks for the old name learns where it is now.
		const gone = "games/Game 01 (Europe)/disc.iso"
		known, err := catalog.New(s.process.store).FilesAt(t.Context(), slug, []string{gone})
		s.must(err)
		old := known[gone].ID
		alone := object{"kind": "restore", "files": []object{{"id": old}}, "to": s.nas.path("back")}
		if _, err := s.process.request(http.MethodPost, "/api/v1/jobs", alone); err == nil || !strings.Contains(err.Error(), `"code":"conflict"`) || !strings.Contains(err.Error(), "Game 01 (World)/disc.iso”, and no tape has anything under the old path") {
			t.Errorf("the old file alone is answered with %v", err)
		}
		for _, url := range []string{
			routes.RestoreWith(routes.RestoreView{Text: "Game 01 (Europe)/disc.iso"}),
			routes.CollectionFilesWith(slug, routes.FilesView{Folder: s.nas.path("games/Game 01 (Europe)"), File: old}),
		} {
			page, err := s.process.request(http.MethodGet, url, nil)
			s.must(err)
			if !strings.Contains(string(page), "no tape has anything under this path") || !strings.Contains(string(page), "Game 01 (World)/disc.iso") {
				t.Errorf("%s does not say where the file has gone", url)
			}
		}
	})
}
