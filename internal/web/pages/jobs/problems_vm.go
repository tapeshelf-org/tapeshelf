package jobs

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// ProblemsPageVM has the list, which loads itself.
type ProblemsPageVM struct {
	Shell layout.ShellVM
	Sub   string // below the title
	List  templ.Component
}

// problemsSub says what the page is for, and that the problems are examples in the sample data.
func problemsSub(p app.Problems) string {
	if p.Examples {
		return copy.ProblemsIntro + " " + copy.ProblemsExamples
	}
	return copy.ProblemsIntro
}

// ProblemsVM has a card for every problem.
type ProblemsVM struct {
	Status   string
	Summary  string // "3 problems are waiting for you."
	Examples bool
	Scanning bool
	None     bool
	Cards    []ProblemVM
	More     string
}

type ProblemVM struct {
	ID, Title, Meta string
	Box             ui.BoxKind
	Text            []string
	Deletion        *DeletionVM
	Buttons         []ProblemButtonVM
}

// ProblemButtonVM is a link to another page, or else an action.
type ProblemButtonVM struct {
	Link   ui.BtnProps
	Action ui.Action
	// Needs is the action that the page behind Link is for. Without it, or if the user may
	// not do it, the link is not there. "" needs nothing.
	Needs string
}

func (vm *ProblemVM) addLink(l ui.BtnProps) {
	vm.Buttons = append(vm.Buttons, ProblemButtonVM{Link: l})
}

func (vm *ProblemVM) addActions(actions ...ui.Action) {
	for _, a := range actions {
		vm.Buttons = append(vm.Buttons, ProblemButtonVM{Action: a})
	}
}

// DeletionVM is what the button "I deleted them" sends: exactly what the card shows.
type DeletionVM struct{ FormID, Path, Version string }

// ProblemNoteVM is on the page Jobs.
type ProblemNoteVM struct {
	Open string // "2 problems are waiting for you."; empty for none
	Link ui.Link
}

func count(p app.Problems) int { return len(p.All) + p.More }

func openProblems(n int) string {
	return copy.ProblemsOpen(format.CountOf(n, "problem is", "problems are"))
}

func newProblemNote(p app.Problems) ProblemNoteVM {
	n := count(p)
	switch {
	case p.Examples:
		return ProblemNoteVM{Link: ui.Link{Label: copy.ProblemsSee, Href: routes.Problems()}}
	case n == 0:
		return ProblemNoteVM{}
	case n == 1:
		return ProblemNoteVM{Open: openProblems(n), Link: ui.Link{Label: copy.ProblemsLookOne, Href: routes.Problems()}}
	}
	return ProblemNoteVM{Open: openProblems(n), Link: ui.Link{Label: copy.ProblemsLook, Href: routes.Problems()}}
}

func newProblems(p app.Problems, now time.Time) ProblemsVM {
	n := count(p)
	vm := ProblemsVM{Examples: p.Examples, Scanning: p.Scanning, None: n == 0 && !p.Scanning, Summary: openProblems(n)}
	if n == 0 {
		vm.Summary = ""
	}
	vm.Status = cmp.Or(vm.Summary, copy.ProblemsNone+".")
	if p.Scanning {
		vm.Status = copy.ProblemsScanning + "."
	}
	for _, one := range p.All {
		vm.Cards = append(vm.Cards, newProblem(one, now))
	}
	if p.More > 0 {
		vm.More = copy.ProblemsMore(format.Count(p.More))
	}
	return vm
}

// resolve returns a button that sends one action of a problem.
func resolve(p app.Problem, title, label, action string) ui.Action {
	return ui.Action{Label: label, Of: title, URL: routes.ProblemResolve(p.ID), Name: "action", Value: action, Target: "#" + problemsID}
}

