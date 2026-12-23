package web

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// A drive that takes the place of another one can close tapes for good, so the button is only where
// somebody reads which ones. In the scenario, those are T008 and T009, which the new LTO-7 drive cannot write.
func TestADriveIsReplacedOnlyWhereItsTapesAreNamed(t *testing.T) {
	t.Parallel()
	pages := pagesOf(fixture.Open(fixture.Migration))
	found := map[string]bool{}
	DemoRoutes(nil, Demo{App: fixture.Open(fixture.Migration)}).Walk(func(pattern string, _ access.Scope, _ ...any) {
		url, isPage := strings.CutPrefix(pattern, "GET ")
		// During the setup there are no tapes yet. The stream of events never ends.
		if !isPage || strings.Contains(url, "{") || strings.HasPrefix(url, routes.Setup()) || strings.HasPrefix(url, "/events") {
			return
		}
		rec := httptest.NewRecorder()
		pages.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			return
		}
		for _, card := range pageAt(t, pages, url).all("article") {
			for _, button := range card.all("button") {
				if !strings.HasSuffix(button.attr("hx-action"), "/adopt") || !strings.Contains(button.attr("hx-vals"), "replace") {
					continue
				}
				found[url] = true
				if says := card.text(); !strings.Contains(says, "No more files go on T008 and T009, which will be closed for good.") {
					t.Errorf("%s has %q and does not name the tapes that this closes: %s", url, button.text(), says)
				}
			}
		}
	})
	// Settings begins with the drives.
	if got := slices.Sorted(maps.Keys(found)); !slices.Equal(got, []string{routes.Settings(), routes.SettingsDrives()}) {
		t.Errorf("a drive can be replaced on %q", got)
	}

	// Overview leads to the card with the button.
	banner := pageAt(t, pages, routes.Overview()).first("#overview-new-drives")
	for _, link := range banner.all("a") {
		if url, card, ok := strings.Cut(link.attr("href"), "#"); ok && url == routes.SettingsDrives() {
			if !strings.Contains(pageAt(t, pages, url).first("#"+card).text(), "Use this drive instead") {
				t.Errorf("%q does not lead to the choice", link.attr("href"))
			}
			return
		}
	}
	t.Errorf("the banner on Overview does not lead to Settings: %s", banner.text())
}
