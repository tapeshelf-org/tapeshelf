package screenshots

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// Screens are the ones that `make screenshots` renders, in demo mode: all mockups in the
// order of design/README.md, except those of NotServed. Those that are not ported yet show a
// placeholder. Mockup is the name of its file in design/screenshots, without .png.
var Screens = []Screen{
	{URL: in(fixture.Everyday, routes.DevUI())},
	{URL: in(fixture.Everyday, routes.Tape("T101"))}, // the code on a case leads here
	{URL: in(fixture.Everyday, routes.Tapes())},      // on a phone, the list without a tape
	{URL: in(fixture.Everyday, routes.JobHistory(""))},
	{URL: in(fixture.Everyday, routes.JobLog(56))},
	{URL: in(fixture.Everyday, routes.TapeUnreadable("T001", false, ""))},
	{URL: in(fixture.Everyday, routes.CollectionSettings("projects-docs"))}, // the settings of a snapshot

	{URL: in(fixture.FreshInstall, routes.Setup()), Mockup: "01-SetupDrive"},
	{URL: in(fixture.FreshInstall, routes.SetupStorage()), Mockup: "02-SetupStorage"},
	{URL: in(fixture.FreshInstall, routes.SetupData()), Mockup: "03-SetupSources"},
	{URL: in(fixture.FreshInstall, routes.SetupFoldersWith(routes.FoldersView{Collection: "family-archive", Folder: "/storage/home/mikolaj/recordings"})), Mockup: "04-SetupAddFolder"},
	{URL: in(fixture.FreshInstall, routes.SetupPlan()), Mockup: "05-SetupPlan"},
	{URL: in(fixture.FreshInstall, routes.SetupFirstTape()), Mockup: "06-SetupFirstTape"},
	{URL: in(fixture.FreshInstall, routes.Overview()), Mockup: "07-FirstDay"},

	{URL: in(fixture.Everyday, routes.Overview()), Mockup: "08-Home"},
	{URL: in(fixture.Everyday, routes.Collections()), Mockup: "09-Collections"},
	{URL: in(fixture.Everyday, routes.CollectionSettings("retro-games")), Mockup: "10-CollectionEdit"},
	{URL: in(fixture.Everyday, routes.CollectionNewWith("/storage/home/shared/scans-1990s")+"&kind=photos&name=Scans+of+family+photos"), Mockup: "11-NewCollection"},
	{URL: in(fixture.Everyday, routes.TapesWith(routes.TapesView{Tape: "T007"})), Mockup: "12-TapesSimple"},
	{URL: in(fixture.Everyday, routes.Jobs()), Mockup: "13-JobsSimple"},
	{URL: in(fixture.Everyday, routes.Changes()), Mockup: "14-Changes"},

	{URL: in(fixture.Everyday, routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: "/storage/games/retro/psx", Open: "Final Fantasy VII (USA)", File: 3_196_255})), Mockup: "15-CollectionFiles"},
	{URL: in(fixture.Everyday, routes.TapeFiles("T007")), Mockup: "16-TapeFiles"},
	{URL: in(fixture.Everyday, routes.Photos("photos")), Mockup: "17-PhotosBrowse"},
	{URL: in(fixture.FreshInstall, routes.Photos("photos"))}, // nothing is on tape
	{URL: in(fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "DSC_0144", Files: []string{"4020208", "4020209"}})), Mockup: "18-Restore"},
	{URL: in(fixture.Everyday, routes.Snapshots("projects-docs")), Mockup: "19-Snapshots"},
	{URL: in(fixture.Everyday, routes.TapeCopy("T006")), Mockup: "20-CopyTape"},
	{URL: in(fixture.Everyday, routes.Trips()), Mockup: "21-Transfers"},
	{URL: in(fixture.Everyday, routes.Labels()), Mockup: "22-LabelsCol"},

	{URL: in(fixture.Everyday, routes.JobInsertTape(58)), Mockup: "23-InsertTape"},
	{URL: in(fixture.Migration, routes.JobInsertTape(58))},   // the tape of another program
	{URL: in(fixture.FreshInstall, routes.JobInsertTape(2))}, // nothing is in the drive
	{URL: in(fixture.Everyday, routes.Problems()), Mockup: "24-Problems"},
	{URL: in(fixture.FreshInstall, routes.Problems())}, // no problem
	{URL: in(fixture.Everyday, routes.TapeLost("T005")), Mockup: "25-TapeLost"},
	{URL: in(fixture.Everyday, routes.TapeRebuild("T001")), Mockup: "26-Rebuild"},
	{URL: in(fixture.Everyday, routes.Recovery()), Mockup: "27-RebuildCatalog"},

	{URL: in(fixture.Migration, routes.SettingsDrives()), Mockup: "28-Drives"},
	{URL: in(fixture.Everyday, routes.SettingsNotify()), Mockup: "29-SettingsNotify"},
	{URL: in(fixture.Everyday, routes.SettingsAccess()), Mockup: "30-SettingsAccess"},
	{URL: in(fixture.Everyday, routes.SettingsCatalog()), Mockup: "31-SettingsCatalog"},
	{URL: in(fixture.Migration, routes.Overview()), Mockup: "32-HomeDrive"},
	{URL: in(fixture.Migration, routes.Migration()), Mockup: "33-DriveChange"},
	{URL: in(fixture.Migration, routes.MigrationPlan()), Mockup: "34-MigratePlan"},
	{URL: in(fixture.Migration, routes.MigrationVerify("ps5")), Mockup: "35-MigrateVerify"},

	{URL: in(fixture.Everyday, routes.CollectionItemsWith("family-archive", routes.ItemsView{
		Folder:  "/storage/movies/family",
		Changes: `[{"path":"/storage/projects/old-2015","choice":"later"},{"item":1,"path":"/storage/movies/family/2026","choice":"later"}]`,
	})), Mockup: "36-ChooseItems"},

	{URL: in(fixture.Everyday, routes.CollectionSummary("retro-games")), Mockup: "37-CollectionSummary"},
	{URL: in(fixture.Migration, routes.CollectionSummary("retro-games")), Mockup: "38-CollectionSummaryFailed"},
	{URL: in(fixture.Everyday, routes.CollectionSummary("family-archive")), Mockup: "39-CollectionSummaryList"},
	{URL: in(fixture.Everyday, routes.CollectionSummary("ps4")), Mockup: "40-CollectionSummaryNone"},
	{URL: in(fixture.Everyday, routes.CollectionSummary("projects-docs"))}, // a collection that cannot have an exporter
	{URL: in(fixture.Everyday, routes.CollectionSummaryOfTape("retro-games", "T007")), Mockup: "42-CollectionSummaryTape"},
	{URL: in(fixture.Everyday, routes.CollectionSummaryEntryOpen("retro-games", "", "games/retro/psx/Final Fantasy VII (USA)")), Mockup: "46-CollectionSummaryPanel"},
	{URL: in(fixture.Everyday, routes.CollectionSummaryEntryOpen("retro-games", "", "games/retro/psx/Tomba! (USA)")+"&folder=retro-games:/storage/games/retro/psx/Tomba!+(USA)")}, // with a selection
	{URL: in(fixture.Everyday, routes.Tape("T007")), Mockup: "43-TapeCase"},
	{URL: in(fixture.FreshInstall, routes.Jobs()), Mockup: "44-JobsBuffer"},
	{URL: in(fixture.FreshInstall, routes.SettingsBuffer()), Mockup: "45-Buffer"},
	{URL: in(fixture.Everyday, routes.RestoreWith(routes.RestoreView{
		Collection: "projects-docs", AsOf: "2026-06-30T01:00:00Z", Only: "deleted", Files: []string{"6500004", "6500005"},
	})), Mockup: "50-RestoreAsOf"},
	{URL: in(fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "tomb", Versions: "retro-games:hyb44ulzpumt", Folders: []string{"retro-games:/storage/games/retro/psx/Tomba! (USA)"}})), Mockup: "48-RestoreSummaries"},
}

// NotServed are the mockups of pages that no address of tapeshelf shows, without .png. 41 is
// /_tapeshelf/summary/index.html, which a browser opens from the tape. It is the page that
// "37-CollectionSummary" has in its frame, with another head. TestThePageOnATapeWithPhotos
// opens it from a tape. 47 and 49 are sheets with several states and windows. 51 and 52 have a drive
// on another computer, which no scenario has; the golden tests of the packages settings, jobs and
// elsewhere render their states.
var NotServed = []string{"41-TapeSummary", "47-SummaryPanelStates", "49-SummaryPhone", "51-DrivesAgent", "52-JobsAgent"}

func in(s fixture.Scenario, page string) string { return demo.URL(s, page) }
