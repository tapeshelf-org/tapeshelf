package screenshots

import (
	"fmt"
	"path"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// Year are the pages that `make screenshots-year` renders on a real server with what TestAYear
// leaves (test/e2e): its tapes, collections, jobs and snapshots. storage is the storage folder of
// that server. Each page is next to its mockup and to the same mockup in demo mode; a page without
// a mockup is next to a page of demo mode that shows the same state, if there is one.
//
// The ids are those that the year leaves, so a change of TestAYear can change them. A page that
// does not exist any more then reports its status.
func Year(storage string) []Screen {
	games, docs := path.Join(storage, "games"), path.Join(storage, "docs")
	return []Screen{
		mockup(8, routes.Overview()),
		mockup(9, routes.Collections()),
		mockup(10, routes.CollectionSettings("games")),
		mockup(11, routes.CollectionNew()),
		mockup(12, routes.TapesWith(routes.TapesView{Tape: "T006"})),
		mockup(13, routes.Jobs()),
		mockup(14, routes.Changes()),
		mockup(15, routes.CollectionFilesWith("games", routes.FilesView{Folder: games, Open: "Game 08 (Europe)"})),
		mockup(16, routes.TapeFiles("T006")),
		mockup(17, routes.Photos("photos")),
		mockup(18, routes.RestoreWith(routes.RestoreView{Text: "DSC_0001"})),
		mockup(20, routes.TapeCopy("T010")), // Films have one copy
		mockup(21, routes.Trips()),
		mockup(22, routes.Labels()),
		mockup(24, routes.Problems()),
		mockup(25, routes.TapeLost("T002")),
		mockup(26, routes.TapeRebuild("T001")), // lost in July
		mockup(27, routes.Recovery()),          // after the recovery of November
		mockup(28, routes.SettingsDrives()),
		mockup(29, routes.SettingsNotify()),
		mockup(30, routes.SettingsAccess()),
		mockup(31, routes.SettingsCatalog()),
		mockup(33, routes.Migration()),
		mockup(34, routes.MigrationPlan()),
		mockup(36, routes.CollectionItemsWith("games", routes.ItemsView{Folder: games})),
		mockup(37, routes.CollectionSummary("games")),
		mockup(40, routes.CollectionSummary("films")),
		mockup(42, routes.CollectionSummaryEntryOpen("games", "T006", "games/Game 08 (Europe)")),
		mockup(43, routes.Tape("T101")),
		mockup(46, routes.CollectionSummaryEntryOpen("games", "", "games/Game 08 (Europe)")),
		mockup(48, routes.RestoreWith(routes.RestoreView{Text: "game"})),
		mockup(50, routes.RestoreWith(routes.RestoreView{Collection: "projects-docs", AsOf: "2025-12-29T08:01:03Z", Only: "deleted"})),
		mockup(54, routes.Snapshots("projects-docs")), // on T007 and T011, and the second copy on T101
		mockup(55, routes.TapeLost("T007")),

		// Other states, which no mockup shows.
		beside(routes.TapesWith(routes.TapesView{Tape: "T001"}), ""), // lost
		beside(routes.TapesWith(routes.TapesView{Tape: "T003"}), ""), // replaced by its rebuild
		beside(routes.TapesWith(routes.TapesView{Tape: "T009"}), in(fixture.Everyday, routes.TapesWith(routes.TapesView{Tape: "T008"}))),
		beside(routes.TapeUnreadable("T003", false, ""), in(fixture.Everyday, routes.TapeUnreadable("T001", false, ""))),
		beside(routes.Tape("T001"), ""),
		beside(routes.JobHistory(""), in(fixture.Everyday, routes.JobHistory(""))),
		beside(routes.JobLog(30), in(fixture.Everyday, routes.JobLog(56))), // a rebuild
		beside(routes.JobLog(34), ""),                                      // a restore of an old state
		beside(routes.CollectionSettings("projects-docs"), in(fixture.Everyday, routes.CollectionSettings("projects-docs"))),
		beside(routes.CollectionSettings("photos"), in(fixture.Everyday, routes.CollectionSettings("photos"))),
		beside(routes.CollectionFilesWith("projects-docs", routes.FilesView{Folder: docs}), ""),
		beside(routes.CollectionItemsWith("photos", routes.ItemsView{Folder: path.Join(storage, "photos")}), ""),
		beside(routes.TapeFiles("T101"), in(fixture.Everyday, routes.TapeFiles("T009"))), // a chain of snapshots
		beside(routes.SettingsBuffer(), in(fixture.Everyday, routes.SettingsBuffer())),
	}
}

// mockup is a page of a real server that was ported from the mockup with this number.
func mockup(number int, page string) Screen {
	for _, s := range demo.AllScreens() {
		if s.Number == number {
			return Screen{URL: page, Mockup: s.Mockup(), Demo: s.URL()}
		}
	}
	panic(fmt.Sprintf("there is no mockup %d", number))
}

// beside is a page of a real server without a mockup, next to the page of demo mode at demoURL,
// if there is one.
func beside(page, demoURL string) Screen { return Screen{URL: page, Demo: demoURL} }
