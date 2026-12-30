package demo

import (
	"fmt"
	"strconv"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/devcatalogue"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// Screen is a mockup of design/screens, and the page of demo mode that was ported from it.
type Screen struct {
	Number int
	File   string // in design/screens, without .html
	Title  string // the column Screen of design/README.md
	// Scenario and Page say where the page is. Page is a URL of the package routes, without
	// the prefix of the scenario, and empty if no address shows the mockup.
	Scenario fixture.Scenario
	Page     string
	// NotServed says why no address shows the mockup.
	NotServed string
	// Unlinked says why no link leads to the page from Overview or the setup of its
	// scenario.
	Unlinked string
}

func served(n int, file, title string, s fixture.Scenario, page string) Screen {
	return Screen{Number: n, File: file, Title: title, Scenario: s, Page: page}
}

func notServed(n int, file, title, why string) Screen {
	return Screen{Number: n, File: file, Title: title, NotServed: why}
}

func (s Screen) unlinked(why string) Screen {
	s.Unlinked = why
	return s
}

// Mockup is the name of the picture of the mockup in design/screenshots, without .png.
func (s Screen) Mockup() string { return fmt.Sprintf("%02d-%s", s.Number, s.File) }

// URL is the address of the page in demo mode, or "" if there is none.
func (s Screen) URL() string {
	if s.Page == "" {
		return ""
	}
	return URL(s.Scenario, s.Page)
}

// Section is a heading of design/README.md with its mockups.
type Section struct {
	Title   string
	Screens []Screen
}

// Screens are all mockups, in the order and with the headings of design/README.md. A test
// compares them with that file, and another one walks from Overview and from the setup
// of each scenario until it has reached every page here. /dev/screens lists them, and
// `make screenshots` puts each page next to its mockup.
var Screens = []Section{
	{"Setup: a fresh install (separate scenario)", []Screen{
		served(1, "SetupDrive", "Setup: drive", fixture.FreshInstall, routes.Setup()),
		served(2, "SetupStorage", "Setup: storage", fixture.FreshInstall, routes.SetupStorage()),
		served(3, "SetupSources", "Setup: your data", fixture.FreshInstall, routes.SetupData()),
		served(4, "SetupAddFolder", "Setup: add folder", fixture.FreshInstall, routes.ChooseFolders(routes.SetupData(), "", "/storage/home/mikolaj/recordings")),
		served(5, "SetupPlan", "Setup: plan", fixture.FreshInstall, routes.SetupPlan()),
		served(6, "SetupFirstTape", "Setup: first tape", fixture.FreshInstall, routes.SetupFirstTape()),
		served(7, "FirstDay", "Overview · after setup", fixture.FreshInstall, routes.Overview()),
	}},
	{"Everyday (one year in)", []Screen{
		served(8, "Home", "Overview", fixture.Everyday, routes.Overview()),
		served(9, "Collections", "Collections", fixture.Everyday, routes.Collections()),
		served(10, "CollectionEdit", "Collection settings", fixture.Everyday, routes.CollectionSettings("retro-games")),
		served(11, "NewCollection", "New collection", fixture.Everyday, routes.CollectionNewWith("/storage/home/shared/scans-1990s")+"&kind=photos&name=Scans+of+family+photos"),
		served(12, "TapesSimple", "Tapes", fixture.Everyday, routes.TapesWith(routes.TapesView{Tape: "T007"})),
		served(44, "JobsBuffer", "Jobs · a buffer would help", fixture.FreshInstall, routes.Jobs()),
		served(45, "Buffer", "A buffer for slow folders", fixture.FreshInstall, routes.SettingsBuffer()),
		served(13, "JobsSimple", "Jobs", fixture.Everyday, routes.Jobs()),
		served(14, "Changes", "What changed", fixture.Everyday, routes.Changes()),
	}},
	{"Browse files, photos, restore, copies and places", []Screen{
		served(15, "CollectionFiles", "Files by collection", fixture.Everyday, routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: "/storage/games/retro/psx", Open: "Final Fantasy VII (USA)", File: 3_196_255})),
		served(16, "TapeFiles", "Files by tape", fixture.Everyday, routes.TapeFiles("T007")),
		served(17, "PhotosBrowse", "Photos", fixture.Everyday, routes.Photos("photos")),
		served(18, "Restore", "Find and restore", fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "DSC_0144", Files: []string{"4020208", "4020209"}})),
		served(19, "Snapshots", "Projects & docs", fixture.Everyday, routes.Snapshots("projects-docs")),
		served(20, "CopyTape", "Copy a tape", fixture.Everyday, routes.TapeCopy("T006")),
		served(21, "Transfers", "Places & trips", fixture.Everyday, routes.Trips()),
		served(22, "LabelsCol", "Print labels", fixture.Everyday, routes.Labels()),
	}},
	{"When something goes wrong", []Screen{
		served(23, "InsertTape", "Jobs · insert a tape", fixture.Everyday, routes.JobInsertTape(58)).
			unlinked("It shows the next job at a later moment, when it waits for a blank tape. In this scenario no job waits for one, so only the notification about it would lead there."),
		served(24, "Problems", "Jobs · problems", fixture.Everyday, routes.Problems()),
		served(25, "TapeLost", "Mark a tape lost", fixture.Everyday, routes.TapeLost("T005")),
		served(26, "Rebuild", "Rebuild a damaged tape", fixture.Everyday, routes.TapeRebuild("T001")),
		served(27, "RebuildCatalog", "Recovery: catalog", fixture.Everyday, routes.Recovery()),
	}},
	{"Settings, and a new drive", []Screen{
		served(28, "Drives", "Settings · drives", fixture.Migration, routes.SettingsDrives()),
		served(29, "SettingsNotify", "Settings · notifications", fixture.Everyday, routes.SettingsNotify()),
		served(30, "SettingsAccess", "Settings · access & API", fixture.Everyday, routes.SettingsAccess()),
		served(31, "SettingsCatalog", "Settings · catalog", fixture.Everyday, routes.SettingsCatalog()),
		served(32, "HomeDrive", "Overview · new drive", fixture.Migration, routes.Overview()),
		served(33, "DriveChange", "Moving to LTO-7", fixture.Migration, routes.Migration()),
		served(34, "MigratePlan", "Move collections", fixture.Migration, routes.MigrationPlan()),
		served(35, "MigrateVerify", "Verify and replace", fixture.Migration, routes.MigrationVerify("ps5")),
	}},
	{"Added later", []Screen{
		served(36, "ChooseItems", "Collection · choose items", fixture.Everyday, routes.CollectionItemsWith("family-archive", routes.ItemsView{
			Folder:  "/storage/movies/family",
			Changes: `[{"path":"/storage/projects/old-2015","choice":"later"},{"item":1,"path":"/storage/movies/family/2026","choice":"later"}]`,
		})),
		served(37, "CollectionSummary", "Summary of a collection", fixture.Everyday, routes.CollectionSummary("retro-games")),
		served(38, "CollectionSummaryFailed", "Summary · the exporter failed", fixture.Migration, routes.CollectionSummaryEntryOpen("retro-games", "", "games/retro/psx/Tomba! (USA)")),
		served(39, "CollectionSummaryList", "Summary · a list", fixture.Everyday, routes.CollectionSummaryEntryOpen("family-archive", "", "home/scans/scan-2207.tif")),
		served(40, "CollectionSummaryNone", "Summary · no exporter", fixture.Everyday, routes.CollectionSummary("ps4")).
			unlinked("Pages link to the summary of a collection only if it has an exporter (docs/product.md, \"The page Summary\"), and PS4 has none."),
		notServed(41, "TapeSummary", "Summary on a tape",
			"The page /_tapeshelf/summary/index.html on the tape itself, which a browser opens without tapeshelf. Summary of a collection has the same page in its frame."),
		served(42, "CollectionSummaryTape", "Summary · one tape", fixture.Everyday, routes.CollectionSummaryEntryOpen("retro-games", "T007", "games/retro/psx/Final Fantasy VII (USA)")),
		served(43, "TapeCase", "The code on a case", fixture.Everyday, routes.Tape("T007")).
			unlinked("The code on the case of the tape leads there. Pages link to the same page of a few other tapes, such as T009 from Projects & docs."),
		served(46, "CollectionSummaryPanel", "Summary · the panel of an entry", fixture.Everyday, routes.CollectionSummaryEntryOpen("retro-games", "", "games/retro/psx/Final Fantasy VII (USA)")),
		notServed(47, "SummaryPanelStates", "Summary · the states of the panel",
			"A sheet with seven states of the panel side by side, not a page. The golden tests of the package summaries render each state."),
		served(48, "RestoreSummaries", "Find and restore · summaries", fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "tomb", Versions: "retro-games:hyb44ulzpumt", Folders: []string{"retro-games:/storage/games/retro/psx/Tomba! (USA)"}})),
		notServed(49, "SummaryPhone", "Find and restore on a phone",
			"A sheet with three windows of 390 px, not a page. Find and restore and Summary of a collection are the pages; TestEveryPageFitsAPhone opens them that narrow."),
		served(50, "RestoreAsOf", "Files → Search, in the past", fixture.Everyday, routes.RestoreWith(routes.RestoreView{
			Collection: "projects-docs", AsOf: "2026-06-30T01:00:00Z", Only: "deleted", Files: []string{"6500004", "6500005"},
		})),
		served(51, "DrivesAgent", "Settings · a drive on another computer", fixture.AnotherComputer, routes.SettingsDrives()),
		served(52, "JobsAgent", "Jobs · the computer with the drive is off", fixture.ComputerOff, routes.Jobs()),
		served(53, "CollectionEditSnapshot", "Collection settings · tapes for a chain", fixture.Everyday, routes.CollectionSettings("projects-docs")),
		served(54, "SnapshotsChain", "Projects & docs · a chain on three tapes", fixture.LongChain,
			routes.SnapshotsFolder("projects-docs", "2026-11-30T01:00:00Z", "/storage/projects/holiday-film")),
		served(55, "TapeLostChain", "Mark a tape lost · in the middle of a chain", fixture.LongChain, routes.TapeLost("T010")),
		notServed(56, "JobsBars", "Jobs · the buffer and the tape",
			"A sheet with five states of the card of a job side by side, not a page. Jobs has the first one in the scenario \"Chain on 3 tapes\" and the second one in \"Another computer\", and the golden tests of the package jobs render each."),
	}},
}

// AllScreens returns the mockups of Screens in one list.
func AllScreens() []Screen {
	var all []Screen
	for _, section := range Screens {
		all = append(all, section.Screens...)
	}
	return all
}

// screenList is Screens for /dev/screens. The addresses begin with their scenario, so they
// are the same in every one.
func screenList() []devcatalogue.ScreenSection {
	var all []devcatalogue.ScreenSection
	for _, section := range Screens {
		list := devcatalogue.ScreenSection{Title: section.Title}
		for _, s := range section.Screens {
			vm := devcatalogue.ScreenVM{
				Number: strconv.Itoa(s.Number), File: s.File, Title: s.Title, URL: s.URL(),
			}
			if s.Scenario != "" {
				vm.Scenario = copy.DemoScenario(string(s.Scenario))
			}
			if s.NotServed != "" {
				vm.Note = "Not served. " + s.NotServed
			} else if s.Unlinked != "" {
				vm.Note = "No link leads here. " + s.Unlinked
			}
			list.Screens = append(list.Screens, vm)
		}
		all = append(all, list)
	}
	return all
}
