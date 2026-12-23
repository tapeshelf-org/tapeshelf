package jobs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking/drivecheck"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                            layout.ShellVM
	RunningCard, Queue, Done, Drives templ.Component
	NotQueued, Problems              templ.Component
	Blank, Notify, Buffer, Away      templ.Component
}

// RunningCardVM has a card for every job that has begun and not ended: one for each
// drive at most, and those that the user has put aside.
type RunningCardVM struct {
	Status string // one sentence for each job, read out when it changes
	Cards  []CardVM
}

type CardVM struct {
	ID, Title, Meta string
	State           string
	Tone            ui.Tone
	Box             ui.BoxKind
	Instruction     string // what the user has to do; empty for nothing
	HasProgress     bool
	Pct             int
	Percent         string
	Amounts         string // "60 of 96 GB · 108 MB/s from the NAS · about 6 min left"
	BarLabel        string
	Fill            ui.Fill
	Steps           []StepVM
	Note            string
	InsertURL       string // the page about the tape that the job waits for, or ""
	Actions         []ui.Action
	// Spool says what waits on another computer with the drive, see docs/drive-agent.md, after
	// SpoolLead, and Way what was measured on the way of the files there. They are only for
	// such a drive.
	SpoolLead, Spool string
	Way              *elsewhere.WayVM
}

type StepVM struct {
	ui.StepProps
	Detail  string
	ShowBar bool
}

// QueueVM is what comes next.
type QueueVM struct{ Rows []QueueRowVM }

type QueueRowVM struct {
	ID, Title, Caption string
	Details            ui.Link // its label is "" without any
	Pill               string  // empty for none
	Tone               ui.Tone
	Moves, Actions     []ui.Action
}

// DoneVM is the newest part of the history.
type DoneVM struct {
	Rows       []DoneRowVM
	HistoryURL string
}

type DoneRowVM struct {
	When, Title, What, Result string
	Tone                      ui.Tone
	LogURL                    string
}

// HistoryVM is one page of the whole history.
type HistoryVM struct {
	Shell    layout.ShellVM
	Rows     []DoneRowVM
	OlderURL string // empty on the last page
}

// DrivesVM has all drives.
type DrivesVM struct{ Drives []DriveVM }

type DriveVM struct {
	Model, State string
	Tone         ui.Tone
	Tape, Code   string // Code is the number of the tape, such as "T008"
	Job          string
	Room         string // on a tape of the catalog, when somebody has written to it last
	Note         string // what is going on, if that needs an explanation
	// Eject has no URL if there is no tape, or if a job uses it.
	Eject  ui.Action
	Leaves LeavesVM
}

// LeavesVM says what becomes of the tape in a drive without a person. It is empty unless
// tapeshelf ejects tapes by itself. Keep has no URL if there is nothing to keep it from.
type LeavesVM struct {
	Text string
	Keep ui.Action
}

// newRunningCard gets about how long the jobs still take, by their numbers. A job that takes
// longer than told gets a message when it has finished; nobody gets one if told is nil.
func newRunningCard(jobs []job.Job, list []drives.Drive, times map[int64]app.JobTime, told *time.Duration, now time.Time) RunningCardVM {
	if len(jobs) == 0 {
		return RunningCardVM{Status: copy.JobsNone}
	}
	var vm RunningCardVM
	var states []string
	for _, j := range jobs {
		c := newCard(j, times[j.ID], tells(j, times[j.ID], told, now), now)
		switch {
		case j.SecondDrive != "":
			c.Meta += " · " + copy.JobOnDrives(j.Drive, j.SecondDrive)
		case len(jobs) > 1 && j.Drive != "":
			c.Meta += " · " + copy.JobOnDrive(j.Drive)
		}
		if i := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == j.Drive }); i >= 0 && j.HoldsDrive {
			if note := Calibrates(list[i], now); note != "" && !j.Cancelling {
				c.State, c.Tone, c.Instruction = copy.DriveCalibrating, ui.Info, note
			}
			nameTape(c.Steps, list[i].Loaded)
		}
		vm.Cards = append(vm.Cards, c)
		states = append(states, copy.JobStatus(c.Title, c.State))
	}
	vm.Status = strings.Join(states, " ")
	return vm
}

// toldAfter says how long a job has to take to be told when it has finished, or is nil if
// nobody is told.
func toldAfter(all []app.Messages) *time.Duration {
	for _, m := range all {
		if slices.Contains(m.Events, config.EventJobFinished) {
			return &m.Longer
		}
	}
	return nil
}

// tells says whether the end of a job that runs is told, with the rule of app.Notices.
func tells(j job.Job, left app.JobTime, told *time.Duration, now time.Time) bool {
	if told == nil || j.StartedAt == nil || left.Sum() == 0 {
		return false
	}
	return now.Sub(*j.StartedAt)+left.Sum() > *told
}