func newProblem(p app.Problem, now time.Time) ProblemVM {
	vm := ProblemVM{ID: problemCardID(p), Box: ui.BoxWarn}
	// answer adds the button of an action, as long as the problem takes it.
	answer := func(kind ui.BtnKind, label, action string) {
		if slices.Contains(p.Actions(), action) {
			a := resolve(p, vm.Title, label, action)
			a.Kind = kind
			vm.addActions(a)
		}
	}
	number := ""
	if p.Job != nil {
		number = strconv.FormatInt(p.Job.ID, 10)
	}
	at := func(t time.Time) string { return format.DateTime(t, now) }
	switch p.Kind {
	case app.ProblemPowerCut:
		vm.Title, vm.Meta = copy.ProblemPowerCut, copy.JobMeta(number, copy.ProblemGoesTo(p.CollectionName, p.Tape))
		vm.Text = []string{copy.ProblemPowerCutText(at(p.StoppedAt), at(p.SafeUntil), p.Tape)}
		answer(ui.BtnPrimary, copy.ProblemContinue(p.Tape), problem.Continue)
		answer(ui.BtnOutline, copy.ProblemLater, problem.Later)
	case app.ProblemSource:
		vm.Title, vm.Meta = copy.ProblemSource, copy.JobMeta(number, copy.ProblemGoesTo(p.CollectionName, p.Tape))
		vm.Text = []string{sourceText(p)}
		answer(ui.BtnOutline, copy.ProblemTryNow, problem.Retry)
		without := copy.ProblemFinishWithout
		if p.Job != nil && p.Job.Kind == collection.SnapshotJob {
			without = copy.ProblemNoSnapshot // a part of one is none
		}
		answer(ui.BtnOutline, without, problem.FinishWithout)
	case app.ProblemWriteError, app.ProblemVerifyFailed:
		vm.Title, vm.Meta = copy.ProblemWriteError(p.Tape), copy.JobMeta(number, cmp.Or(p.Volume, p.CollectionName))
		if p.Kind == app.ProblemVerifyFailed {
			vm.Title = copy.ProblemVerifyFailed(p.Tape)
		}
		vm.Box, vm.Text = ui.BoxBad, []string{p.Message}
		answer(ui.BtnPrimary, copy.ProblemBlankTape, problem.UseBlankTape)
		vm.addActions(ui.Action{Label: copy.ProblemClean, Of: vm.Title, URL: routes.DriveClean(p.Drive), Target: "#" + problemsID})
	case app.ProblemTapeUnreadable:
		vm.Title, vm.Meta = copy.ProblemTapeUnreadable(p.Tape), copy.JobMeta(number, cmp.Or(p.Volume, p.CollectionName))
		vm.Box, vm.Text = ui.BoxBad, []string{p.Message}
		answer(ui.BtnPrimary, copy.ProblemTryAgain, problem.Retry)
		vm.addActions(ui.Action{Label: copy.ProblemClean, Of: vm.Title, URL: routes.DriveClean(p.Drive), Target: "#" + problemsID})
		answer(ui.BtnOutline, copy.ProblemWithoutTape(p.Tape), problem.UseBlankTape)
	case app.ProblemTapeTooSmall:
		vm.Title, vm.Meta = copy.ProblemTapeTooSmall(p.Tape), copy.JobMeta(number, cmp.Or(p.Volume, p.CollectionName))
		vm.Text = []string{p.Message}
		answer(ui.BtnPrimary, copy.ProblemBlankTape, problem.UseBlankTape)
	case app.ProblemOnlyCopy:
		newOnlyCopy(&vm, p, number)
		answer(ui.BtnPrimary, copy.ProblemOnlyCopyAdd, problem.Continue)
		answer(ui.BtnOutline, copy.ProblemOnlyCopyBlank, problem.UseBlankTape)
		if p.OnlyCopy.Adds { // it is the other choice
			vm.addActions(cancelOf(*p.Job))
		}
	case app.ProblemDriveGone:
		vm.Title, vm.Meta = copy.ProblemDriveGone(p.Gone.Times, p.Gone.Ended), copy.JobMeta(number, cmp.Or(p.CollectionName, p.Job.Title))
		vm.Box, vm.Text = ui.BoxBad, []string{p.Message}
		answer(ui.BtnPrimary, copy.ProblemResume, problem.Continue)
	case app.ProblemCommand:
		vm.Title, vm.Meta = copy.ProblemCommand(p.CollectionName), copy.JobMeta(number, p.CollectionName)
		vm.Text = []string{p.Message}
		answer(ui.BtnPrimary, copy.ProblemRunAgain, problem.Retry)
		vm.addLink(ui.BtnProps{Label: copy.ProblemCommandLog, Href: routes.JobLog(p.Job.ID)})
	case app.ProblemTapeCheck:
		vm.Title, vm.Meta = copy.ProblemTapeCheck(p.Tape), copy.ProblemCheck+" · "+cmp.Or(p.Volume, p.CollectionName)
		vm.Box = ui.BoxBad
		alone := p.Snapshots || p.Older // nothing rebuilds the tape
		unread := copy.UnlistedUnread
		if alone && p.Damaged {
			unread = copy.UnlistedUnreadDamaged
		} else if alone {
			unread = copy.UnlistedUnreadAlone
		}
		if p.CheckNow != nil {
			vm.Text = tapeCheckText(*p.CheckNow, unread)
		} else {
			vm.Text = append([]string{copy.ProblemTapeCheckThen}, tapeCheckText(p.Check, unread)...)
		}
		rebuild := ProblemButtonVM{
			Link: ui.BtnProps{Label: copy.ProblemRebuild, Href: routes.TapeRebuild(p.Tape), Kind: ui.BtnPrimary}, Needs: routes.TapeRebuild(p.Tape),
		}
		if alone { // the page says what there is instead
			rebuild.Link.Label, rebuild.Needs = copy.SnapshotsWhatNow, ""
		}
		vm.Buttons = append(vm.Buttons, rebuild)
		answer(ui.BtnOutline, copy.ProblemCheckAgain, problem.CheckAgain)
		if p.Check.Unreadable > 0 {
			vm.addLink(ui.BtnProps{Label: copy.ProblemShowUnreadable, Href: routes.TapeUnreadable(p.Tape, false, "")})
		}
	case app.ProblemTapeNoEnd:
		newNoEnd(&vm, p, at(p.NoEnd.FoundAt))
	case app.ProblemFolder:
		newFolderProblem(&vm, p, at(p.OpenedAt))
	case app.ProblemDriveDirty:
		vm.Title = copy.ProblemDirty
		vm.Meta = format.DriveName(*p.Dirty, nil) + " · " + p.Dirty.Serial
		vm.Text = []string{copy.ProblemDirtyText}
		if slices.Contains(p.Dirty.Alerts, tape.AlertCleaningExpired) {
			vm.Text = []string{copy.ProblemDirtyExpired, copy.ProblemDirtyText}
		}
		vm.addActions(ui.Action{Label: copy.ProblemClean, Of: p.Dirty.Serial, URL: routes.DriveClean(p.Dirty.Serial), Target: "#" + problemsID})
	case app.ProblemErase:
		// The page about the tape says what is on it, and has the only form that erases it.
		vm.addLink(ui.BtnProps{Label: copy.DecideTape, Href: routes.JobInsertTape(p.Job.ID), Kind: ui.BtnPrimary})
		newJobProblem(&vm, *p.Job)
	default: // app.ProblemJob
		newJobProblem(&vm, *p.Job)
	}
	return vm
}

