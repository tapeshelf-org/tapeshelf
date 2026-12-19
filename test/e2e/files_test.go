package e2e

import (
	"net/url"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// What a scan has found can be browsed and searched, also when the catalog is from a
// version without the index, which the server then makes.
func TestFindFiles(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 6) // 126 files, so that the index has a complete block
		id := s.collect("Games", collection.Archive, "games")
		s.scan()
		find := func() {
			t.Helper()
			found := get[struct{ Items []api.File }](s, "/api/v1/search?q="+url.QueryEscape("SCREENSHOT-07 europe 02"))
			if len(found.Items) != 1 || found.Items[0].Path != s.nas.path("games/Game 02 (Europe)/media/screenshot-07.png") {
				t.Errorf("the search finds %+v", found.Items)
			}
		}
		find()
		list := get[struct{ Items []api.FolderEntry }](s, "/api/v1/collections/"+id+"/files?path="+url.QueryEscape(s.nas.path("games")))
		if len(list.Items) != 6 || list.Items[0].Folder == nil || list.Items[0].Folder.Files != 21 || list.Items[0].Folder.ItemID == nil {
			t.Errorf("the folder has %+v", list.Items)
		}

		progress := func() int64 {
			t.Helper()
			next, err := s.process.store.Read().GetSearchProgress(t.Context())
			s.must(err)
			return next
		}
		made := progress()
		s.must(s.process.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetSearchProgress(t.Context(), 1) }))
		s.restart()
		s.pass(time.Second)
		if got := progress(); got != made || made < 2 {
			t.Errorf("after the start, the index goes to block %d, want %d", got, made)
		}
		find()
	})
}
