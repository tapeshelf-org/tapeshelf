package setup

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// FirstTapeApp is what the step First tape needs.
type FirstTapeApp interface {
	FirstTape(ctx context.Context) (app.FirstTape, error)
	CompleteSetup(ctx context.Context, start bool, collection string) (*job.Job, error)
	TapeRequest(ctx context.Context, id int64) (app.TapeRequest, error)
	Collections(ctx context.Context) ([]collection.Collection, error)
	Scan(ctx context.Context) (scan.Status, error)
	DriveAgents() remote.HubState
}

// The fragments of the step First tape. The names are also the ids of their elements.
const (
	firstHeadID  = "setup-first-head"
	firstTapeID  = "setup-first-tape"
	firstLabelID = "setup-first-label"
	firstStartID = "setup-first-start"
)

// Both fields have the collection that the page shows for tape 1. With the second one, the page stays
// open, because the job that begins asks there about the tape in the drive.
const (
	fieldCollection = "collection"
	fieldAsk        = "ask"
)

// FirstTapeHandler has the last step.
type FirstTapeHandler struct {
	render render.Renderer
	live   *sse.Live
	app    FirstTapeApp
	now    func() time.Time
}

// NewFirstTape registers the fragments of the step First tape. They change when somebody
// inserts a tape, changes the plan on another page, or starts the first tape there.
func NewFirstTape(rd render.Renderer, live *sse.Live, a FirstTapeApp, now func() time.Time) *FirstTapeHandler {
	h := &FirstTapeHandler{render: rd, live: live, app: a, now: now}
	add := func(id string, show func(FirstTapeVM) templ.Component) {
		live.Add(id, access.Read, func(ctx context.Context) (templ.Component, error) {
			vm, err := h.state(ctx, now())
			if err != nil {
				return nil, err
			}
			if vm.Over {
				return show(vm), nil
			}
			all := fetch.Get(ctx, &err, h.app.Collections)
			status := fetch.Get(ctx, &err, h.app.Scan)
			if err != nil {
				return nil, err
			}
			vm.unscanned(all, status)
			return show(vm), nil
		}, events.DriveUpdated{}, events.CollectionUpdated{}, events.SetupUpdated{}, events.ScanProgress{}, events.ScanDone{}, events.QueueChanged{}, events.JobUpdated{}, events.TapeUpdated{}, events.ProblemOpened{}, events.ProblemResolved{})
	}
	add(firstHeadID, FirstHead)
	add(firstTapeID, FirstTape)
	add(firstLabelID, FirstLabel)
	add(firstStartID, FirstStart)
	return h
}

// state is what the fragments show, without what only a scan knows.
func (h *FirstTapeHandler) state(ctx context.Context, now time.Time) (FirstTapeVM, error) {
	first, err := h.app.FirstTape(ctx)
	if err != nil {
		return FirstTapeVM{}, err
	}
	vm := newFirstTape(first, settings.StatesOf(h.app.DriveAgents(), first.Drives, now), now)
	if first.Job == nil || !jobs.AsksAboutTape(*first.Job) {
		return vm, nil
	}
	request, err := h.app.TapeRequest(ctx, first.Job.ID)
	if err != nil {
		return FirstTapeVM{}, err
	}
	vm.ask(request)
	return vm, nil
}

func (h *FirstTapeHandler) Page(w http.ResponseWriter, r *http.Request) {
	p := h.live.Page(r)
	title := copy.SetupFirstTape
	if now, err := h.state(r.Context(), h.now()); err == nil { // else the fragments say what is wrong
		title = now.Title
	}
	vm := FirstTapePageVM{Scan: p.Fragment(collections.ScanID), Head: p.Fragment(firstHeadID), Tape: p.Fragment(firstTapeID), Label: p.Fragment(firstLabelID), Start: p.Fragment(firstStartID)}
	vm.Shell = shell(p, title, layout.StepFirstTape)
	h.render.OK(w, r, FirstTapePage(vm))
}

