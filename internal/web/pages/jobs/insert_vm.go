package jobs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// InsertPageVM is the page that somebody reads next to the drive.
type InsertPageVM struct {
	Shell         layout.ShellVM
	Sub           string
	Request, Side templ.Component
}

// RequestVM says which tape a job needs, and what to do if another one is in the drive.
type RequestVM struct {
	ID, Status  string
	State       string
	Tone        ui.Tone
	Box         ui.BoxKind
	Meta, Title string
	For         string
	Becomes     string // the number that a blank tape gets, or ""
	Label       string
	LabelsURL   string // if the label has to be printed
	Where       []string
	Links       []ui.Link
	Wrong       *WrongVM
	Actions     []ui.Action
	ActionNotes []string
	Note        string
	Kinds       []TapeKindVM // empty if no tape is needed now
	JobURL      string
	Others      []ui.Link // jobs at other drives that wait too
}

// WrongVM is about a tape that is not the right one.
type WrongVM struct {
	Title, Text string
	Eject       ui.Action // its URL is empty if the tape is out already
	Erase       *EraseVM  // only for the tape of another program
}

// EraseVM is the only way to erase a tape with data: somebody types a word.
type EraseVM struct {
	FormID, URL, Target, InputID string
	Name, Files, Folders         string // what is on the tape
}

// TapeKindVM says what happens with one kind of tape.
type TapeKindVM struct{ Title, Text string }

// SideVM has what is next to the request.
type SideVM struct {
	ID       string
	Notified *NotifiedVM
	Drive    *DriveVM
	Before   string // what the drive did before
}

type NotifiedVM struct{ At, Title, Text string }

func requestID(id int64) string { return sse.ID(insertID, strconv.FormatInt(id, 10)) }
func sideID(id int64) string    { return sse.ID(insertSideID, strconv.FormatInt(id, 10)) }

func waitsForTape(j job.Job) bool {
	return j.State == job.Waiting && !j.Cancelling && j.Wait != nil && (j.Wait.Reason == job.ReasonTape || j.Wait.Reason == job.ReasonBlankTape)
}

func newRequest(r app.TapeRequest, now time.Time) RequestVM {
	vm := describe(r, now)
	vm.Status = vm.Title + "."
	if vm.Wrong != nil {
		vm.Status = vm.Wrong.Title + " " + vm.Status
	}
	return vm
}