// withSpools adds to the cards what waits in the spool of a drive on another computer. A job whose
// drive has gone with its computer hears when and why the connection has ended, and that the
// computer goes on alone.
func withSpools(vm RunningCardVM, jobs []job.Job, list []drives.Drive, hub remote.HubState, now time.Time) RunningCardVM {
	for i, j := range jobs {
		k := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == j.Drive })
		if i >= len(vm.Cards) || k < 0 || list[k].Computer == "" {
			continue
		}
		d, c := list[k], &vm.Cards[i]
		switch {
		case j.Spool != nil:
			c.SpoolLead, c.Spool = copy.ElsewhereWaitsOn(format.Bytes(j.Spool.Waiting), d.Computer), copy.ElsewhereWaitsThere
			if m, ok := elsewhere.MeasuredOf(hub, d, j.ID, j.Spool); ok {
				if way := elsewhere.NewWay(m); way.Full != "" {
					c.Way = &way
				}
			}
		case d.State == drives.StateGone && j.State == job.Waiting && !d.OffSince.IsZero():
			if c.Instruction == copy.JobConnectDrive {
				c.Instruction = copy.ElsewhereJobOff(d.Computer, format.At(d.OffSince, now))
			}
		case d.State == drives.StateGone && j.State == job.Waiting:
			if c.Instruction == copy.JobConnectDrive { // the job says nothing of its own
				at, why := "", ""
				if e := hub.Ended; e != nil && e.Computer == d.Computer {
					at, why = format.At(e.At, now), e.Reason
				}
				c.Instruction = copy.ElsewhereEnded(d.Computer, at, why)
			}
			c.SpoolLead, c.Spool = copy.ElsewhereAlone, copy.ElsewhereGoesOn
		}
	}
	return vm
}

// nameTape says what is on the tape that a job writes to. Only the drive has that without
// another query, and it knows the tape as soon as that has its name.
func nameTape(steps []StepVM, l *drives.Loaded) {
	if l == nil || l.Tape == "" || l.Cartridge.Volume.Name == "" {
		return
	}
	for i := range steps {
		if steps[i].Title == copy.JobWriteTo(l.Tape) {
			steps[i].Title += " · " + l.Cartridge.Volume.Name
		}
	}
}

func newCard(j job.Job, left app.JobTime, told bool, now time.Time) CardVM {
	number := strconv.FormatInt(j.ID, 10)
	c := CardVM{
		ID: runningCardID + "-" + number, Title: j.Title, Meta: copy.JobMeta(number, whichTape(j)...),
		BarLabel: copy.JobProgress(j.Title),
	}
	act := func(label, url string) ui.Action {
		return ui.Action{Label: label, Of: j.Title, URL: url, Target: "#" + runningCardID}
	}
	pause, resume := act(copy.JobPause, routes.JobPause(j.ID)), act(copy.JobResume, routes.JobResume(j.ID))
	cancel := act(copy.JobCancel, routes.JobCancel(j.ID))
	cancel.Confirm = copy.JobCancelAsk(j.Title)

	c.State, c.Tone = StateOf(j)

	moving := false // the amounts change
	switch j.State {
	case job.Running:
		moving = true
		if j.StartedAt != nil {
			c.Note = copy.JobStarted(format.DateTime(*j.StartedAt, now))
		}
		c.Note = strings.TrimSpace(c.Note + " " + doneIn(j, left, told))
		c.Actions = []ui.Action{pause, cancel}
	case job.Pausing:
		moving = true
		c.Note = copy.JobPausesSoon
		pause.Label, pause.Busy = copy.JobPauseBusy, true
		resume.Label = copy.JobKeepRunning
		c.Actions = []ui.Action{pause, resume, cancel}
	case job.Waiting:
		_, c.Instruction = waitingFor(j)
		c.Box, c.Fill = ui.BoxWarn, ui.FillGrey
		c.Note = waitNote(j, now)
		if WaitsForTape(j) {
			c.InsertURL = routes.JobInsertTape(j.ID)
		}
		c.Actions = append(waitButtons(j, runningCardID), cancel)
	case job.Paused:
		c.Fill = ui.FillGrey
		c.Note = driveNote(j)
		resume.Kind = ui.BtnPrimary
		c.Actions = []ui.Action{resume, cancel}
		if j.HoldsDrive {
			c.Actions = []ui.Action{resume, act(copy.JobSkip, routes.JobSkip(j.ID)), cancel}
		}
	default: // job.Stopped
		c.Box, c.Fill = ui.BoxBad, ui.FillGrey
		c.Instruction = currentDetail(j)
		c.Note = copy.JobLeftDrive
		c.Actions = []ui.Action{resume, cancel}
	}
	if j.Cancelling {
		c.Note, c.InsertURL = copy.JobEndsSoon, ""
		cancel.Label, cancel.Busy = copy.JobCancelBusy, true
		c.Actions = []ui.Action{cancel}
	}

	asks := CurrentStep(j).Name == job.StepSummary
	// Between two steps, the progress is still that of the step before.
	if p := j.Progress; p != nil && p.Total.Bytes > 0 && CurrentStep(j).Name != "" {
		c.HasProgress = true
		c.Pct = format.Percent(p.Done.Bytes, p.Total.Bytes)
		c.Percent = strconv.Itoa(c.Pct) + "%"
		amounts := []string{format.BytesOf(p.Done.Bytes, p.Total.Bytes)}
		if moving && p.Rate > 0 {
			rate := format.Rate(p.Rate)
			if CurrentStep(j).Name == job.StepWrite && j.Collection != "" {
				rate = copy.JobRateFromNAS(rate)
			}
			amounts = append(amounts, rate)
		}
		if moving && p.Remaining > 0 {
			about := copy.JobLeft(format.About(p.Remaining))
			if CurrentStep(j).Name == job.StepWrite && left.Verify > 0 {
				about = copy.JobThenReadBack(about)
			}
			amounts = append(amounts, about)
		}
		c.Amounts = strings.Join(amounts, " · ")
		if asks {
			c.Amounts = copy.JobNothingWritten(format.Bytes(p.Total.Bytes))
		}
	}
	for _, s := range stepsNow(j) {
		step := newStep(s, j)
		if step.State == ui.StepCurrent {
			step.ShowBar = c.HasProgress && !asks
			if step.Detail == c.Instruction {
				step.Detail = "" // it is above, where the user looks first
			}
		}
		if step.State == ui.StepTodo && step.Detail == "" {
			step.Detail = whatComes(s.Name, j.Kind)
		}
		if asks && s.Name == job.StepWrite {
			step.Detail = copy.JobAfterSummary
		}
		c.Steps = append(c.Steps, step)
	}
	return c
}