// Complete ends the setup, with or without the first tape, and opens Overview. The button to start
// sends the collection that the page shows for the tape, and the one to skip sends nothing. If
// the tape cannot begin, the setup goes on, and the reason is next to the buttons.
//
// With a tape that has data on it, the page stays open instead: the job asks there.
func (h *FirstTapeHandler) Complete(w http.ResponseWriter, r *http.Request) {
	asks := r.FormValue(fieldAsk)
	first := cmp.Or(asks, r.FormValue(fieldCollection))
	if _, err := h.app.CompleteSetup(r.Context(), first != "", first); err != nil || asks != "" {
		h.live.Answer(w, r, firstStartID, err)
		return
	}
	w.Header().Set("HX-Redirect", routes.Overview())
}

// FirstTapePageVM has the fragments, which load themselves.
type FirstTapePageVM struct {
	Shell                    layout.SetupVM
	Scan                     templ.Component // collections.ScanID
	Head, Tape, Label, Start templ.Component
}

// FirstTapeVM is what is in the drive, and what happens to it.
type FirstTapeVM struct {
	Title, Intro string // of the page

	Box   ui.BoxKind
	State string // of the drive, in a pill
	Tone  ui.Tone
	Facts string // next to the pill
	How   string // what the user has to do; empty for nothing
	Link  ui.Link
	// Decide starts the job that asks about the tape in the drive, and DecideHow says so. Eject is
	// for each tape that cannot be written to. Both have no URL if they are not possible.
	Decide    ui.Action
	DecideHow string
	Eject     ui.Action
	// Question is what the job asks, in place of everything below it.
	Question *jobs.QuestionVM
	// Ready means that a blank tape is in the drive and something is planned for it.
	Ready bool
	Next  *NextTapeVM // nil if nothing is planned
	Empty EmptyVM     // in its place
	// Over means that tape 1 is not waiting for the user any more. Then there is only Empty.
	Over bool
	Skip ui.Action // without a URL if the setup has ended already
	// Start is disabled unless Ready. Hint says why.
	Start ui.Action
	Hint  string
}

// NextTapeVM is the tape that will be made.
type NextTapeVM struct {
	Becomes, Tape, Name string
	Takes               string
	Blocked             string // why it cannot be written, or ""
	Steps               []ui.StepProps
	Details             []string // of Steps
	Label               string   // barcode and kind
}

// EmptyVM says why there is nothing to write.
type EmptyVM struct {
	Title, Text string
	Link        ui.Link
}

func newFirstTape(f app.FirstTape, there settings.ComputerStates, now time.Time) FirstTapeVM {
	vm := newPlanned(f, there, now)
	vm.Title, vm.Intro = copy.SetupFirstTape, copy.FirstTapeIntro
	if vm.Decide.URL != "" {
		vm.Title, vm.Intro = copy.DecideTape, copy.FirstTapeIntroUsed
	}
	if f.Job != nil || f.Begun {
		vm = newBegun(f)
	}
	if !f.Done {
		vm.Skip = ui.Action{Label: copy.FirstTapeSkip, URL: routes.SetupComplete(), Target: "#" + firstStartID, Size: ui.Size48}
	}
	if vm.Over {
		return vm
	}
	vm.Start = ui.Action{
		Label: copy.FirstTapeStart, URL: routes.SetupComplete(), Target: "#" + firstStartID, Kind: ui.BtnPrimary, Size: ui.Size48, Disabled: !vm.Ready,
		Name: fieldCollection, Key: "start",
	}
	if f.Next != nil {
		vm.Start.Value = f.Next.Collection.ID
		if !vm.Ready && f.Next.Blocked == "" {
			vm.Hint = copy.FirstTapeNotYet
			if vm.Decide.URL != "" {
				vm.Hint = copy.FirstTapeNotDecided
			}
		}
	}
	return vm
}

