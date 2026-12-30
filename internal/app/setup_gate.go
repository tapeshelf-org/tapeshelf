package app

import (
	"context"
	"maps"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/recovery"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/cleaning"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
)

// duringSetup is the only list of what works before the setup has ended. Everything else
// leads back to the setup: a page that nobody has thought of is not shown, and an action does
// nothing. docs/product.md, "Setup and first day", has the rule for the user.
//
// A pattern is that of the user interface. The twin of an action in the API has the same one
// after /api/v1, so it follows the same rule. A script can read everything at any time, as
// reading changes nothing, so a GET is here only for its page.
var duringSetup = []struct {
	why      string
	patterns []string
}{
	{"the five steps and their dialogs", []string{
		"GET /setup", "GET /setup/storage", "GET /setup/data", "GET /setup/plan", "GET /setup/first-tape",
		"GET /collections/folders/tree", "POST /collections/folders/chosen",
	}},
	{"nobody must be stuck in the setup", []string{"POST /setup/complete"}},
	{"the list of the first day can be closed before there is one, which does no harm", []string{"POST /setup/checklist/hide"}},
	{"Setup drive tests the drive, and the test may need a cleaning cartridge or another tape", []string{
		"POST /drives/{id}/test", "POST /drives/{id}/clean", "POST /drives/{id}/eject",
	}},
	{"the test of the drive is a job, which somebody has to be able to see, stop and go on with", []string{
		"GET /jobs", "GET /jobs/history", "GET /jobs/{id}/insert-tape", "DELETE /jobs/{id}",
		"POST /jobs/{id}/pause", "POST /jobs/{id}/resume", "POST /jobs/{id}/cancel", "POST /jobs/{id}/run-now",
		"POST /jobs/{id}/move", "POST /jobs/{id}/skip", "POST /jobs/{id}/snooze",
	}},
	{"QueueJob decides by the kind of the job; see startsDuringSetup", []string{"POST /jobs"}},
	{"a test asks there whether it may erase a tape, and a scan says there what it could not read", []string{
		"GET /problems", "POST /problems/{id}/resolve", "POST /scan/confirm-deleted",
	}},
	{"Setup storage measures the mounts, and says if a source needs a buffer", []string{"POST /storage/mounts/check", "GET /drives/buffer", "GET /settings/buffer", "POST /storage/buffer/check", "POST /storage/buffer/answer"}},
	{"Setup data looks for collections, and makes and changes them", []string{
		"POST /scan", "POST /scan/cancel", "POST /setup/suggestions/{id}/accept", "DELETE /setup/suggestions/{id}/accept",
		"PUT /storage/exclusions",
		"GET /collections", "GET /collections/new", "GET /collections/{id}/settings", "GET /collections/{id}/items",
		"POST /collections", "POST /collections/preview", "PATCH /collections/{id}", "DELETE /collections/{id}",
		"POST /collections/{id}/folders", "POST /collections/{id}/folders/batch", "DELETE /collections/{id}/folders/{fid}", "POST /collections/{id}/stop",
		"POST /collections/{id}/items", "POST /collections/{id}/choice",
	}},
	{"Setup plan", []string{"PUT /plan", "POST /plan/reset", "PUT /inventory/blank-tapes"}},
	{"Setup plan and Setup first tape lead to the notifications and the labels", []string{
		"GET /labels", "PUT /labels/layouts/{kind}", "PUT /labels/case-form", "POST /labels/sheet",
		"GET /labels/pdf", "POST /labels/pdf", "GET /labels/test-print", "POST /labels/test-print",
	}},
	{"the settings can be needed for any step, also the password of a share or a token", []string{
		"GET /settings", "GET /settings/notifications", "GET /settings/catalog", "GET /collections/{id}/previews/delete", "GET /drives", "GET /settings/drives", "GET /settings/access",
		"PATCH /settings", "POST /settings/notifications/test", "POST /catalog/backup",
		"POST /tokens", "DELETE /tokens/{id}",
	}},
	{"the second copy of a collection goes to a place, and Setup data leads to where one is added", []string{"GET /trips", "POST /places", "PATCH /places/{id}", "DELETE /places/{id}"}},
	{"a drive writes nothing without a role, and a new one has none", []string{"POST /drives/{id}/adopt", "PATCH /drives/{id}"}},
	{"the drive can be in another computer, which has a token from before the catalog was lost", []string{"POST /drive-agents/knocking/{id}/accept"}},
	{"the other way to begin: the catalog comes from the tapes", []string{
		"GET /recovery", "POST /recovery/read-tape", "POST /recovery/skip-tape", "POST /recovery/start-fresh",
	}},
	{"every page needs them, also the one that refuses a request", []string{"GET /static/{version}/{path...}", "GET /events", "GET /frag/{name}"}},
	{"they are for developers, and exist only with TAPESHELF_DEV=1", []string{
		"GET /dev/ui", "POST /dev/ui/{id}/{verb}", "DELETE /dev/ui/{id}", "PUT /dev/ui/queue",
		"GET /dev/ui/dialog", "GET /dev/ui/folders", "GET /dev/ui/chosen",
		"GET /dev/drive", "POST /dev/drive/drives", "POST /dev/drive/tapes", "POST /dev/drive/insert", "POST /dev/drive/take-out",
		"POST /dev/drive/eject", "POST /dev/drive/test", "POST /dev/drive/fail-drive", "POST /dev/drive/fail-tape",
	}},
}

var worksDuringSetup = func() map[string]bool {
	all := map[string]bool{}
	for _, group := range duringSetup {
		for _, pattern := range group.patterns {
			all[pattern] = true
		}
	}
	return all
}()

// DuringSetup returns the patterns that work before the setup has ended, for tests.
func DuringSetup() []string { return slices.Sorted(maps.Keys(worksDuringSetup)) }

// startsDuringSetup has the kinds of jobs that can begin before the setup has ended. None of
// them writes anything of the user. The first tape is for CompleteSetup.
var startsDuringSetup = map[string]bool{selftest.Name: true, cleaning.Name: true, recovery.Name: true}

// Ready returns a fault.SetupIncomplete if the route with a pattern has to wait for the end of
// the setup. Its details have the step with which the setup goes on.
func (a *App) Ready(ctx context.Context, pattern string) error {
	if worksDuringSetup[pattern] {
		return nil
	}
	return a.setupEnded(ctx)
}

func (a *App) setupEnded(ctx context.Context) error {
	done, err := a.setup.Done(ctx)
	if err != nil || done {
		return err
	}
	step, err := a.setupStep(ctx)
	if err != nil {
		return err
	}
	f := fault.New(fault.SetupIncomplete, "The setup has not ended yet. Finish it in the browser, or send POST /api/v1/setup/complete.")
	f.Details = map[string]any{"step": step}
	return f
}

// StepOf returns the step of the setup in an error of Ready, or "".
func StepOf(f *fault.Error) setup.Step {
	step, _ := f.Details["step"].(setup.Step)
	return step
}