// doneIn says when a job that runs is done, or "" if nobody knows. While it moves the data of
// the tape that it writes or checks, it needs no other one. told says whether somebody gets a
// message then.
func doneIn(j job.Job, left app.JobTime, told bool) string {
	if left.Sum() == 0 {
		return ""
	}
	about := format.About(left.Sum())
	if j.TapeCount > 1 {
		return copy.JobTapeDoneIn(about)
	}
	text := copy.JobDoneIn(about, left.Verify > 0 && left.Read+left.Write > 0, told)
	if step := CurrentStep(j).Name; writes(j) && (step == job.StepWrite || step == job.StepVerify) || j.Kind == checking.Name && step == job.StepVerify {
		text = copy.JobNoTapeChange + " " + text
	}
	return text
}

// writes reports whether a job writes files of a collection to a tape.
func writes(j job.Job) bool { return j.Kind == collection.WriteJob || j.Kind == copying.Name }

// whatComes describes a step that has not begun, and about which the job does not say anything.
func whatComes(step, kind string) string {
	switch {
	case !writes(job.Job{Kind: kind}):
		return ""
	case step == job.StepVerify:
		return copy.JobVerifyNote
	case step == job.StepFinalize:
		return copy.JobFinalizeNote
	}
	return ""
}

// StateOf returns the state of a job that has begun and not ended, in words.
func StateOf(j job.Job) (state string, tone ui.Tone) {
	if j.Cancelling {
		return copy.JobCancelling, ui.Warn
	}
	switch j.State {
	case job.Running:
		return copy.JobRunning, ui.Info
	case job.Pausing:
		return copy.JobPausing, ui.Info
	case job.Waiting:
		state, _ = waitingFor(j)
		return state, ui.Warn
	case job.Paused:
		return copy.JobPaused, ""
	default: // job.Stopped
		return copy.JobStopped, ui.Bad
	}
}

// Doing says what a job that has begun is doing, or what it waits for and what the user has to do.
// It is "" if the job does not say.
func Doing(j job.Job) string {
	if j.State == job.Waiting && !j.Cancelling {
		_, instruction := waitingFor(j)
		return instruction
	}
	return currentDetail(j)
}

// CurrentStep returns the step that has begun and is not over, or an empty one.
func CurrentStep(j job.Job) job.Step {
	i := slices.IndexFunc(j.Steps, func(s job.Step) bool { return s.State == job.StepRunning })
	if i < 0 {
		return job.Step{}
	}
	return j.Steps[i]
}

