package jobs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// InsertPageVM is the page that somebody reads next to the drive.
type InsertPageVM struct {
	Shell               layout.ShellVM
	Head, Request, Side templ.Component
}

// InsertHeadVM is the title of the page, which follows what the job needs.
type InsertHeadVM struct{ ID, Title, Sub string }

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
	Question    *QuestionVM // about the tape in the drive, in place of what is wrong with it
	Wrong       *WrongVM
	Also        *AlsoVM // the tape for a second drive, or nil
	Actions     []ui.Action
	ActionNotes []string
	Note        string
	Kinds       []TapeKindVM // empty if no tape is needed now
	JobURL      string
	Others      []ui.Link // jobs at other drives that wait too
}

// AlsoVM is about another tape that the job needs at the same time.
type AlsoVM struct {
	Title string
	Where []string
	Links []ui.Link
	Wrong *WrongVM
}

// WrongVM is about a tape that is not the right one.
type WrongVM struct {
	Title, Text string
	Fine        bool      // nobody has made a mistake: a job has used the tape
	Eject       ui.Action // its URL is empty if the tape is out already
}

func boxOf(vm WrongVM) ui.BoxKind {
	if vm.Fine {
		return ui.BoxInfo
	}
	return ui.BoxBad
}

// QuestionVM is the question of a job about a tape with data. Typing its word is the only way to
// erase such a tape.
type QuestionVM struct {
	Lead, Text           string            // what kind of tape it is
	Choice               string            // what somebody can do
	Drive                string            // which one it is, if there are several
	Name, Files, Folders string            // what is on the tape
	Archive              string            // what the tape says about itself, if tapeshelf has written it
	Only                 string            // the files that exist nowhere else
	NotSeen              string            // the files that nobody has seen on the NAS since a recovery
	Doubts               []string          // why more can be lost than anybody knows, and why the job asks again
	Read                 ui.Link           // to where the tape can be added to the catalog instead, or empty
	Type                 ui.TypedWordProps // its label and its button name the tape
	Eject                ui.Action
}

// TapeKindVM says what happens with one kind of tape.
type TapeKindVM struct{ Title, Text string }

// SideVM has what is next to the request.
type SideVM struct {
	ID       string
	Notified *NotifiedVM
	Drive    *DriveVM
	Before   string // what the drive did before
	Wrong    string // what a wrong tape sends, below the notification
}

type NotifiedVM struct{ At, Title, Text string }

func headID(id int64) string    { return sse.ID(insertHeadID, strconv.FormatInt(id, 10)) }
func requestID(id int64) string { return sse.ID(insertID, strconv.FormatInt(id, 10)) }
func sideID(id int64) string    { return sse.ID(insertSideID, strconv.FormatInt(id, 10)) }

// WaitsForTape says whether somebody has to insert a tape for a job, or to answer about the one in the drive.
func WaitsForTape(j job.Job) bool {
	return j.State == job.Waiting && !j.Cancelling && j.Wait != nil && (j.Wait.Reason == job.ReasonTape || j.Wait.Reason == job.ReasonBlankTape || AsksAboutTape(j))
}

// AsksAboutTape reports whether a job waits for an answer about the tape in the drive, or for
// a blank tape in its place.
func AsksAboutTape(j job.Job) bool {
	return j.State == job.Waiting && !j.Cancelling && j.Wait != nil && j.Wait.Reason == job.ReasonDecision && j.Wait.Otherwise == job.ReasonBlankTape && j.Wait.Answer == ""
}

func newRequest(r app.TapeRequest, now time.Time) RequestVM {
	vm := describe(r, now)
	vm.Status = vm.Title + "."
	if vm.Also != nil {
		vm.Status = copy.InsertBothStatus(vm.Title, vm.Also.Title) + "."
		if vm.Also.Wrong != nil {
			vm.Status = vm.Also.Wrong.Title + " " + vm.Status
		}
	}
	if vm.Wrong != nil {
		vm.Status = vm.Wrong.Title + " " + vm.Status
	}
	if vm.Question != nil {
		vm.Status = vm.Question.Lead + " " + vm.Status
	}
	return vm
}

