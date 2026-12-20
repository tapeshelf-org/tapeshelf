package e2e

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// A game was renamed after a tape had it. The page and the API find its tape under the new name,
// the plan says what comes back, and a restore brings it there. internal/collection tests the
// other ways in which a folder can be renamed.
func TestARenamedFolderComesBack(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		slug := s.games()
		s.insert(s.blank())
		s.wait(s.archive(slug), "done")
		const was, now = "games/Game 01 (Europe)", "games/Game 01 (World)"
		original := s.nas.content(was)
		s.must(os.Rename(s.nas.path(was), s.nas.path(now)))
		s.scan()

		folders := get[struct{ Items []api.FolderEntry }](s, "/api/v1/collections/"+slug+"/files?path="+s.nas.path("games")).Items
		at := slices.IndexFunc(folders, func(f api.FolderEntry) bool { return f.Folder.Name == "Game 01 (World)" })
		renamed := *folders[at].Folder
		// The empty file in it needs no tape.
		if on := renamed.OnTapes; len(on) != 1 || on[0].Tape != "T001" || renamed.Status != "on_tape" || on[0].Files != renamed.Files-1 || on[0].SizeBytes != renamed.SizeBytes {
			t.Errorf("the renamed folder is %+v", renamed)
		}

		restore := object{"kind": "restore", "folders": []object{{"collection": slug, "path": s.nas.path(now)}}, "to": s.nas.path("back")}
		plan := send[api.RestorePlan](s, http.MethodPost, "/api/v1/jobs?dry_run=true", restore)
		if plan.Files != int64(len(original)) || plan.Bytes != renamed.SizeBytes || plan.Estimated || len(plan.Tapes) != 1 || plan.Tapes[0].ID != "T001" {
			t.Errorf("the plan is %+v", plan)
		}
		s.restore(restore)
		back := s.nas.content("back")
		for name, content := range original {
			if got, ok := back["back/"+now+strings.TrimPrefix(name, was)]; !ok || got != content {
				t.Errorf("%s has not come back as it was", name)
			}
		}
		if len(back) != len(original) {
			t.Errorf("%d files have come back, want %d", len(back), len(original))
		}

		ask := func(url string) string {
			page, err := s.process.request(http.MethodGet, url, nil)
			s.must(err)
			return string(page)
		}
		list := ask(routes.CollectionFilesWith(slug, routes.FilesView{Folder: s.nas.path("games")}))
		if row, _, _ := strings.Cut(list[strings.LastIndex(list, "Game 01 (World)"):], "</tr>"); !strings.Contains(row, "T001") {
			t.Errorf("the list of files does not say that T001 has the folder:\n%s", row)
		}
		chosen := ask(routes.RestoreWith(routes.RestoreView{Folders: []string{slug + ":" + s.nas.path(now)}}))
		if !strings.Contains(chosen, "T001") || strings.Contains(chosen, copy.RestoreNothingHere) || strings.Contains(chosen, copy.RestoreGiveUp) {
			t.Error("Find and restore does not bring back the folder from T001")
		}
	})
}