func currentDetail(j job.Job) string { return CurrentStep(j).Detail }

// waitingFor returns the state in words and what the user has to do. The step knows
// that best, such as which cartridge it needs.
func waitingFor(j job.Job) (state, instruction string) {
	w := j.Wait
	if w == nil {
		w = &job.Wait{}
	}
	switch w.Reason {
	case job.ReasonTape:
		state, instruction = copy.JobWaitsForTape, copy.JobInsertOwnTape
		if w.Tape != "" {
			instruction = copy.JobInsertTape(w.Tape)
		}
	case job.ReasonBlankTape:
		state, instruction = copy.JobWaitsForTape, copy.JobInsertBlank(format.Generation(w.Generation))
	case job.ReasonDrive:
		state, instruction = copy.JobWaitsForDrive, copy.JobConnectDrive
		if w.Drive != "" {
			return state, copy.JobWaitsForSecond(w.Drive)
		}
	case job.ReasonSource:
		state, instruction = copy.JobWaitsForSource, copy.JobFindSource
	case job.ReasonCleaning:
		state, instruction = copy.JobWaitsForClean, copy.JobCleanDrive
	default: // job.ReasonDecision
		state, instruction = copy.JobWaitsForAnswer, copy.JobDecide
		if w.Answer != "" {
			instruction = copy.JobAnswered
		}
	}
	return state, cmp.Or(currentDetail(j), instruction)
}

func waitNote(j job.Job, now time.Time) string {
	var parts []string
	if w := j.Wait; w != nil {
		if !w.Since.IsZero() {
			parts = append(parts, copy.JobWaitsSince(format.DateTime(w.Since, now)))
		}
		if w.SnoozedUntil != nil {
			parts = append(parts, copy.JobRemindsAt(format.DateTime(*w.SnoozedUntil, now)))
		}
	}
	return strings.Join(append(parts, driveNote(j)), " ")
}

func driveNote(j job.Job) string {
	if j.HoldsDrive {
		if j.SecondDrive != "" {
			return copy.JobHoldsBoth
		}
		return copy.JobHoldsDrive
	}
	return strings.TrimSpace(copy.JobLeftDrive + " " + j.Blocked)
}

func newStep(s job.Step, j job.Job) StepVM {
	vm := StepVM{StepProps: ui.StepProps{Title: stepTitle(s.Name, j), State: ui.StepTodo}, Detail: s.Detail}
	switch s.State {
	case job.StepRunning:
		vm.State = ui.StepCurrent
	case job.StepDone:
		vm.State = ui.StepDone
		if s.Rate > 0 {
			vm.Aside = format.Rate(s.Rate)
		}
		if s.Warning {
			vm.State = ui.StepWarned
		}
	}
	return vm
}

// whichTape returns such as "T010" and "tape 2 of 3". While the job waits for a tape, that is the
// tape to insert, and no other one. A blank tape has no number yet, so a copy names none then. A job
// that does not count its tapes, such as a copy, has two while it uses two drives.
func whichTape(j job.Job) []string {
	where := slices.Clone(j.TapesInUse())
	if w := j.Wait; w != nil && WaitsForTape(j) {
		switch {
		case w.Tape != "":
			where = []string{w.Tape}
		case w.Reason != job.ReasonTape && j.TapeIndex == 0 && len(j.Tapes) > 1:
			where = nil
		}
		if w.Also != nil && w.Also.Tape != "" {
			where = append(where, w.Also.Tape)
		}
	}
	if j.TapeCount > 1 {
		where = append(where, copy.JobTapeOf(strconv.Itoa(j.TapeIndex), strconv.Itoa(j.TapeCount)))
	}
	return where
}

// stepsNow returns the steps for the present tape. For each one, a job plans again. What comes
// before the first plan stays with the first tape.
func stepsNow(j job.Job) []job.Step {
	for i, s := range slices.Backward(j.Steps) {
		if s.Name == job.StepPlan && s.State != job.StepPending {
			if !slices.ContainsFunc(j.Steps[:i], func(s job.Step) bool { return s.Name == job.StepPlan }) {
				return j.Steps
			}
			return j.Steps[i:]
		}
	}
	return j.Steps
}

func stepTitle(name string, j job.Job) string {
	switch name {
	case job.StepSummary:
		return copy.JobSummary
	case job.StepPrepare:
		return copy.JobPrepare
	case job.StepPlan:
		return copy.JobPlan
	case job.StepFormat:
		return copy.JobFormat
	case job.StepRead:
		return copy.JobRead
	case job.StepWrite:
		if tapes := j.PresentTapes(); len(tapes) == 1 {
			return copy.JobWriteTo(tapes[0])
		}
		return copy.JobWrite
	case job.StepVerify:
		return copy.JobVerify
	case job.StepFinalize:
		if writes(j) {
			return copy.JobDescribe
		}
		return copy.JobFinalize
	case job.StepClean:
		return copy.JobClean
	}
	return name
}