// NoEnds are the cards about tapes without an end of data, which the Overview has too.
func NoEnds(all []app.Problem, now time.Time) (cards []ProblemVM) {
	for _, p := range all {
		cards = append(cards, newProblem(p, now))
	}
	return cards
}

// newNoEnd is about a tape without an end of data. Nothing repairs it, so there are only links.
func newNoEnd(vm *ProblemVM, p app.Problem, found string) {
	f := p.NoEnd
	vm.Box, vm.Title, vm.Meta = ui.BoxBad, copy.ProblemNoEnd(p.Tape), format.Dots(cmp.Or(p.Volume, p.CollectionName), found)
	vm.Text = []string{copy.ProblemNoEndText + " " + copy.ProblemNoEndSafe}
	count := func(n int64) string { return format.CountOf(n, "file", "files") }
	number := func(n int64) string {
		if n == 0 {
			return ""
		}
		return format.Count(n)
	}
	where := copy.ProblemNoEndCounting
	if f.Counted && f.Files > 0 {
		where = copy.ProblemNoEndFiles(count(f.Files), number(f.OnNASFiles), number(f.OnTapesFiles), number(f.OnlyFiles), format.Bytes(f.OnlyBytes), f.OnlyFiles)
	} else if f.Counted {
		where = ""
	}
	if f.NotSeenFiles > 0 {
		where += " " + copy.ProblemNoEndNotSeen(count(f.NotSeenFiles))
	}
	if f.Unknown {
		where += " " + copy.ProblemNoEndUnknown
	}
	if where = strings.TrimSpace(where); where != "" {
		vm.Text = append(vm.Text, where)
	}
	var next []string
	switch {
	case f.OnNASFiles == 0:
	case p.Snapshots:
		next = append(next, copy.ProblemNoEndSnapshot)
	default:
		next = append(next, copy.ProblemNoEndNext)
	}
	if f.OnlyFiles > 0 {
		next = append(next, copy.ProblemNoEndRestore)
		view, label := routes.RestoreView{Tape: p.Tape}, copy.ProblemNoEndChoose // the page lists what is on it
		for _, one := range f.Only {
			view.Files = append(view.Files, strconv.FormatInt(one.File, 10)+":"+strconv.FormatInt(one.Version, 10))
		}
		if len(f.Only) > 0 {
			view.Tape, label = "", copy.ProblemNoEndButton(count(f.OnlyFiles))
		}
		vm.addLink(ui.BtnProps{Label: label, Href: routes.RestoreWith(view), Kind: ui.BtnPrimary})
		vm.addLink(ui.BtnProps{Label: copy.ProblemNoEndList, Href: routes.TapeLostFiles(p.Tape)})
	}
	vm.Text = append(vm.Text, strings.Join(append(next, copy.ProblemNoEndNoRepair), " "))
	vm.addLink(ui.BtnProps{Label: copy.SnapshotsWhatNow, Href: routes.TapeRebuild(p.Tape)})
}