func describe(r app.TapeRequest, now time.Time) RequestVM {
	j := r.Job
	vm := RequestVM{ID: requestID(j.ID), Meta: copy.JobMeta(strconv.FormatInt(j.ID, 10)), For: copy.InsertFor(j.Title), JobURL: routes.Jobs()}
	erase := newErase(r)
	if !waitsForTape(j) && erase == nil {
		vm.State, vm.Tone, vm.Title, vm.Note = notNow(j)
		if j.State == job.Waiting && j.Wait != nil && j.Wait.Reason == job.ReasonCleaning {
			vm.Box, vm.Title, vm.Note = ui.BoxWarn, copy.InsertCleaning, copy.InsertCleaningNote
			vm.Actions, vm.ActionNotes = waitingActions(r, vm.ID)
		}
		return vm
	}

	vm.State, vm.Tone, vm.Box = copy.JobWaitsForTape, ui.Warn, ui.BoxWarn
	blank := j.Wait.Reason != job.ReasonTape
	if blank {
		generation := j.Wait.Generation
		if generation == 0 && r.Drive != nil {
			generation = r.Drive.Generation
		}
		vm.Title = copy.InsertAnyBlank
		if generation > 0 {
			vm.Title = copy.InsertBlank(format.Generation(generation))
		}
		if r.Want.Number != "" {
			if name := r.Want.Tape.Name; name != "" {
				vm.For = copy.InsertFor(name)
			}
			vm.Becomes, vm.Label = r.Want.Number, copy.InsertLabelReady
			if !r.Want.Tape.LabelPrinted {
				vm.Label, vm.LabelsURL = copy.InsertLabelTodo, routes.Labels()
			}
		}
		if r.Blank != nil {
			vm.Where = []string{copy.InsertNoBlank}
			if n := *r.Blank; n > 0 {
				vm.Where[0] = copy.InsertBlankLeft(format.CountOf(n, "blank tape", "blank tapes"))
			}
		}
	} else {
		vm.Title = copy.InsertOwn
		if t := cmp.Or(j.Wait.Tape, r.Want.Number); t != "" {
			vm.Title = copy.InsertNamed(t)
		}
		vm.Where, vm.Links = whereIs(r)
	}
	if erase != nil {
		// It is about the tape in the drive now, and not about the one to insert.
		vm.Where = []string{copy.InsertOrErase(strings.ToLower(vm.Title[:1]) + vm.Title[1:])}
		vm.Becomes, vm.Label, vm.LabelsURL = "", "", ""
		vm.State, vm.Title = copy.JobWaitsForAnswer, copy.InsertDecision
	}
	if r.SeveralDrives && r.Drive != nil {
		vm.Where = append(vm.Where, copy.InsertIntoDrive(copy.JobDriveModel(format.Generation(r.Drive.Generation), r.Drive.Model), r.Drive.Serial))
	}
	vm.Wrong = newWrong(r, erase)
	vm.Actions, vm.ActionNotes = waitingActions(r, vm.ID)
	vm.Note = strings.TrimSuffix(waitNote(j, now), driveNote(j))
	if !j.HoldsDrive {
		vm.Note += copy.InsertSkipped
	}
	vm.Kinds = tapeKinds(r, blank)
	for _, other := range r.Others {
		vm.Others = append(vm.Others, ui.Link{Label: copy.JobMeta(strconv.FormatInt(other.ID, 10), other.Title), Href: routes.JobInsertTape(other.ID)})
	}
	return vm
}

// notNow is about a job that needs no tape at the moment.
func notNow(j job.Job) (state string, tone ui.Tone, title, note string) {
	title = copy.InsertNothing
	switch j.State {
	case job.Queued:
		return copy.JobsQueue, "", copy.InsertNotYet, copy.InsertJobQueued
	case job.Scheduled:
		return copy.JobScheduled, "", copy.InsertNotYet, copy.InsertJobQueued
	case job.Done, job.Cancelled, job.Failed:
		row := newDoneRow(j, time.Time{})
		return row.Result, row.Tone, title, copy.InsertJobOver
	}
	state, tone = StateOf(j)
	switch j.State {
	case job.Waiting:
		_, note = waitingFor(j)
	case job.Paused:
		note = copy.InsertJobPaused
	case job.Stopped:
		note = strings.TrimSpace(copy.InsertJobStopped + " " + currentDetail(j))
	default:
		note = copy.InsertJobRuns
	}
	return state, tone, title, note
}

// whereIs says where to find a tape that was written before.
func whereIs(r app.TapeRequest) (lines []string, links []ui.Link) {
	c := r.Want
	if c.Kind != library.CaseTape {
		return []string{copy.InsertPlaceUnknown}, nil
	}
	links = []ui.Link{{Label: copy.InsertOpenTape, Href: routes.Tape(c.Number)}}
	placeName := func(id string) (library.Place, bool) {
		i := slices.IndexFunc(c.Places, func(p library.Place) bool { return p.ID == id })
		if i < 0 {
			return library.Place{}, false
		}
		return c.Places[i], true
	}
	away := true
	place, known := placeName(c.Tape.Place)
	switch {
	case c.Tape.Condition != library.OK:
		lines = []string{copy.InsertGone}
	case c.Trip != nil:
		to, _ := placeName(c.Trip.To)
		lines = []string{copy.InsertOnTheWay(to.Name)}
		links = append(links, ui.Link{Label: copy.InsertOpenTrips, Href: routes.Trips()})
	case known && !place.HasDrive:
		distance := ""
		if place.DistanceKm != nil {
			distance = copy.InsertDistance(format.Count(*place.DistanceKm))
		}
		lines = []string{copy.InsertElsewhere(place.Name, distance)}
	case c.InDrive:
		lines, away = []string{copy.InsertOtherDrive}, false
	case known:
		lines, away = []string{copy.InsertAtHome(place.Name, c.Number)}, false
	default:
		lines, away = []string{copy.InsertPlaceUnknown}, false
	}
	if away && r.Job.HoldsDrive {
		lines = append(lines, copy.InsertSkipMeanwhile)
	}
	return lines, links
}