// coming is what is known about the jobs in the queue besides themselves.
type coming struct {
	times   map[int64]app.JobTime
	changes []app.TapeChange
}

func newQueue(jobs []job.Job, next coming, now time.Time) QueueVM {
	// The arrows move a job only among those that wait for a drive.
	movable := func(j job.Job) bool { return j.State == job.Queued && !j.HoldsDrive }
	var order []int64
	for _, j := range jobs {
		if movable(j) {
			order = append(order, j.ID)
		}
	}
	var vm QueueVM
	for _, j := range jobs {
		row := newQueueRow(j, next, now)
		if movable(j) {
			move := func(label, glyph string, to job.Direction, end int64) ui.Action {
				return ui.Action{
					Label: label, Of: j.Title, Glyph: glyph, URL: routes.JobMove(j.ID), Name: "to", Value: string(to),
					Target: "#" + queueID, Disabled: j.ID == end, Repeats: true,
				}
			}
			row.Moves = []ui.Action{
				move(copy.JobMoveUp, "↑", job.Up, order[0]),
				move(copy.JobMoveDown, "↓", job.Down, order[len(order)-1]),
			}
			if j.ID == order[0] {
				row.Pill = copy.JobNextWith(row.Pill)
			}
		}
		vm.Rows = append(vm.Rows, row)
	}
	return vm
}

func newQueueRow(j job.Job, next coming, now time.Time) QueueRowVM {
	row := QueueRowVM{ID: queueID + "-" + strconv.FormatInt(j.ID, 10), Title: j.Title}
	if j.Position > 0 {
		row.Title = copy.JobPlace(format.Count(j.Position), j.Title)
	}
	if len(j.Tapes) > 0 {
		row.Pill, row.Tone = strings.Join(j.Tapes, " + "), ui.Warn
	}
	var caption []string
	if p := j.Progress; p != nil && p.Total.Bytes > 0 && j.StartedAt == nil {
		caption = append(caption, format.Bytes(p.Total.Bytes))
	}
	switch {
	case j.Automatic:
		caption = append(caption, copy.JobAutomatic)
	case j.AddedBy != "":
		caption = append(caption, copy.JobAddedBy(j.AddedBy))
	}
	if i := slices.IndexFunc(next.changes, func(c app.TapeChange) bool { return c.Job == j.ID }); i >= 0 {
		c := next.changes[i]
		caption = append(caption, whatToInsert(c))
		if c.Blank {
			row.Pill, row.Tone = copy.JobNeedsBlank(c.From), ui.Warn
		}
	}
	if t := next.times[j.ID]; t.Write > 0 && t.Read == 0 {
		caption = append(caption, copy.JobPlusReadBack(format.About(t.Write)))
	} else if t.Sum() > 0 {
		caption = append(caption, format.About(t.Sum()))
	}
	if j.Kind == copying.Name && len(j.Tapes) > 0 {
		row.Details = ui.Link{Label: copy.JobDetails, Href: routes.TapesWith(routes.TapesView{Tape: j.Tapes[0]})}
	}
	act := func(label, method, url, target string) ui.Action {
		return ui.Action{Label: label, Of: j.Title, Method: method, URL: url, Target: "#" + target}
	}
	remove := act(copy.JobRemove, "DELETE", routes.Job(j.ID), queueID)
	switch {
	case j.State == job.Scheduled:
		if j.ScheduledAt != nil {
			caption = append([]string{format.DateTime(*j.ScheduledAt, now)}, caption...)
		}
		if len(j.Tapes) > 0 {
			caption = append(caption, copy.JobWillNeed(strings.Join(j.Tapes, " + ")))
		}
		row.Pill, row.Tone = copy.JobScheduled, ui.Muted
		row.Actions = []ui.Action{act(copy.JobRunNow, "", routes.JobRunNow(j.ID), queueID), remove}
	case j.StartedAt != nil:
		// Somebody has resumed it, so it can only be cancelled. If its drive is there,
		// it is in the card above in a moment.
		cancel := act(copy.JobCancel, "", routes.JobCancel(j.ID), runningCardID)
		cancel.Confirm = copy.JobCancelAsk(j.Title)
		row.Actions = []ui.Action{cancel}
		if j.HoldsDrive {
			row.Pill, row.Tone = copy.JobContinues, ui.Info
		}
	default:
		row.Actions = []ui.Action{remove}
	}
	if j.Blocked != "" {
		caption = append(caption, j.Blocked)
	}
	row.Caption = strings.Join(caption, " · ")
	return row
}

