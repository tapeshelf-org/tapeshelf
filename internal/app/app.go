// Package app has one method for everything that a user or a script can do. The
// user interface and the API call only this package, so both behave the same.
//
// A method checks nothing about HTTP and formats nothing. It leaves the rules to
// the domain packages, combines what they return, and returns domain structs. An
// error that the user can act on is a *fault.Error, and then nothing has
// changed. See "Errors" in AGENTS.md.
package app

import (
	"context"
	"log/slog"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/idempotency"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking/drivecheck"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/recovery"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ejecting"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
)

// App is the application without any interface to it. It is safe for concurrent
// use.
type App struct {
	versions    Versions
	driveDevice string
	keys        *idempotency.Keys
	drives      *drives.Registry
	jobs        *job.Engine
	tokens      *token.Tokens
	storage     *storageUse // nil without UseStorage
	notifier    *notify.Notifier
	collections *collection.Collections
	catalog     catalogUse
	settings    *settings.Service
	library     *library.Library
	labels      *printing.Printing
	scanner     *scan.Scanner
	previews    *preview.Service    // nil without UsePreviews
	summaries   *describing.Service // nil without UseSummaries
	setup       *setup.Setup
	store       *store.Store
	blank       *blanktape.Finder   // nil without UseBlankTapes
	copies      *copying.Kind       // nil without UseCopies
	restores    *restoring.Kind     // nil without UseRestores
	recovery    *recovery.Recovery  // nil without UseRecovery
	rebuilds    *rebuilding.Kind    // nil without UseRebuilds
	moves       *rebuilding.Mover   // nil without UseMoves
	ejector     *ejecting.Ejector   // nil without UseEjector
	switcher    *switchoff.Switcher // nil without UseSwitcher
	flows       *buffer.Records     // nil without UseFlows
	bus         *events.Bus         // nil without UseEvents
	driveChecks *drivecheck.Kind    // nil without UseDriveChecks
	agents      *remote.Hub         // nil without UseDriveAgents
}

// New returns the application on top of st. The caller starts and stops the
// registry and the jobs. A test that uses no drive or no job may pass nil.
func New(log *slog.Logger, st *store.Store, registry *drives.Registry, jobs *job.Engine, versions Versions) *App {
	return &App{store: st, versions: versions, keys: idempotency.New(log, st), drives: registry, jobs: jobs, tokens: token.New(log, st)}
}

// UseNotifier sets what sends test messages, and knows which channels are set up. Call it
// before anything else.
func (a *App) UseNotifier(n *notify.Notifier) { a.notifier = n }

// UseSettings sets what Settings and ChangeSettings use. Call it before anything
// else.
func (a *App) UseSettings(s *settings.Service) { a.settings = s }

// UseEvents sets where the app tells of changed settings and tokens, whose packages know of no
// events. Call it before anything else.
func (a *App) UseEvents(bus *events.Bus) { a.bus = bus }

// publish does nothing without UseEvents.
func (a *App) publish(e events.Event) {
	if a.bus != nil {
		a.bus.Publish(e)
	}
}

// UseSetup sets what knows whether the setup has ended, which almost everything asks. Call it
// before anything else.
func (a *App) UseSetup(s *setup.Setup) { a.setup = s }

// UseBlankTapes sets what ResolveProblem asks about a tape that may be erased. Call it
// before anything else.
func (a *App) UseBlankTapes(f *blanktape.Finder) { a.blank = f }

// UseEjector sets what ejects a tape that no job needs. Call it before anything else.
func (a *App) UseEjector(e *ejecting.Ejector) { a.ejector = e }

// UseDriveChecks sets what knows which tapes a drive has checked. Call it before anything else.
func (a *App) UseDriveChecks(k *drivecheck.Kind) { a.driveChecks = k }

// Versions are the versions of the installed programs.
type Versions struct {
	Tapeshelf string
	LTFS      string // empty when LTFS is not installed or did not answer
}

// Versions does not change while the process runs.
func (a *App) Versions() Versions { return a.versions }

// Once carries out a request that a client may send more than once with the same
// key. See idempotency.Keys.Do.
func (a *App) Once(ctx context.Context, req idempotency.Request, action func(context.Context) *idempotency.Answer) (*idempotency.Answer, error) {
	return a.keys.Do(ctx, req, action)
}