// unscanned says that there may be more to write than anybody knows yet: the files of a new
// collection are missing until the next scan has ended.
func (vm *FirstTapeVM) unscanned(all []collection.Collection, status scan.Status) {
	if vm.Next == nil && len(all) > 0 && vm.Empty.Text == copy.FirstTapeNoneYet {
		vm.Empty = EmptyVM{Title: copy.FirstTapeNothing, Text: copy.FirstTapeNoFiles, Link: ui.Link{Label: copy.FirstTapeYourData, Href: routes.SetupData()}}
		switch missing := slices.ContainsFunc(all, func(c collection.Collection) bool { return c.State != collection.Stopped && collections.Unscanned(c) }); {
		case missing && status.State != scan.Idle:
			vm.Empty.Title, vm.Empty.Text = copy.ScanCounting, copy.FirstTapeScanning
		case missing:
			vm.Empty.Text = copy.FirstTapeNotScanned
		}
	}
}

// newBegun is for whoever comes back to this page after the first tape has begun, such as with
// the button "back" of the browser.
func newBegun(f app.FirstTape) FirstTapeVM {
	vm := FirstTapeVM{Title: copy.FirstTapeYours, Intro: copy.FirstTapeYoursHow, Over: true, Box: ui.BoxOk, Empty: EmptyVM{Title: copy.FirstTapeBegun, Text: copy.FirstTapeBegunHow, Link: ui.Link{Label: copy.FirstTapeLeave, Href: routes.Overview()}}}
	if j := f.Job; j != nil {
		vm.Box = ui.BoxInfo
		vm.Empty = EmptyVM{Title: copy.FirstTapeUnderWay, Text: copy.FirstTapeUnderWayHow, Link: ui.Link{Label: copy.FirstTapeSeeJob, Href: routes.Jobs()}}
		says := copy.FirstTapeJob
		switch {
		case !j.Cancelling && (j.State == job.Waiting || j.State == job.Paused || j.State == job.Stopped):
			// It must not look like one that writes.
			vm.Box = ui.BoxWarn
			if !begun(*j) {
				says = copy.FirstTapeJobWill
			}
			vm.State, vm.Tone = jobs.StateOf(*j)
			vm.Empty.Title, vm.Empty.Text = copy.FirstTapeWaits, jobs.Doing(*j)
			if jobs.WaitsForTape(*j) {
				vm.Empty.Link = jobs.TapeLink(*j)
			}
		case !f.Begun && !begun(*j):
			says = copy.FirstTapeJobWill
			vm.Empty.Title, vm.Empty.Text = copy.FirstTapePrepares, copy.FirstTapePreparesHow
		}
		if len(j.Tapes) > 0 {
			vm.Empty.Text = strings.TrimSpace(says(strconv.FormatInt(j.ID, 10), j.Tapes[0]) + " " + vm.Empty.Text)
		}
	}
	return vm
}

// begun reports whether a job has got as far as writing files.
func begun(j job.Job) bool {
	return slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepWrite && s.State != job.StepPending })
}

// ask shows the question of the job for tape 1. While the tape has just left the drive there is none.
func (vm *FirstTapeVM) ask(r app.TapeRequest) {
	if vm.Question = jobs.NewQuestion(r, firstTapeID); vm.Question != nil {
		vm.Title, vm.Intro = copy.DecideTape, copy.FirstTapeIntroUsed
		if len(r.Job.Tapes) > 0 {
			vm.Facts = copy.FirstTapeJobWill(strconv.FormatInt(r.Job.ID, 10), r.Job.Tapes[0])
		}
	}
}