// whatToInsert says which tapes somebody has to insert for a job in the queue, and when.
func whatToInsert(c app.TapeChange) string {
	about := ""
	if c.In > 0 {
		about = format.About(c.In)
	}
	becomes := ""
	if c.Blank {
		becomes = c.Tape
	}
	first := c.From
	if first == "" && !c.Blank {
		first = c.Tape
	}
	return copy.JobInsertIn(first, c.Blank, becomes, about, c.Both)
}

// doneFor is how long a job stays on the page.
const doneFor = 30 * 24 * time.Hour

func newDone(page paging.Page[job.Job], late map[int64][]app.Setback, now time.Time) DoneVM {
	var vm DoneVM
	for _, j := range page.Items {
		if j.FinishedAt != nil && now.Sub(*j.FinishedAt) <= doneFor {
			vm.Rows = append(vm.Rows, newDoneRow(j, late[j.ID], now))
		}
	}
	if page.Next != "" || len(vm.Rows) < len(page.Items) {
		vm.HistoryURL = routes.JobHistory("")
	}
	return vm
}

func newHistory(shell layout.ShellVM, page paging.Page[job.Job], late map[int64][]app.Setback, now time.Time) HistoryVM {
	vm := HistoryVM{Shell: shell}
	for _, j := range page.Items {
		vm.Rows = append(vm.Rows, newDoneRow(j, late[j.ID], now))
	}
	if page.Next != "" {
		vm.OlderURL = routes.JobHistory(page.Next)
	}
	return vm
}

// newDoneRow gets the problems that the job got over.
func newDoneRow(j job.Job, late []app.Setback, now time.Time) DoneRowVM {
	row := DoneRowVM{Title: j.Title, What: lastDetail(j), LogURL: routes.JobLog(j.ID)}
	if j.State == job.Cancelled {
		row.What = howFar(j)
	}
	if j.FinishedAt != nil {
		row.When = format.Date(*j.FinishedAt, now)
		if row.What == "" && j.StartedAt != nil {
			row.What = copy.JobTook(format.Duration(j.FinishedAt.Sub(*j.StartedAt)))
		}
	}
	if j.TapeCount > 1 && writes(j) && j.State == job.Done { // the last step knows only of the last one
		row.What = copy.JobLastOf(format.Count(j.TapeCount), row.What)
	}
	if len(late) > 0 && j.State == job.Done {
		row.What = strings.TrimSpace(whyLate(late, now) + " " + row.What)
	}
	switch j.State {
	case job.Failed:
		row.Result, row.Tone = copy.JobResultFailed, ui.Bad
	case job.Cancelled:
		row.Result = copy.JobResultCancelled
	default: // job.Done
		row.Result, row.Tone = copy.JobResultDone, ui.Ok
		switch {
		case j.Kind == checking.Name:
			row.Result = copy.JobResultHealthy
			if badTape(j) {
				row.Result, row.Tone = copy.JobResultBadTape, ui.Bad
			}
		case j.Kind == drivecheck.Name && warned(j): // the drive can be what is wrong, and not the tapes
			row.Result, row.Tone = copy.JobResultBadDrive, ui.Warn
		case len(late) > 0:
			row.Result, row.Tone = copy.JobResultLate, ui.Warn
		case verified(j):
			row.Result = copy.JobResultVerified
		}
	}
	return row
}

// badTape reports whether a check has found something wrong with its tape. Such a job is done too, and
// only the warning of its step says so.
func badTape(j job.Job) bool { return j.Kind == checking.Name && warned(j) }

// warned reports whether a step could not do what it should.
func warned(j job.Job) bool {
	return slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Warning })
}

// verified reports whether a job has read back what it has written. The two kinds that only read tapes
// have a step with this name too, and it is also done when it has found something wrong.
func verified(j job.Job) bool {
	return j.Kind != checking.Name && j.Kind != drivecheck.Name &&
		slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State == job.StepDone && !s.Warning })
}

// whyLate says what has held up a job, and until when. If that was more than one thing, the first
// one has to do; the log has all of them.
func whyLate(late []app.Setback, now time.Time) string {
	first, last := late[0], late[len(late)-1]
	why := copy.JobLateOther
	switch first.Kind {
	case app.ProblemSource:
		why = copy.JobLateSource(first.Path)
	case app.ProblemPowerCut:
		why = copy.JobLatePower
	case app.ProblemDriveGone:
		why = copy.JobLateDrive(first.Gone.Times, first.Gone.Ended)
	case app.ProblemWriteError:
		why = copy.JobLateTape
		if first.Tape != "" {
			why = copy.JobLateWrite(first.Tape)
		}
	case app.ProblemVerifyFailed:
		why = copy.JobLateVerify(first.Tape)
	case app.ProblemTapeUnreadable:
		why = copy.JobLateUnreadable(first.Tape)
	case app.ProblemTapeTooSmall:
		why = copy.JobLateTooSmall(first.Tape)
	}
	return copy.JobLate(format.DateTime(first.From, now), why, format.DateTime(last.Until, now))
}