// newOnlyCopy asks whether a job may add to a tape with files that exist nowhere else.
func newOnlyCopy(vm *ProblemVM, p app.Problem, number string) {
	f := p.OnlyCopy
	vm.Title, vm.Meta = copy.ProblemOnlyCopy(p.Tape, f.Files > 0), copy.JobMeta(number, cmp.Or(p.Volume, p.CollectionName))
	what := copy.ProblemOnlyCopyUnknown
	if f.Files > 0 {
		what = copy.ProblemOnlyCopyFiles(format.CountOf(f.Files, "file", "files"), format.Bytes(f.Bytes), p.Tape, f.Files == 1)
		switch f.Unsure {
		case 0:
		case f.Files:
			what += " " + copy.ProblemOnlyCopyUnsure("")
		default:
			what += " " + copy.ProblemOnlyCopyUnsure(format.Count(f.Unsure))
		}
		if f.Unknown {
			what += " " + copy.ProblemOnlyCopyUnknownToo
		}
	}
	vm.Text = []string{what, copy.ProblemOnlyCopyRisk, copy.ProblemOnlyCopyChoice(p.Tape, f.Chain, f.Adds) + " " + copy.ProblemOnlyCopyOtherwise}
}

// cancelOf returns the button that cancels a job.
func cancelOf(j job.Job) ui.Action {
	return ui.Action{Label: copy.JobCancel, Of: j.Title, URL: routes.JobCancel(j.ID), Target: "#" + problemsID, Confirm: copy.JobCancelAsk(j.Title)}
}

// tapeCheckText says how much cannot be read, and where else it is. unread is about files that the catalog does not
// know.
func tapeCheckText(f problem.CheckFacts, unread string) (text []string) {
	unreadable, files := format.Count(f.Unreadable), format.CountOf(f.Files, "file", "files")
	switch {
	case f.Lost > 0:
		text = append(text, copy.ProblemTapeCheckLost(unreadable, files, format.Count(f.Lost), f.Lost == f.Unreadable))
	case f.Unreadable > 0:
		text = append(text, copy.ProblemTapeCheckText(unreadable, files, f.OnNAS > 0, f.OnTapes > 0, f.CopyPlace))
	}
	if f.Unlisted {
		text = append(text, unread)
	}
	if f.Description {
		text = append(text, copy.ProblemTapeDescription)
	}
	return text
}

// sourceText says what cannot be reached, how much of the job is left, and what tapeshelf does
// about it.
func sourceText(p app.Problem) string {
	text := p.Why
	if p.ItemsLeft > 0 {
		text += " " + copy.ProblemLeftOf(format.Count(p.ItemsLeft), format.CountOf(p.Items, "item", "items"))
	}
	switch every, limit := format.Duration(p.RetryEvery), format.Duration(p.RetryFor); {
	case p.GaveUp():
		text += " " + copy.ProblemSourceGivenUp(limit)
	case p.Trying():
		text += " " + copy.ProblemSourceTrying
	default:
		text += " " + copy.ProblemSourceRetry(every, limit)
	}
	return text
}

// problemCardID stays with a problem, so that the focus does.
func problemCardID(p app.Problem) string {
	switch {
	case p.Scan != nil:
		return problemsID + "-" + pathID(p.Scan.Path)
	case p.Dirty != nil:
		return problemsID + "-drive-" + p.Dirty.Serial
	case p.ID != 0:
		return problemsID + "-" + strconv.FormatInt(p.ID, 10)
	}
	return problemsID + "-job-" + strconv.FormatInt(p.Job.ID, 10)
}

