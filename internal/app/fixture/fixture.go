// Package fixture has the sample data of the mockups. App stands in for app.App:
// in demo mode, in golden tests and for `make screenshots`. "Sample data and demo
// mode" in AGENTS.md explains how a page gets it.
//
// There are seven scenarios. Each is a household, whose facts are written down once,
// in the file with the name of the scenario: tapes, jobs, collections, what waits,
// places and drives. Everything else follows from them, in household.go: titles,
// states, volumes with their copies, and all totals. So two screens cannot
// contradict each other. A screen that needs more facts adds them in a file of its
// own, and takes from the household what is already there.
//
// Nothing here touches anything real, and nothing ever changes: every action
// returns Refused.
package fixture

import (
	"context"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

// Now is the time in all scenarios.
var Now = time.Date(2026, time.December, 18, 21, 24, 0, 0, time.FixedZone("CET", 60*60))

// Scenario is a household at one moment. Its value is a part of the URLs in demo
// mode.
type Scenario string

const (
	// Everyday is a library after one year. Job 57 writes to T008.
	Everyday Scenario = "everyday"
	// FreshInstall is right after the setup. Job 1 writes the first tape.
	FreshInstall Scenario = "fresh-install"
	// UsedTape is FreshInstall a few minutes earlier: job 1 asks whether it may erase the tape in the
	// drive, which belongs to another program.
	UsedTape Scenario = "used-tape"
	// Migration is Everyday on the day when an LTO-7 drive is connected, with the
	// plan to copy the collections to the LTO-7 tapes T012 to T015.
	Migration Scenario = "migration"
	// AnotherComputer is Everyday with the drive in the computer workshop, which is
	// connected. Job 57 writes through the spool there.
	AnotherComputer Scenario = "another-computer"
	// ComputerOff is AnotherComputer after workshop was switched off. Job 57 and the
	// jobs after it wait for the drive.
	ComputerOff Scenario = "computer-off"
	// LongChain is Everyday with the snapshots of Projects & docs on the tapes T009 to T011, which
	// are one chain. Job 57 collects files in the staging folder, and the tape has not started.
	LongChain Scenario = "long-chain"
)

// Scenarios has all of them, in the order of the switch. Another one needs a line
// here, one in households and a name in web/copy.
var Scenarios = []Scenario{Everyday, FreshInstall, UsedTape, Migration, AnotherComputer, ComputerOff, LongChain}

var households = map[Scenario]func() *household{
	Everyday: everyday, FreshInstall: freshInstall, UsedTape: usedTape, Migration: migration,
	AnotherComputer: anotherComputer, ComputerOff: computerOff, LongChain: longChain,
}

// App has the methods of app.App that pages use, with the same signatures, and
// those that app.App will get later. It is safe for concurrent use.
type App struct {
	scenario Scenario
	home     *household
	// changed returns all changes in the order of the list. They are made up only once,
	// because that takes most of the time of the page What changed.
	changed func() ([]changedRun, error)
}

// Open returns the application in a scenario.
func Open(s Scenario) *App { return with(s, households[s]()) }

func with(s Scenario, h *household) *App {
	a := &App{scenario: s, home: h}
	a.changed = sync.OnceValues(a.allChanges)
	return a
}

// Refused is the answer to every action.
func Refused() error {
	return fault.New(fault.Conflict, "This is demo data, so nothing happens.")
}

// Ready is app.App.Ready. The pages of the setup and all others are there at the same time.
func (a *App) Ready(context.Context, string) error { return nil }

// StillAllowed is app.App.StillAllowed without tokens, which demo mode does not have.
func (a *App) StillAllowed(ctx context.Context) error { return access.Recheck(ctx) }