// lastDetail is the reason of a failure, or what the last step with something to say
// has done.
func lastDetail(j job.Job) string {
	for _, s := range slices.Backward(j.Steps) {
		if s.Detail != "" {
			return s.Detail
		}
	}
	return ""
}

// howFar says at which step a job was when it was cancelled, and what it has left behind.
func howFar(j job.Job) string {
	at := slices.IndexFunc(j.Steps, func(s job.Step) bool { return s.State != job.StepDone })
	if at < 0 || j.StartedAt == nil {
		return copy.JobNotBegun
	}
	step := j.Steps[at]
	var amount, tape string
	// The other steps move no data, and the progress is still that of an earlier one.
	moves := step.Name == job.StepRead || step.Name == job.StepWrite || step.Name == job.StepVerify
	if p := j.Progress; p != nil && moves && step.State == job.StepCancelled && p.Done.Bytes > 0 && p.Done.Bytes < p.Total.Bytes {
		amount = format.BytesOf(p.Done.Bytes, p.Total.Bytes)
	}
	if j.TapeCount > 1 {
		tape = copy.JobTapeOf(strconv.Itoa(j.TapeIndex), strconv.Itoa(j.TapeCount))
	}
	parts := []string{copy.JobCameTo(stepTitle(step.Name, j), amount, tape)}
	if step.Detail != "" {
		parts = append(parts, step.Detail)
	}
	if writes(j) { // what it has put on the tapes before this one
		for _, s := range slices.Backward(j.Steps[:at]) {
			if s.Name == job.StepFinalize && s.Detail != "" {
				parts = append(parts, copy.JobTapeBefore(s.Detail))
				break
			}
		}
	}
	return strings.Join(parts, " ")
}

// NewDrives gets the jobs that are under way too, because a drive is idle for the
// registry while its job is paused. fragment is the one that shows them, for their buttons.
func NewDrives(list []drives.Drive, jobs []job.Job, now time.Time, fragment string) DrivesVM {
	var vm DrivesVM
	for _, d := range list {
		var holder *job.Job
		if i := slices.IndexFunc(jobs, func(j job.Job) bool { return j.Holds(d.Serial) }); i >= 0 {
			holder = &jobs[i]
		}
		one := newDrive(d, holder, now, fragment)
		// The tape of a paused job stays, because it goes on with it.
		if d.Loaded != nil && d.State != drives.StateGone && d.Job == 0 && (holder == nil || holder.State == job.Waiting) {
			one.Eject = ejectTape(d, fragment)
		}
		vm.Drives = append(vm.Drives, one)
	}
	return vm
}

// roomOf says how much room the tape in a drive has, and around the job that writes to it.
func roomOf(r app.TapeRoom) string {
	switch {
	case r.Writing:
		return copy.JobRoomAround(format.Bytes(r.Before), format.Bytes(r.After))
	case r.Known:
		return copy.JobRoom(format.Bytes(r.Free))
	}
	return ""
}

// withComputers names the computer of a drive that is in another one, and says why such a drive
// is not connected while its computer is not.
func withComputers(vm DrivesVM, list []drives.Drive, hub remote.HubState) DrivesVM {
	for i, d := range list {
		if d.Computer == "" || i >= len(vm.Drives) {
			continue
		}
		vm.Drives[i].Model = copy.JobDriveOn(vm.Drives[i].Model, d.Computer)
		on := slices.ContainsFunc(hub.Agents, func(a remote.AgentState) bool { return a.Computer.Name == d.Computer })
		if d.State == drives.StateGone && !on && vm.Drives[i].Note == "" {
			vm.Drives[i].Note = copy.JobDriveComputerOff
		}
	}
	return vm
}

// ejectTape ejects the tape that is in the drive now, and no other one that somebody inserts
// before the button is pressed.
func ejectTape(d drives.Drive, target string) ui.Action {
	return forStay(ui.Action{Label: copy.DriveEject, URL: routes.DriveEject(d.Serial)}, d, target)
}

func forStay(a ui.Action, d drives.Drive, target string) ui.Action {
	a.Of, a.Target = d.Serial, "#"+target
	if stay := d.Loaded.Stay; stay != "" {
		a.Name, a.Value, a.Key = "stay", stay, "tape"
	}
	return a
}