// waitingActions are the buttons of a job that waits for somebody, with what each does.
func waitingActions(r app.TapeRequest, target string) (actions []ui.Action, notes []string) {
	actions = waitButtons(r.Job, target)
	if r.Job.HoldsDrive {
		next := ""
		if r.Next != nil {
			next = r.Next.Title
		}
		notes = append(notes, copy.InsertSkipNote(next))
	}
	return actions, append(notes, copy.InsertSnoozeNote)
}

// snoozeFor is "1 h" on the button.
const snoozeFor = time.Hour

// waitButtons are the same on the page Jobs. A job that does not keep the drive was
// skipped already.
func waitButtons(j job.Job, target string) []ui.Action {
	act := func(label, url string) ui.Action {
		return ui.Action{Label: label, Of: j.Title, URL: url, Target: "#" + target}
	}
	var actions []ui.Action
	if j.HoldsDrive {
		actions = append(actions, act(copy.JobSkip, routes.JobSkip(j.ID)))
	}
	snooze := act(copy.JobSnooze, routes.JobSnooze(j.ID))
	snooze.Name, snooze.Value = "seconds", strconv.Itoa(int(snoozeFor.Seconds()))
	return append(actions, snooze)
}

// newErase returns the question about a tape in the drive that is not in the catalog. It
// is nil for every other tape: one of tapeshelf is never erased here. Without a problem
// there is nothing that an answer could belong to.
func newErase(r app.TapeRequest) *EraseVM {
	w := r.Job.Wait
	if r.Job.State != job.Waiting || w == nil || w.Reason != job.ReasonDecision || w.Problem == 0 || r.Drive == nil || r.Drive.Loaded == nil {
		return nil
	}
	l := r.Drive.Loaded
	if !l.Foreign || l.Tape != "" {
		return nil
	}
	form := insertID + "-erase-" + strconv.FormatInt(w.Problem, 10)
	vm := &EraseVM{
		FormID: form, InputID: form + "-word", URL: routes.ProblemResolve(w.Problem), Target: "#" + requestID(r.Job.ID),
		Name: cmp.Or(l.Cartridge.Volume.Name, l.Cartridge.Label, l.Cartridge.Cartridge), Files: copy.EraseUnreadable,
	}
	if l.LTFS {
		vm.Files = copy.EraseNotRead
	}
	if f := r.Found; f != nil {
		vm.Files = copy.ProblemAmount(format.CountOf(f.Files, "file", "files"), format.Bytes(f.Bytes))
		vm.Folders = strings.Join(f.Folders, ", ")
	}
	return vm
}

