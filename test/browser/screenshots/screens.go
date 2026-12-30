package screenshots

import (
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// Screens are the ones that `make screenshots` renders, in demo mode: every mockup of
// demo.Screens that has a page, in the order of design/README.md, then the other states
// below. Mockup is the name of its file in design/screenshots, without .png.
var Screens = append(mockups(), others...)

// others are pages and states without a mockup of their own.
var others = []Screen{
	{URL: in(fixture.Everyday, routes.DevUI())},
	{URL: in(fixture.Everyday, routes.DevScreens())},
	{URL: in(fixture.Everyday, routes.Tape("T101"))}, // the code on a case leads here
	{URL: in(fixture.Everyday, routes.Tapes())},      // on a phone, the list without a tape
	{URL: in(fixture.Everyday, routes.JobHistory(""))},
	{URL: in(fixture.Everyday, routes.JobLog(56))},
	{URL: in(fixture.Everyday, routes.TapeUnreadable("T001", false, ""))},
	{URL: in(fixture.FreshInstall, routes.Photos("photos"))}, // nothing is on tape
	{URL: in(fixture.Migration, routes.JobInsertTape(58))},   // the tape of another program
	{URL: in(fixture.UsedTape, routes.Overview())},           // the first job asks about the tape in the drive
	{URL: in(fixture.UsedTape, routes.Jobs())},
	{URL: in(fixture.UsedTape, routes.JobInsertTape(1))},
	{URL: in(fixture.UsedTape, routes.SetupFirstTape())},
	{URL: in(fixture.FreshInstall, routes.JobInsertTape(2))},               // nothing is in the drive
	{URL: in(fixture.FreshInstall, routes.Problems())},                     // no problem
	{URL: in(fixture.Everyday, routes.CollectionSummary("projects-docs"))}, // a collection that cannot have an exporter
	{URL: in(fixture.Everyday, routes.CollectionSummaryEntryOpen("retro-games", "", "games/retro/psx/Tomba! (USA)")+
		"&folder=retro-games:/storage/games/retro/psx/Tomba!+(USA)")}, // with a selection
	{URL: in(fixture.AnotherComputer, routes.Jobs())},                              // the job of 52 that writes through the spool
	{URL: in(fixture.LongChain, routes.Jobs())},                                    // files are collected first: the first state of 56
	{URL: in(fixture.ComputerOff, routes.Drives())},                                // the computer of 51 is off
	{URL: in(fixture.ComputerOff, routes.Overview())},                              // the card of 52 is on Overview too
	{URL: in(fixture.LongChain, routes.TapesWith(routes.TapesView{Tape: "T010"}))}, // a tape of the chain of 54
}

func mockups() []Screen {
	var all []Screen
	for _, s := range demo.AllScreens() {
		if s.Page != "" {
			all = append(all, Screen{URL: s.URL(), Mockup: s.Mockup()})
		}
	}
	return all
}

func in(s fixture.Scenario, page string) string { return demo.URL(s, page) }