// Calibrates explains why a drive with a new tape is busy for so long, or is "" if it does
// not calibrate one.
func Calibrates(d drives.Drive, now time.Time) string {
	if d.Calibrating.IsZero() {
		return ""
	}
	usual, longest := d.Generation.Calibration()
	return copy.DriveCalibrates(format.Generation(d.Generation), format.About(usual), format.Duration(longest), format.DateTime(d.Calibrating, now))
}

// newLeaves has the same words on every page.
func newLeaves(d drives.Drive, now time.Time, fragment string) LeavesVM {
	if d.Loaded == nil {
		return LeavesVM{}
	}
	switch l := d.Loaded.Leaving; {
	case l.Stuck:
		return LeavesVM{Text: copy.DriveStuck}
	case l.Kept:
		return LeavesVM{Text: copy.DriveKept}
	case !l.At.IsZero():
		keep := ui.Action{Label: copy.DriveKeep, URL: routes.DriveKeep(d.Serial), Size: ui.Size32}
		return LeavesVM{Text: copy.DriveLeaves(format.At(l.At, now)), Keep: forStay(keep, d, fragment)}
	}
	return LeavesVM{}
}

// newDrive gets the job that keeps the drive, or nil.
func newDrive(d drives.Drive, holder *job.Job, now time.Time, fragment string) DriveVM {
	vm := DriveVM{Model: copy.JobDriveModel(format.Generation(d.Generation), d.Model), Tape: copy.JobDriveEmpty}
	switch d.State {
	case drives.StateIdle:
		vm.State, vm.Tone = copy.JobDriveIdle, ui.Ok
	case drives.StateNeedsCleaning:
		vm.State, vm.Tone = copy.JobDriveCleaning, ui.Warn
	case drives.StateNew:
		vm.State, vm.Tone = copy.JobDriveNew, ui.Violet
		if d.Replaced() {
			vm.State, vm.Tone = copy.JobDriveReplaced, ui.Muted
		}
	case drives.StateGone:
		vm.State, vm.Tone, vm.Tape = copy.JobDriveGone, ui.Bad, ""
		if !d.Chosen() {
			vm.Tone = ui.Muted // no job waits for it
		}
		if !d.OffSince.IsZero() { // nothing is wrong
			vm.State, vm.Tone, vm.Note = copy.PowerSwitchedOff, ui.Muted, copy.PowerDriveOff(format.At(d.OffSince, now))
		}
	default: // drives.StateBusy
		vm.State, vm.Tone = copy.JobDriveBusy, ui.Info
		if d.Cleaning {
			vm.State = copy.JobDriveCleans
		} else if holder != nil && holder.ID == d.Job {
			vm.State = cmp.Or(workOf(*holder, d.Serial), vm.State)
		}
		if !d.Cleaning {
			vm.Tape = copy.JobDriveMoving // until the tape is known, if there is one
		}
	}
	if l := d.Loaded; l != nil {
		switch {
		case l.Tape != "":
			vm.Tape, vm.Code = l.Cartridge.Volume.Name, l.Tape
		case l.Blank:
			vm.Tape = copy.JobDriveBlank
		default:
			vm.Tape = copy.JobDriveForeign
		}
	}
	switch {
	case d.Job != 0:
		vm.Job = copy.JobDriveUsed(strconv.FormatInt(d.Job, 10))
	case holder != nil:
		vm.Job = copy.JobDriveKept(strconv.FormatInt(holder.ID, 10))
		if d.State == drives.StateIdle {
			vm.State, vm.Tone = copy.JobDriveBusy, ui.Info
		}
	}
	if note := Calibrates(d, now); note != "" {
		vm.State, vm.Tone, vm.Tape, vm.Note = copy.DriveCalibrating, ui.Info, copy.JobDriveNewTape, note
	}
	vm.Leaves = newLeaves(d, now, fragment)
	return vm
}

// OnlyReads reports whether a drive reads for a job that writes with another one at this moment.
func OnlyReads(j job.Job, serial string) bool {
	return serial != "" && j.SecondDrive == serial && j.State == job.Running && CurrentStep(j).Name == job.StepWrite
}

// workOf says in a word what a job does with the tape in a drive at the moment, or "".
func workOf(j job.Job, serial string) string {
	if serial == j.SecondDrive {
		if OnlyReads(j, serial) {
			return copy.JobDriveReads
		}
		return ""
	}
	if j.State != job.Running && j.State != job.Pausing {
		return ""
	}
	switch CurrentStep(j).Name {
	case job.StepFormat:
		return copy.JobDriveFormats
	case job.StepWrite:
		return copy.JobDriveWrites
	case job.StepRead, job.StepVerify:
		return copy.JobDriveReads
	}
	return ""
}