func newPlanned(f app.FirstTape, there settings.ComputerStates, now time.Time) FirstTapeVM {
	var vm FirstTapeVM
	d, found := writer(f)
	if !found {
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxWarn, copy.FirstTapeNoDrive, ui.Warn, copy.FirstTapeNoDriveHow
		vm.Link = ui.Link{Label: copy.FirstTapeSeeDrive, Href: routes.Setup()}
		if names := there.WithoutDrive(); len(names) > 0 {
			vm.How = copy.FirstTapeNoDriveIn(copy.SetupDriveNoneIn(copy.And(names...), len(names) > 1))
		}
	} else {
		// Without something to write, there is no job that could ask.
		look(&vm, d, slices.Contains(f.Asks, d.Serial) && f.Next != nil && f.Next.Blocked == "", now)
		if d.State == drives.StateGone && there.IsAway(d.Computer) {
			vm.How = copy.SetupDriveGoneWith(d.Computer)
		}
		if len(f.Drives) > 1 {
			vm.Facts = joined(vm.Facts, copy.FirstTapeInDrive(format.DriveModel(d, f.Drives)))
		}
	}
	if f.Next == nil {
		vm.Box, vm.Ready = ui.BoxPanel, false
		vm.Empty = EmptyVM{Title: copy.FirstTapeNothing, Text: copy.FirstTapeNoneYet, Link: ui.Link{Label: copy.PlanPick, Href: routes.SetupData()}}
		if f.Later > 0 {
			vm.Empty = EmptyVM{Title: copy.FirstTapeNothing, Text: copy.FirstTapeAllLater, Link: ui.Link{Label: copy.FirstTapeChangePlan, Href: routes.SetupPlan()}}
		}
		return vm
	}
	vm.Next = newNextTape(*f.Next, vm.Ready)
	vm.Ready = vm.Ready && vm.Next.Blocked == ""
	if vm.Decide.URL != "" {
		vm.Decide.Value = f.Next.Collection.ID
		if slices.ContainsFunc(f.Drives, func(d drives.Drive) bool { return d.Job == 0 && inspect(d) == slotEmpty }) {
			vm.DecideHow += " " + copy.FirstTapeOtherFirst
		}
	}
	return vm
}

func joined(a, b string) string {
	if a == "" {
		return b
	}
	return a + " · " + b
}

// writer returns the drive that the page is about: the one with a blank tape, or else the
// one that needs the least to get there.
func writer(f app.FirstTape) (drives.Drive, bool) {
	list := f.Drives
	if len(list) == 0 {
		return drives.Drive{}, false
	}
	far := func(d drives.Drive) int {
		switch at := inspect(d); {
		case at == slotGone:
			return 5
		case d.Job != 0:
			return 4
		case at == slotBlank:
			return 0
		case slices.Contains(f.Asks, d.Serial):
			return 1
		case at == slotEmpty || at == slotMoving:
			return 3 // a tape that cannot be used is worth telling first
		}
		return 2
	}
	return slices.MinFunc(list, func(a, b drives.Drive) int { return cmp.Compare(far(a), far(b)) }), true
}