// newWrong returns nil unless there is another tape in the drive, or one was ejected.
func newWrong(r app.TapeRequest, erase *EraseVM) *WrongVM {
	j := r.Job
	var loaded *drives.Loaded
	if r.Drive != nil {
		loaded = r.Drive.Loaded
	}
	if loaded == nil {
		if j.Wait.WrongTape == "" {
			return nil
		}
		// The step knows best what was wrong with it.
		return &WrongVM{Title: copy.WrongOther(j.Wait.WrongTape), Text: cmp.Or(currentDetail(j), copy.WrongEjected)}
	}
	vm := &WrongVM{Erase: erase, Eject: ui.Action{
		Label: copy.DriveEject, Of: r.Drive.Serial, URL: routes.DriveEject(r.Drive.Serial), Target: "#" + requestID(j.ID),
	}}
	wantsBlank := j.Wait.Reason != job.ReasonTape
	generation := loaded.Cartridge.Generation
	switch {
	case loaded.Tape != "" && loaded.Tape != r.Want.Number:
		vm.Title = copy.WrongNamed(loaded.Tape, loaded.Cartridge.Volume.Name)
		if wantsBlank {
			vm.Title += " " + copy.WrongNotBlank
		}
		vm.Text = copy.WrongCatalogNote + " " + copy.WrongPutBack(loaded.Tape)
	case loaded.Foreign:
		vm.Title, vm.Text = copy.WrongForeign, copy.WrongForeignNote
		if erase != nil {
			vm.Text += " " + copy.EraseStaysAsItIs
		}
	case loaded.Blank && !wantsBlank:
		vm.Title, vm.Text = copy.WrongIsBlank, copy.WrongBlankNote
	case wantsBlank && generation != 0 && !r.Drive.Generation.Writes(generation):
		vm.Title, vm.Text = copy.WrongGeneration(format.Generation(generation)), copy.WrongGenerationNote
	case wantsBlank && loaded.WriteProtected:
		vm.Title, vm.Text = copy.WrongProtected, copy.WrongProtectedNote
	default: // the right one, so the job goes on in a moment
		return nil
	}
	return vm
}

// tapeKinds says what happens with each tape that somebody could insert.
func tapeKinds(r app.TapeRequest, blank bool) []TapeKindVM {
	newer := tape.Generation(0)
	if r.Drive != nil {
		newer = r.Drive.Generation
	} else if blank {
		newer = r.Job.Wait.Generation
	}
	foreign, protected := copy.KindForeignNote, copy.KindProtectedOwn
	var kinds []TapeKindVM
	if blank {
		protected = copy.KindProtectedNote
		if r.CanErase {
			foreign = copy.KindForeignAsk
		}
		kinds = []TapeKindVM{{copy.KindBlank, copy.KindBlankNote}, {copy.KindCatalog, copy.KindCatalogNote}}
	} else {
		right := copy.KindRight(cmp.Or(r.Job.Wait.Tape, r.Want.Number))
		kinds = []TapeKindVM{{right, copy.KindRightNote}, {copy.KindOther, copy.KindCatalogNote}, {copy.KindBlank, copy.KindBlankWrong}}
	}
	kinds = append(kinds, TapeKindVM{copy.KindProtected, protected}, TapeKindVM{copy.KindForeign, foreign}, TapeKindVM{copy.KindCleaning, copy.KindCleaningNote})
	if newer > 0 {
		kinds = append(kinds, TapeKindVM{copy.KindNewer(format.Generation(newer + 1)), copy.KindNewerNote})
	}
	return kinds
}

func newSide(r app.TapeRequest, now time.Time) SideVM {
	vm := SideVM{ID: sideID(r.Job.ID)}
	if n := r.Notified; n != nil {
		vm.Notified = &NotifiedVM{At: format.DateTime(n.At, now), Title: n.Title, Text: n.Text}
	}
	if r.Drive == nil {
		return vm
	}
	holder := int64(0)
	if r.Job.HoldsDrive {
		holder = r.Job.ID
	}
	vm.Drive = new(newDrive(*r.Drive, holder))
	if b := r.Before; b != nil && b.FinishedAt != nil {
		result := copy.InsertBeforeDone
		if newDoneRow(*b, now).Result == copy.JobResultVerified {
			result = copy.InsertBeforeVerified
		}
		vm.Before = copy.InsertBefore(strconv.FormatInt(b.ID, 10), b.Title, format.DateTime(*b.FinishedAt, now), result)
	}
	return vm
}