// pathID makes a part of an id from a path, with letters and digits only.
func pathID(path string) string { return fmt.Sprintf("folder-%x", path) }

// newFolderProblem is about a folder that the scan could not judge. One that has lost all
// its files is a question, because the owner empties folders on purpose.
func newFolderProblem(vm *ProblemVM, p app.Problem, scanned string) {
	s := p.Scan
	vm.Meta = copy.ProblemScan(scanned)
	if p.CollectionName != "" {
		vm.Meta += " · " + p.CollectionName
	}
	again := ui.Action{Label: copy.ProblemLookAgain, Of: s.Path, URL: routes.Scan(), Key: s.Path, Target: "#" + problemsID}
	vm.addActions(again)
	d := s.Deletion
	if d == nil {
		vm.Title = copy.ProblemFolder
		switch s.Reason {
		case scan.Changed:
			vm.Title = copy.ProblemFolderChanged
		case scan.Unreachable, scan.NotMounted:
			vm.Title = copy.ProblemSource
		}
		vm.Text = []string{s.Message, copy.ProblemFilesStay}
		return
	}
	onTape := ""
	if n := d.Files - d.NotOnTape.Files; n > 0 {
		onTape = format.CountOf(n, "file", "files")
	}
	missing := copy.ProblemAmount(format.CountOf(d.NotOnTape.Files, "file", "files"), format.Bytes(d.NotOnTape.Bytes))
	vm.Title, vm.Text = copy.ProblemEmpty, []string{copy.ProblemEmptyText(s.Path, onTape, missing)}
	if s.Reason == scan.Missing {
		vm.Title, vm.Text = copy.ProblemMissing, []string{copy.ProblemMissingText(s.Path, onTape, missing)}
	}
	if s.Reason == scan.MostlyGone {
		vm.Title, vm.Text = copy.ProblemNotFound, []string{s.Message}
	}
	if p.Collection != "" {
		vm.addLink(ui.BtnProps{Label: copy.ProblemShowFiles, Href: routes.CollectionFiles(p.Collection)})
	}
	form := vm.ID + "-form"
	vm.Deletion = &DeletionVM{FormID: form, Path: s.Path, Version: d.Version}
	ask := copy.ProblemDeletedAsk(s.Path, format.CountOf(d.Files, "file", "files"), missing)
	if s.Reason == scan.MostlyGone {
		ask = copy.ProblemNotFoundAsk(s.Path, format.CountOf(d.Files, "file", "files"), missing)
	}
	// The last one, because it changes the most.
	vm.addActions(ui.Action{
		Label: copy.ProblemDeleted, Of: s.Path, URL: routes.ScanConfirmDeleted(), Key: s.Path, Target: "#" + problemsID, Form: form, Confirm: ask,
	})
}

// newJobProblem is about a job that stands still. Its step says why.
func newJobProblem(vm *ProblemVM, j job.Job) {
	vm.Title, _ = StateOf(j)
	vm.Meta = copy.JobMeta(strconv.FormatInt(j.ID, 10), append([]string{j.Title}, j.Tapes...)...)
	act := func(label, url string) ui.Action {
		return ui.Action{Label: label, Of: j.Title, URL: url, Target: "#" + problemsID}
	}
	cancel := cancelOf(j)
	if j.State == job.Stopped {
		vm.Box = ui.BoxBad
		if why := currentDetail(j); why != "" {
			vm.Text = []string{why}
		}
		vm.Text = append(vm.Text, copy.JobLeftDrive)
		resume := act(copy.ProblemResume, routes.JobResume(j.ID))
		resume.Kind = ui.BtnPrimary
		vm.addActions(resume, cancel)
		return
	}
	_, why := waitingFor(j)
	vm.Text = []string{why, driveNote(j)}
	if j.HoldsDrive {
		vm.addActions(waitButtons(j, problemsID)...)
	}
	vm.addActions(cancel)
}

// problemStatusClass shows the status line only if nothing else says the same.
func problemStatusClass(vm ProblemsVM) string {
	if vm.None || vm.Scanning || vm.Examples { // the examples say so below the title
		return "visually-hidden"
	}
	return "soft"
}

func problemNoteClass(vm ProblemNoteVM) string {
	if vm.Link.Href == "" {
		return "visually-hidden"
	}
	return ""
}