// look describes the tape in a drive. Nothing here offers to erase one: only a job can ask about
// that, because it has to look at the tape first. asks says that the job for tape 1 would.
func look(vm *FirstTapeVM, d drives.Drive, asks bool, now time.Time) {
	mine := format.Generation(d.Generation)
	vm.Box, vm.Tone, vm.How = ui.BoxWarn, ui.Warn, copy.FirstTapeUsedHow
	at := inspect(d)
	if at == slotCalibrating {
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxInfo, copy.DriveCalibrating, ui.Info, jobs.Calibrates(d, now)
		return
	}
	if d.Job != 0 && at != slotGone {
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxInfo, copy.FirstTapeMoving, ui.Info, copy.FirstTapeUsedByJob(strconv.FormatInt(d.Job, 10))
		return
	}
	if l := d.Loaded; l != nil && l.Cartridge.Generation != 0 {
		vm.Facts = format.Generation(l.Cartridge.Generation)
	}
	if at == slotProtected || at == slotUnreadable || at == slotRefused || at == slotUsed {
		vm.Eject = jobs.EjectTape(d, firstTapeID)
	}
	switch at {
	case slotGone:
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxBad, copy.FirstTapeDriveGone, ui.Bad, copy.FirstTapeDriveFind
	case slotMoving:
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxInfo, copy.FirstTapeMoving, ui.Info, copy.FirstTapeMovingHow
	case slotEmpty:
		vm.Box, vm.State, vm.Tone, vm.How = ui.BoxPanel, copy.FirstTapeNone, ui.Muted, copy.FirstTapeInsertBlank(mine)
	case slotBlank:
		vm.Box, vm.State, vm.Tone, vm.How, vm.Ready = ui.BoxOk, copy.FirstTapeFound, ui.Ok, "", true
		vm.Facts = joined(vm.Facts, copy.FirstTapeFoundFacts)
	case slotProtected:
		vm.State, vm.How = copy.FirstTapeProtected, copy.FirstTapeProtectedBy
	case slotUnreadable:
		vm.State, vm.How = copy.FirstTapeUnreadable, copy.FirstTapeUnreadHow
	case slotRefused:
		vm.State = copy.FirstTapeWrongKind
		vm.How = d.Refusal() + " " + copy.FirstTapeRefusedHow + " " + copy.FirstTapeInsertBlank(mine)
	default: // slotUsed
		vm.State = copy.FirstTapeUsed
		what := copy.FirstTapeUsedOther
		switch {
		case d.Loaded.Tape != "":
			what = copy.FirstTapeUsedLibrary(d.Loaded.Tape)
		case d.Loaded.Cartridge.Volume.Name != "":
			what = copy.FirstTapeUsedVolume(d.Loaded.Cartridge.Volume.Name)
		}
		in, how := d.Loaded.Cartridge, copy.FirstTapeUsedHow
		switch {
		case asks:
			how = copy.FirstTapeUsedAsk
			vm.Decide = ui.Action{Label: copy.DecideTape, URL: routes.SetupComplete(), Target: "#" + firstTapeID, Kind: ui.BtnPrimary, Name: fieldAsk, Key: "decide"}
			vm.DecideHow = copy.FirstTapeDecideHow
		case d.Loaded.Tape != "":
			how = copy.FirstTapeUsedKept
		case d.Refusal() != "":
			how = d.Refusal() + " " + how
		case in.Cartridge == "":
			how = copy.FirstTapeNoChip + " " + how
		case in.WriteProtected:
			how = copy.FirstTapeUsedLocked
		}
		vm.How = what + " " + how
	}
}

func newNextTape(n app.NextTape, ready bool) *NextTapeVM {
	vm := &NextTapeVM{Becomes: copy.FirstTapeWill, Tape: n.Tape, Name: n.Name, Label: joined(n.Barcode, string(n.Collection.Kind))}
	known := n.Time() > 0 // without a drive, nobody knows
	if known {
		vm.Takes = copy.FirstTapeTakes(format.About(n.Time()))
	}
	vm.Blocked = map[app.Blocked]string{
		app.BlockedTooLarge: copy.FirstTapeBlockedTooLarge,
	}[n.Blocked]
	if ready {
		vm.Becomes = copy.FirstTapeBecomes
	}
	var paths []string
	for _, f := range n.Collection.Folders {
		paths = append(paths, f.Path)
	}
	write := copy.FirstTapeWrite
	if n.Collection.Kind == collection.Snapshot {
		write = copy.FirstTapeWriteFull
	}
	from := copy.FirstTapeFrom(format.Bytes(n.Bytes), copy.FirstTapeFolders(paths, format.Count(len(paths))))
	if n.Total > n.Bytes {
		from += ". " + copy.FirstTapeRest(format.Bytes(n.Total))
	}
	type step struct{ title, aside, detail string }
	steps := []step{
		{copy.FirstTapeFormat, format.Duration(n.Format), copy.FirstTapeFormatAs(n.Name)},
		{write, format.About(n.Write), from},
		{copy.FirstTapeRead, format.About(n.Read), copy.FirstTapeReadHow},
		{copy.FirstTapeFinish, format.Duration(n.Finish), copy.FirstTapeFinishWhat},
	}
	if n.Calibrate > 0 {
		_, longest := n.Generation.Calibration()
		steps = slices.Insert(steps, 0, step{copy.FirstTapeCalibrate, format.About(n.Calibrate), copy.FirstTapeCalibrateHow(format.Generation(n.Generation), format.Duration(longest))})
	}
	for i, s := range steps {
		if !known {
			s.aside = ""
		}
		vm.Steps = append(vm.Steps, ui.StepProps{Title: s.title, Number: format.Count(i + 1), Aside: s.aside})
		vm.Details = append(vm.Details, s.detail)
	}
	return vm
}