// newHead asks somebody to insert a tape only while that is what the job needs.
func newHead(r app.TapeRequest, now time.Time) InsertHeadVM {
	vm := InsertHeadVM{ID: headID(r.Job.ID), Title: copy.TapeOfJob, Sub: copy.InsertWhich}
	if r.Example {
		vm.Sub = copy.InsertExample
	}
	switch what := newRequest(r, now); {
	case what.Question != nil:
		vm.Title = copy.DecideTape
	case what.Title == copy.InsertCleaning:
		vm.Title = copy.CleanTheDrive
	case len(what.Kinds) > 0:
		vm.Title = copy.InsertTape
	}
	return vm
}

func describe(r app.TapeRequest, now time.Time) RequestVM {
	j := r.Job
	vm := RequestVM{ID: requestID(j.ID), Meta: copy.JobMeta(strconv.FormatInt(j.ID, 10)), For: copy.InsertFor(j.Title), JobURL: routes.Jobs()}
	if cleans(r) {
		vm.State, vm.Tone, vm.Box, vm.Title, vm.Note = copy.JobWaitsForClean, ui.Info, ui.BoxInfo, copy.InsertCleans, copy.InsertCleansNote
		return vm
	}
	if !WaitsForTape(j) {
		vm.State, vm.Tone, vm.Title, vm.Note = notNow(j)
		if j.State == job.Waiting && j.Wait != nil && j.Wait.Reason == job.ReasonCleaning {
			vm.Box, vm.Title, vm.Note = ui.BoxWarn, copy.InsertCleaning, copy.InsertCleaningNote
			vm.Actions, vm.ActionNotes = waitingActions(r, vm.ID)
		}
		return vm
	}

	vm.State, vm.Tone, vm.Box = copy.JobWaitsForTape, ui.Warn, ui.BoxWarn
	if j.TapeCount > 1 {
		vm.Meta = copy.JobMeta(strconv.FormatInt(j.ID, 10), copy.JobTapeOf(strconv.Itoa(j.TapeIndex), strconv.Itoa(j.TapeCount)))
	}
	blank := j.Wait.Reason != job.ReasonTape
	if blank {
		vm.Title = insertBlank(r)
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
	if n := r.Want.Tape.Copy; n > 1 {
		place := ""
		if i := slices.IndexFunc(r.Want.Places, func(p library.Place) bool { return p.ID == r.Want.Keep }); i >= 0 {
			place = r.Want.Places[i].Name
		}
		if name := r.Want.Tape.Name; blank && name != "" {
			vm.For = copy.InsertForCopy(name, strconv.Itoa(n), place)
		} else {
			vm.For += copy.InsertIsCopy(r.Want.Number, strconv.Itoa(n), place)
		}
	}
	if vm.Question = NewQuestion(r, vm.ID); vm.Question != nil {
		// It is about the tape in the drive now, and not about the one to insert.
		vm.Where, vm.Becomes, vm.Label, vm.LabelsURL = nil, "", "", ""
		vm.State, vm.Title = copy.JobWaitsForAnswer, copy.QuestionTitle
	} else if r.SeveralDrives && r.Drive != nil {
		vm.Where = append(vm.Where, copy.InsertIntoDrive(format.DriveName(*r.Drive, nil), r.Drive.Serial))
	}
	if r.Drive != nil {
		if note := Calibrates(*r.Drive, now); note != "" {
			// The right tape may be in already, so nothing asks for another one.
			vm.State, vm.Tone, vm.Box, vm.Title = copy.DriveCalibrating, ui.Info, ui.BoxInfo, copy.DriveCalibrating
			vm.Where, vm.Links, vm.Question = []string{note}, nil, nil
			vm.Actions, vm.ActionNotes = waitingActions(r, vm.ID)
			return vm
		}
	}
	if vm.Question == nil {
		vm.Wrong = newWrong(r)
	}
	vm.Actions, vm.ActionNotes = waitingActions(r, vm.ID)
	vm.Note = strings.TrimSuffix(waitNote(j, now), driveNote(j))
	if vm.Also = newAlso(r); vm.Also != nil {
		vm.Note += copy.InsertBothAside
	} else if j.Wait != nil && j.Wait.Aside {
		vm.Note += copy.InsertAside
	} else if !j.HoldsDrive {
		vm.Note += copy.InsertSkipped
	}
	if title, note := inside(r); title != "" && vm.Question == nil && vm.Wrong == nil {
		vm.Title, vm.Where, vm.Links = title, []string{note}, nil
	} else {
		vm.Kinds = tapeKinds(r, blank)
	}
	for _, other := range r.Others {
		vm.Others = append(vm.Others, ui.Link{Label: copy.JobMeta(strconv.FormatInt(other.ID, 10), other.Title), Href: routes.JobInsertTape(other.ID)})
	}
	return vm
}

// insertBlank says which kind of blank tape a job needs.
func insertBlank(r app.TapeRequest) string {
	generation := tape.Generation(0)
	if w := r.Job.Wait; w != nil {
		generation = w.Generation
	}
	if generation == 0 && r.Drive != nil {
		generation = r.Drive.Generation
	}
	if generation == 0 {
		return copy.InsertAnyBlank
	}
	return copy.InsertBlank(format.Generation(generation))
}

// cleans reports whether a cleaning cartridge is at work in the drive that a job waits for.
func cleans(r app.TapeRequest) bool {
	j := r.Job
	return j.State == job.Waiting && !j.Cancelling && j.HoldsDrive && j.Wait != nil && j.Wait.Reason != job.ReasonDrive &&
		r.Drive != nil && r.Drive.Cleaning
}

// inside is about a tape in the drive that is not a wrong one, as far as anybody knows: the job looks
// at it in a moment, so nobody has to insert one.
func inside(r app.TapeRequest) (title, note string) {
	d := r.Drive
	switch {
	case d == nil || !r.Job.HoldsDrive || d.State == drives.StateGone:
		return "", ""
	case d.Loaded != nil:
		return copy.InsertInside, copy.InsertInsideNote
	case d.State == drives.StateBusy && d.Job == 0:
		return copy.InsertMoving, copy.InsertMovingNote
	}
	return "", ""
}

// newAlso is the second part of the page for a job that needs tapes in two drives, or nil.
func newAlso(r app.TapeRequest) *AlsoVM {
	if r.Also == nil {
		return nil
	}
	one := app.TapeRequest{Job: r.Job, Drive: r.Also.Drive, SeveralDrives: true, Want: r.Also.Want}
	one.Job.Wait = &job.Wait{Reason: r.Also.Reason, Tape: r.Also.Tape}
	vm := &AlsoVM{Title: copy.InsertNamedToo(r.Also.Tape), Wrong: newWrong(one)}
	vm.Where, vm.Links = whereIs(one)
	if d := one.Drive; d != nil {
		vm.Where = append(vm.Where, copy.InsertIntoDrive(format.DriveName(*d, nil), d.Serial))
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
		row := newDoneRow(j, nil, time.Time{})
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
	case !c.Tape.InUse():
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
	skip, snooze := act(copy.JobSkip, routes.JobSkip(j.ID)), act(copy.JobSnooze, routes.JobSnoozeFor(j.ID, snoozeFor))
	if j.Wait != nil && !j.Wait.Since.IsZero() {
		// If the job waits for something else by then, the buttons do nothing.
		since := j.Wait.Since.UTC().Format(time.RFC3339Nano)
		skip.Name, skip.Value, skip.Key = "since", since, "wait"
		snooze.Name, snooze.Value, snooze.Key = "since", since, "wait"
	}
	if j.HoldsDrive {
		actions = append(actions, skip)
	}
	return append(actions, snooze)
}

// NewQuestion returns the question of a job about the tape in the drive, for a page with the fragment
// that shows it. It is nil if the job asks nothing, and if the tape in the drive is not the one any
// more about which it asks. The server checks the same again when the answer arrives.
func NewQuestion(r app.TapeRequest, fragment string) *QuestionVM {
	q, w := r.Erase, r.Job.Wait
	if q == nil || w == nil || w.Problem == 0 || r.Drive == nil || r.Drive.Loaded == nil {
		return nil
	}
	l := r.Drive.Loaded
	if l.Stay == "" || l.Stay != q.Stay || l.Cartridge.Cartridge != q.Cartridge {
		return nil
	}
	if l.Tape != "" && (q.Known == nil || q.Known.Tape != l.Tape) {
		return nil // one of the library, which the question does not know
	}
	instead := insertBlank(r)
	vm := &QuestionVM{
		// The ID has the number of the problem: what somebody has typed about one tape is never there
		// for another one.
		Type: ui.TypedWordProps{
			ID: insertID + "-erase-" + strconv.FormatInt(w.Problem, 10), URL: routes.ProblemResolve(w.Problem), Target: "#" + fragment, Action: "erase",
			Word: copy.EraseWord, Label: copy.EraseLabel(q.Name, q.Cartridge), Hint: copy.EraseHint, Button: copy.EraseButton(q.Name),
		},
		Name: q.Name, Files: copy.EraseUnreadable, Eject: EjectTape(*r.Drive, fragment),
		Lead: copy.WrongForeign, Text: copy.EraseForeignNote,
		Choice: copy.QuestionChoice(strings.ToLower(instead[:1]) + instead[1:]),
	}
	if r.SeveralDrives {
		vm.Drive = copy.QuestionDrive(format.DriveName(*r.Drive, nil), r.Drive.Serial)
	}
	if f := q.Found; f != nil {
		vm.Files = amount(f.Files, f.Bytes)
		vm.Folders = strings.Join(f.Folders, ", ")
	}
	if a := q.Archive; a != nil && a.Tape != "" {
		volume := ""
		if a.Volume > 0 {
			volume = format.Count(a.Volume)
		}
		vm.Archive = copy.EraseArchive(a.Tape, a.Collection, volume)
	}
	if q.NoEnd {
		vm.Doubts = append(vm.Doubts, copy.EraseNoEnd)
	}
	if q.Again {
		vm.Doubts = append(vm.Doubts, copy.EraseAgain)
	}
	switch {
	case q.Known != nil:
		vm.Lead, vm.Text = copy.EraseGivenUp(q.Known.Tape, string(q.Known.Condition)), copy.EraseGivenUpNote
		if q.Known.OnlyFiles > 0 {
			vm.Only = amount(q.Known.OnlyFiles, q.Known.OnlyBytes)
		}
		if q.Known.NotSeenFiles > 0 {
			vm.NotSeen = amount(q.Known.NotSeenFiles, q.Known.NotSeenBytes)
			vm.Doubts = append(vm.Doubts, copy.EraseNotSeen)
		}
		if q.Known.Unknown {
			vm.Doubts = append(vm.Doubts, copy.UnlistedNote(q.Known.Tape))
		}
	case q.Archive != nil:
		vm.Lead, vm.Text = copy.EraseOther, copy.EraseOtherNote
		vm.Read = ui.Link{Label: copy.RecoveryReadButton, Href: routes.Recovery()}
	}
	return vm
}

func amount(files, bytes int64) string {
	return copy.ProblemAmount(format.CountOf(files, "file", "files"), format.Bytes(bytes))
}

// newWrong returns nil unless there is another tape in the drive, or one was ejected. A tape about
// which the job asks is not wrong: NewQuestion has it.
func newWrong(r app.TapeRequest) *WrongVM {
	j := r.Job
	var loaded *drives.Loaded
	if r.Drive != nil && (j.HoldsDrive || r.Drive.Job == 0) { // or it is the tape of another job
		loaded = r.Drive.Loaded
	}
	if loaded == nil {
		if name := j.Wait.OutTape; name != "" {
			return newOther(copy.OtherOut, j.Wait.OutNumber, name, j.Wait.OutNoEnd)
		}
		if j.Wait.WrongTape == "" || j.Wait.Kept != "" {
			return nil // nothing was wrong, or somebody has taken out the tape that the job left in
		}
		title := copy.WrongOther(j.Wait.WrongTape)
		if number := j.Wait.WrongNumber; number != "" {
			title = copy.WrongNamed(number, j.Wait.WrongTape)
		}
		// The step knows best what was wrong with it.
		return &WrongVM{Title: title, Text: cmp.Or(currentDetail(j), copy.WrongEjected)}
	}
	vm := &WrongVM{Eject: EjectTape(*r.Drive, requestID(j.ID))}
	wantsBlank := j.Wait.Reason != job.ReasonTape
	generation, refusal := loaded.Cartridge.Generation, r.Drive.Refusal()
	if generation == 0 && loaded.Cartridge.Variant == tape.Ordinary {
		refusal = "" // nobody knows what it is, which the job finds out
	}
	if loaded.Used {
		switch {
		case loaded.Tape != "" && loaded.Tape != r.Want.Number, loaded.Tape == "" && !wantsBlank && r.Want.Number != "":
			other := newOther(copy.OtherInside, loaded.Tape, loaded.Cartridge.KnownAs(), j.Wait.OutNoEnd && loaded.Tape == j.Wait.OutNumber)
			other.Eject = vm.Eject
			return other
		case !wantsBlank:
			return nil // the right one, or the job knows its tape without a number
		}
	}
	untouched := ""
	if !loaded.Used {
		untouched = " " + copy.WrongUntouched
	}
	switch {
	case loaded.Tape != "" && loaded.Tape != r.Want.Number:
		vm.Title = copy.WrongNamed(loaded.Tape, loaded.Cartridge.Volume.Name)
		if wantsBlank {
			vm.Title += " " + copy.WrongNotBlank
		}
		vm.Text = copy.WrongCatalogNote + untouched + " " + copy.WrongStays + " " + copy.WrongPutBack(loaded.Tape)
	case refusal != "" && (wantsBlank || !r.Drive.Generation.Reads(generation)):
		vm.Title, vm.Text = copy.WrongRefused, refusal+untouched
	case loaded.Foreign:
		vm.Title, vm.Text = copy.WrongForeign, copy.WrongForeignNote+untouched
	case loaded.Blank && !wantsBlank:
		vm.Title, vm.Text = copy.WrongIsBlank, copy.WrongBlankNote+untouched
	case wantsBlank && loaded.WriteProtected:
		vm.Title, vm.Text = copy.WrongProtected, copy.WrongProtectedNote+untouched
	default: // the right one, so the job goes on in a moment
		return nil
	}
	return vm
}

// newOther is about a tape that a job has used, so that it is in nobody's way. noEnd means that the job has
// left it because it has no end of data.
func newOther(is func(string) string, number, name string, noEnd bool) *WrongVM {
	vm := &WrongVM{Fine: true, Title: is(copy.OtherNamed(number, name)), Text: copy.OtherNote}
	if noEnd {
		vm.Text = copy.OtherNoEnd
	}
	if number != "" {
		vm.Text += " " + copy.WrongPutBack(number)
	}
	if noEnd {
		vm.Text += " " + copy.OtherNoRepair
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
	foreign, protected := copy.KindForeignNote, copy.KindProtectedOwn // for a tape that has data already
	var kinds []TapeKindVM
	if blank {
		foreign, protected = copy.KindForeignAsk, copy.KindProtectedNote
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

// wrongSends says that a wrong tape sends a second notification, and what it says about the tape
// of the catalog that is in the drive, or was. It is "" for a job that waits for no tape.
func wrongSends(r app.TapeRequest) string {
	j := r.Job
	if j.State != job.Waiting || j.Cancelling || j.Wait == nil || j.Wait.Reason != job.ReasonTape && j.Wait.Reason != job.ReasonBlankTape {
		return ""
	}
	number := j.Wait.WrongNumber
	if r.Drive != nil && r.Drive.Loaded != nil && r.Drive.Loaded.Tape != "" && r.Drive.Loaded.Tape != r.Want.Number {
		number = r.Drive.Loaded.Tape
	}
	instead := copy.InsertNotBlank
	if j.Wait.Reason == job.ReasonTape {
		instead = ""
		if want := cmp.Or(j.Wait.Tape, r.Want.Number); want != "" {
			instead = copy.InsertNot(want)
		}
	}
	if number == "" || instead == "" {
		return copy.InsertWrongSends
	}
	return copy.InsertWrongSendsOne(number, instead)
}

func newSide(r app.TapeRequest, now time.Time) SideVM {
	vm := SideVM{ID: sideID(r.Job.ID)}
	if n := r.Notified; n != nil {
		vm.Notified = &NotifiedVM{At: format.DateTime(n.At, now), Title: n.Title, Text: n.Text}
		vm.Wrong = wrongSends(r)
	}
	if r.Drive == nil {
		return vm
	}
	var holder *job.Job
	if r.Job.HoldsDrive {
		holder = &r.Job
	}
	vm.Drive = new(newDrive(*r.Drive, holder, now, vm.ID))
	if b := r.Before; b != nil && b.FinishedAt != nil {
		result := copy.InsertBeforeDone
		switch {
		case badTape(*b):
			result = copy.InsertBeforeBadTape
		case b.Kind == checking.Name || app.ProofOf(*b) == app.ReadBack:
			result = copy.InsertBeforeVerified
		case warned(*b):
			result = copy.InsertBeforeWarned
		}
		vm.Before = copy.InsertBefore(strconv.FormatInt(b.ID, 10), b.Title, format.DateTime(*b.FinishedAt, now), result)
	}
	return vm
}
