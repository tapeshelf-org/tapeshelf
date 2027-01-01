package migration

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// MovePageVM is the page about one collection.
type MovePageVM struct {
	Shell layout.ShellVM
	Move  templ.Component // the fragment
}

// MoveVM is everything on the page about one collection.
type MoveVM struct {
	ID      string
	Header  ui.HeaderProps
	Trail   []ui.TrailStep
	Example string // the sample data is from another moment
	// Block is in place of everything else if there is nothing to move.
	Block   BlockVM
	State   StateVM
	Steps   []StepVM
	Hard    []HardVM
	Library LibraryVM
	Marks   MarksVM
	Rest    RestVM
	New     []NewVM
}

// StateVM is what a move does now, or why it does nothing. It is empty after the check.
type StateVM struct {
	Pill string
	Tone ui.Tone
	Text string
	Link ui.Link
	Kind ui.BoxKind
	Safe string
}

// StepVM is one of the four steps.
type StepVM struct {
	ui.StepProps
	Text string
	Kept string // the name of a tape in Text, which stays on one line
	Fill ui.Fill
	Pct  int
	Bar  bool
}

// HardVM are files that an old tape could not give, that a new one lacks, or that stay on an older copy.
type HardVM struct {
	Title, Text string
	Link        ui.Link
}

// LibraryVM is the replacement. It is empty before the check.
type LibraryVM struct {
	Title string
	Rows  []OldRowVM
	Done  bool
	Text  string
	// Fate says what becomes of each old tape.
	FateTitle, FateNote string
	Fate                []FateVM
	After               string
	ChangeURL           string // to keep old tapes or not; "" after the replacement
	Label               ui.Link
	Replace             ui.Action
}

// OldRowVM is an old tape and the new one in its place.
type OldRowVM struct{ Number, Name, To string }

// FateVM is a sentence that begins with the number of a tape.
type FateVM struct{ Number, Text string }

// MarksVM says how the old tapes are marked. It is empty before the check.
type MarksVM struct {
	Title, Why         string
	Chip, ChipStrong   string
	Txt, Sticker, Note string
	StickerKept        string // as StepVM.Kept
	StickerOnly        bool
	Rows               []MarkVM
	Print              ui.Link
}

// MarkVM is an old tape that gets its marks.
type MarkVM struct {
	Number, Name, State string
	Tone                ui.Tone
	Next                bool
	Later               *ui.Action
}

// RestVM are the other collections of the plan. It is empty if this one is not in it.
type RestVM struct {
	Title, SoFar string
	Rows         []RestRowVM
	Pct          int
}

// RestRowVM is a collection of the plan.
type RestRowVM struct {
	Name, URL, State string
	Tone             ui.Tone
	Current          bool
}

// NewVM is a new tape.
type NewVM struct{ Label, Code, Used, Folder string }

// newMove builds the page. keep is what the button Replace sends: whether old tapes become copies where
// the collection wants more.
func newMove(p app.MoveProgress, all map[string]collection.Collection, keep bool, now time.Time) MoveVM {
	m, to := p.Move, format.Generation(p.Generation)
	d := data{collections: all}
	name := d.name(m.Collection)
	vm := MoveVM{ID: sse.ID(moveID, moveArg(m.Collection, keep))}
	vm.Header = ui.HeaderProps{Back: ui.Link{Label: copy.MovedBack, Href: routes.MigrationPlan()}}
	if p.Example {
		for _, other := range p.All {
			if other.Begun() {
				vm.Example = copy.MovedExample(d.name(other.Collection))
			}
		}
	}
	if len(m.Old) == 0 {
		vm.Header.Title = copy.MovedTitle(name, to, "")
		vm.Block = BlockVM{copy.MovedNothing, copy.MovedNothingNote(name)}
		return vm
	}
	if all[m.Collection].Kind == collection.Snapshot && !m.Begun() { // the job refuses it
		vm.Header.Title = copy.MovedTitle(name, to, "")
		vm.Block = BlockVM{copy.MovedNothing, copy.MoveNotSnapshots(to)}
		return vm
	}

	var oldIDs, newIDs, newNames []string
	for _, t := range m.Old {
		oldIDs = append(oldIDs, t.ID)
	}
	for _, t := range m.New {
		newNames = append(newNames, t.Name)
		if t.ID != "" {
			newIDs = append(newIDs, t.ID)
		}
	}
	tapes := copy.And(newIDs...)
	if tapes == "" { // it gets its number when it is chosen
		tapes = format.CountOf(len(m.New), "new "+to+" tape", "new "+to+" tapes")
	}
	old := copy.And(oldIDs...)
	added := ""
	if m.Added > 0 {
		added = format.Bytes(m.Added)
	}

	state, step := copy.MovedNotStarted, 1
	vm.Header.Sub = copy.MovedWill(old, tapes)
	switch {
	case m.ReplacedAt != nil:
		state, step = copy.MovedIsReplaced, len(copy.MigrationTrail)
		vm.Header.Sub = copy.MovedSince(format.Date(*m.ReplacedAt, now), tapes)
	case m.Checked():
		state, step = copy.MovedReady, 4
		vm.Header.Sub = copy.MovedHolds(tapes, copy.And(newNames...), added, len(m.New) == 1)
	case m.Begun():
		state, step = copy.MovedCopying, 2
		if s := jobs.CurrentStep(*m.Job).Name; s == job.StepVerify || s == job.StepFinalize {
			state, step = copy.MovedVerifying, 3
		}
	case m.Job != nil:
		state = copy.MovedEndedEarly
	}
	vm.Header.Title, vm.Trail = copy.MovedTitle(name, to, state), trail(step)
	if !m.Checked() {
		vm.State = newState(m, name)
	}
	vm.Steps = newSteps(p, old, oldIDs, tapes, copy.And(newNames...), added, to)
	for _, t := range m.New {
		vm.New = append(vm.New, NewVM{
			Label: t.Name + " · " + to, Code: t.Barcode, Used: format.BytesOf(t.Bytes(), t.Capacity), Folder: copy.MovedWhat(partsOf(t)),
		})
	}
	vm.Rest = newRest(p, d, to)
	if !m.Checked() {
		return vm
	}

	for _, u := range p.FromNAS {
		where := u.Tape
		if i := slices.IndexFunc(m.Old, func(t library.Tape) bool { return t.ID == u.Tape }); i >= 0 {
			where += " (" + m.Old[i].Name + ")"
		}
		vm.Hard = append(vm.Hard, HardVM{Title: copy.MovedHard(format.CountOf(u.Files, "file", "files"), where), Text: copy.MovedHardNote})
	}
	for _, u := range p.Missing {
		vm.Hard = append(vm.Hard, HardVM{
			Title: copy.MovedLacks(u.Tape, format.CountOf(u.Files, "file", "files"), u.Files == 1), Text: copy.MovedLacksNote,
			Link: ui.Link{Label: copy.MovedLacksList, Href: routes.TapeMissing(u.Tape, "")},
		})
	}
	vm.Library = newLibrary(p, name, tapes, newIDs, vm.ID, keep)
	marks := p
	if !keep && p.ReplacedAt == nil { // what the button would do
		marks.OldTapes = slices.Clone(p.OldTapes)
		for i := range marks.OldTapes {
			marks.OldTapes[i].KeepAs = 0
		}
	}
	vm.Marks = newMarks(marks, name, tapes, copy.And(newNames...), vm.ID, now)
	return vm
}

// leaves is about the damaged older copies with files that the move leaves behind. done says that it has. Then the
// button Replace of the job asks about them, and tells the server what somebody has seen. keep is as for newMove.
func (vm *MoveVM) leaves(left []rebuilding.Unread, job int64, keep, done bool) {
	var on, unknown []string
	files := int64(0)
	for _, u := range left {
		link := ui.Link{Label: copy.RecoveryShowTape, Href: routes.TapesWith(routes.TapesView{Tape: u.Tape.ID})}
		if u.Files > 0 {
			on, files = append(on, u.Tape.ID), files+u.Files
			link = ui.Link{Label: copy.RecoverySeeFiles(leftFiles(u)), Href: routes.TapeLostFiles(u.Tape.ID)}
		}
		vm.Hard = append(vm.Hard, HardVM{Title: copy.MoveLeaves(u.Tape.ID, leftFiles(u)), Text: copy.MoveLeavesNote(u.Tape.ID, u.Files > 0, u.Unknown, done, u.Tape.NoEndAt != nil), Link: link})
		if u.Unknown {
			unknown = append(unknown, u.Tape.ID)
		}
	}
	if b := &vm.Library.Replace; done && job != 0 && len(left) > 0 {
		b.URL = routes.JobReplaceLeaving(job, keep, files, len(unknown) > 0)
		b.Confirm = copy.MovedReplaceLeaving(b.Confirm, countFiles(files), copy.And(on...), copy.And(unknown...), files == 1)
	}
}

// countFiles is "" for none.
func countFiles(files int64) string {
	if files == 0 {
		return ""
	}
	return format.CountOf(files, "file", "files")
}

func partsOf(t app.NewTape) string {
	var ids []string
	for _, part := range t.Parts {
		if part.Tape != "" {
			ids = append(ids, part.Tape)
		}
	}
	return copy.And(ids...)
}

// newState says what happens before the check is over.
func newState(m app.Move, name string) StateVM {
	plan := ui.Link{Label: copy.MovedToPlan, Href: routes.MigrationPlan()}
	switch {
	case m.Job != nil && !m.Begun():
		return StateVM{Pill: copy.MovedEndedEarly, Tone: ui.Bad, Text: copy.MovedEnded, Link: plan, Kind: ui.BoxBad}
	case m.Job == nil && !m.Chosen:
		return StateVM{Pill: copy.MovedNotStarted, Text: copy.MovedNotInPlan(name), Link: plan}
	case m.Job == nil:
		return StateVM{Pill: copy.MovedNotStarted, Text: copy.MoveCheckedFirst, Link: plan}
	}
	j := *m.Job
	vm := StateVM{Safe: copy.MovedSafe, Link: ui.Link{Label: copy.MovedJobs, Href: routes.Jobs()}}
	vm.Pill, vm.Tone = stateOf(m)
	vm.Text = jobs.CurrentStep(j).Detail
	switch j.State {
	case job.Waiting:
		vm.Kind = ui.BoxWarn
		if vm.Text == "" && j.Wait != nil {
			switch {
			case j.Wait.Tape != "":
				vm.Text = copy.JobInsertTape(j.Wait.Tape)
			case j.Wait.Reason == job.ReasonBlankTape:
				vm.Text = copy.JobInsertBlank(format.Generation(j.Wait.Generation))
			}
		}
	case job.Stopped:
		vm.Kind = ui.BoxBad
	}
	return vm
}

// newSteps are the four things that make a new tape safe. Reading back and comparing are
// one step of the job.
func newSteps(p app.MoveProgress, old string, oldIDs []string, tapes, name, added, to string) []StepVM {
	m := p.Move
	size, from := format.Bytes(m.Bytes()), format.CountOf(len(m.Old), "tape", "tapes")
	steps := []StepVM{
		{StepProps: ui.StepProps{Title: copy.MovedCopy(size, from)}, Text: copy.MovedOrder(oldIDs)},
		{StepProps: ui.StepProps{Title: copy.MovedReading}, Text: copy.MovedWhyRead},
		{StepProps: ui.StepProps{Title: copy.MovedComparing}, Text: copy.MovedWhyCompare},
		{StepProps: ui.StepProps{Title: copy.MovedWriting}, Text: copy.MovedWhyWrite},
	}
	for i := range steps {
		steps[i].State = ui.StepTodo
	}
	if !m.Begun() {
		return steps
	}
	if m.Checked() {
		items := ""
		if p.Items > 0 {
			items = format.CountOf(p.Items, "item", "items")
		}
		steps[0].Title, steps[1].Title, steps[2].Title, steps[3].Title = copy.MovedCopied(size, from), copy.MovedReadBack, copy.MovedCompared, copy.MovedWrote
		steps[1].Text, steps[3].Text, steps[3].Kept = copy.MovedEveryByte(tapes, to), copy.MovedWroteWhat(old, name), name
		steps[2].Text = copy.MovedMatches(format.CountOf(p.Files, "file", "files"), items)
	}
	if m.Job == nil { // replaced long ago, and the job is not in the history any more
		for i := range steps {
			steps[i].done()
		}
		return steps
	}
	names := [...]string{job.StepWrite, job.StepVerify, job.StepVerify, job.StepFinalize}
	current := jobs.CurrentStep(*m.Job).Name
	for i := range steps {
		at := slices.IndexFunc(m.Job.Steps, func(s job.Step) bool { return s.Name == names[i] })
		if at < 0 {
			continue
		}
		s := m.Job.Steps[at]
		switch {
		case s.State == job.StepDone:
			steps[i].done()
			if s.StartedAt != nil && s.FinishedAt != nil && i < 2 {
				steps[i].Text += " · " + format.Duration(s.FinishedAt.Sub(*s.StartedAt))
			}
		case i == 2: // it goes on while the tape is read
		case s.State == job.StepRunning || i == 0 && current == job.StepRead:
			steps[i].State = ui.StepCurrent
			if pr := m.Job.Progress; pr != nil && pr.Total.Bytes > 0 {
				steps[i].Bar, steps[i].Pct = true, format.Percent(pr.Done.Bytes, pr.Total.Bytes)
				steps[i].Aside = format.BytesOf(pr.Done.Bytes, pr.Total.Bytes)
			}
		}
	}
	return steps
}

func (s *StepVM) done() { s.State, s.Bar, s.Pct, s.Fill = ui.StepDone, true, 100, ui.FillGreen }

func newLibrary(p app.MoveProgress, name, tapes string, newIDs []string, target string, keep bool) LibraryVM {
	vm := LibraryVM{
		Title: copy.MovedReplace, Done: p.ReplacedAt != nil, Text: copy.MovedPoints(name, tapes), After: copy.MovedAfter,
		FateTitle: copy.MovedOldTapes(format.CountOf(len(p.OldTapes), "old tape", "old tapes")),
	}
	if len(newIDs) > 0 {
		vm.Label = ui.Link{Label: copy.MovedPrintLabel, Href: routes.TapeStickers(newIDs...)}
	}
	if vm.Done {
		vm.Title = copy.MovedInLibrary
	}
	hard := map[string]int{}
	for _, u := range p.FromNAS {
		hard[u.Tape] = u.Files
	}
	retired := false
	for _, t := range p.OldTapes {
		vm.Rows = append(vm.Rows, OldRowVM{Number: t.ID, Name: t.Name + " · " + format.Generation(t.Generation), To: "→ " + newTapeOf(p.New, t.ID)})
		one := FateVM{Number: t.ID}
		switch {
		case t.KeepAs > 0 && !keep && !vm.Done:
			one.Text, retired = copy.MovedNotKept(volume(t.Volume)), true
		case t.KeepAs > 0:
			one.Text = copy.MovedBecomes(strconv.Itoa(t.KeepAs), volume(t.Volume), vm.Done)
		case t.Copy != "":
			one.Text, retired = copy.MovedHasCopy(volume(t.Volume), t.Copy, vm.Done), true
		default:
			one.Text, retired = copy.MovedEnough(name, vm.Done), true
		}
		if hard[t.ID] > 0 {
			one.Text += copy.MovedAndHard(format.CountOf(hard[t.ID], "file", "files"))
		}
		vm.Fate = append(vm.Fate, one)
	}
	if !retired {
		vm.After = ""
	}
	if vm.Done {
		return vm
	}
	vm.FateNote, vm.ChangeURL = copy.MovedKeeping(keep), routes.MigrationVerifyKeeping(p.Collection, !keep)
	if p.Job != nil {
		missing := 0
		for _, u := range p.Missing {
			missing += u.Files
		}
		vm.Replace = ui.Action{
			Label: copy.MovedReplaceNow, URL: routes.JobReplaceKeeping(p.Job.ID, keep), Target: "#" + target, Kind: ui.BtnPrimary, Size: ui.Size40,
		}
		if missing > 0 { // the server wants to know that somebody has seen it
			vm.Replace.Name, vm.Replace.Value = "missing", strconv.Itoa(missing)
			vm.Replace.Confirm = copy.MovedReplaceLacking(format.CountOf(missing, "file", "files"), missing == 1)
		}
	}
	return vm
}

// newTapeOf returns the new tape that has the files of an old one.
func newTapeOf(all []app.NewTape, id string) string {
	for _, t := range all {
		if slices.ContainsFunc(t.Parts, func(p app.TapePart) bool { return p.Tape == id }) {
			return t.ID
		}
	}
	return ""
}

func newMarks(p app.MoveProgress, name, tapes, newName, target string, now time.Time) MarksVM {
	vm := MarksVM{Title: copy.MovedMark, Why: copy.MovedMarkWhy(name), Note: copy.MovedMarkNote, StickerOnly: p.Marker == 0}
	if vm.StickerOnly {
		vm.Note = copy.MovedStickerOnly
	}
	// The texts are those of a tape that is kept, if there is one: it has the most to say.
	order := slices.Clone(p.OldTapes)
	slices.SortStableFunc(order, func(a, b app.OldTape) int { return cmp.Compare(b.KeepAs, a.KeepAs) })
	var retired, numbers []string
	for _, t := range order {
		numbers = append(numbers, t.ID)
		if t.KeepAs == 0 {
			retired = append(retired, t.ID)
		}
	}
	if len(order) > 0 {
		t := order[0]
		what := newTapeOf(p.New, t.ID)
		vm.Chip, vm.ChipStrong, vm.Txt = t.Name+" · ", copy.MovedReplacedBy(what), copy.MovedTxt(what, "")
		if t.KeepAs > 0 {
			n := strconv.Itoa(t.KeepAs)
			vm.ChipStrong, vm.Txt = copy.MovedCopyOf(n, what), copy.MovedTxt(what, copy.MovedCopyOf(n, volume(t.Volume)))
			vm.Sticker, vm.StickerKept = copy.MovedStickerCopy(n, newName, tapes)+" ", newName
		}
	}
	if len(retired) > 0 {
		vm.Sticker += copy.MovedStickerRetired(copy.And(retired...), len(retired) == 1)
	}
	if p.ReplacedAt != nil { // before, the old tapes are what they were, and their stickers say nothing yet
		vm.Print = ui.Link{Label: copy.MovedPrint(format.CountOf(len(order), "sticker", "stickers")), Href: routes.TapeStickers(numbers...)}
	}

	// The one in the drive comes first.
	slices.SortStableFunc(order, func(a, b app.OldTape) int {
		in := func(t app.OldTape) int {
			if t.Drive != "" {
				return 0
			}
			return 1
		}
		return in(a) - in(b)
	})
	for _, t := range order {
		vm.Rows = append(vm.Rows, newMark(p, t, target, now))
	}
	return vm
}

func newMark(p app.MoveProgress, t app.OldTape, target string, now time.Time) MarkVM {
	vm := MarkVM{Number: t.ID, Name: t.Name + " · "}
	marker := format.Generation(p.Marker)
	in := format.Generation(cmp.Or(t.In, p.Marker))
	switch {
	case t.MarkedAt != nil:
		vm.Name += format.DateTime(*t.MarkedAt, now)
		vm.State, vm.Tone = copy.MovedMarkDone, ui.Ok
		if t.ChipOnly {
			vm.Name += " · " + copy.MovedChipOnly
		} else if t.FileOnly {
			vm.Name += " · " + copy.MovedFileOnly
		}
	case t.Writing:
		vm.Name += copy.MovedBeingMarked(in)
		vm.State, vm.Tone, vm.Next = copy.MovedMarkWriting, ui.Info, true
	case p.Marker == 0, t.NoNote:
		vm.Name += copy.MovedNeedsMark
	case t.OnlyReads && !t.Later:
		vm.insert(p, t, copy.MovedOnlyReads(marker), target)
	case t.Rests && t.Interrupted:
		vm.Name += copy.MovedInterrupted(in)
		vm.State, vm.Tone = copy.MovedMarkWaiting, ui.Warn
	case t.Rests:
		vm.Name += copy.MovedMarkedLater
		vm.State, vm.Tone = copy.MovedMarkWaiting, ui.Muted
	case t.Drive != "" && !t.OnlyReads:
		vm.Name += copy.MovedInDrive(in, p.ReplacedAt != nil)
		vm.State, vm.Tone, vm.Next = copy.MovedMarkNext, ui.Info, true
	case t.Later:
		vm.Name += copy.MovedMarkedLater
		vm.State, vm.Tone = copy.MovedMarkWaiting, ui.Muted
	default:
		vm.insert(p, t, copy.MovedInsert(marker), target)
	}
	return vm
}

// insert is for a tape that somebody has to insert for its note.
func (vm *MarkVM) insert(p app.MoveProgress, t app.OldTape, what, target string) {
	vm.Name += what
	vm.State, vm.Tone = copy.MovedMarkWaiting, ui.Warn
	if p.ReplacedAt != nil { // before, nothing is to be marked yet
		vm.Later = &ui.Action{
			Label: copy.MovedMarkLater, Of: t.ID, URL: routes.TapeRetire(t.ID), Name: "disposition", Value: string(library.Later),
			Target: "#" + target, Size: ui.Size32,
		}
	}
}

func newRest(p app.MoveProgress, d data, to string) RestVM {
	at := 0
	var done, total int64
	vm := RestVM{}
	next := true
	for i, m := range p.All {
		row := RestRowVM{Name: d.name(m.Collection), URL: routes.MigrationVerify(m.Collection), Current: m.Collection == p.Collection}
		if row.Current {
			at = i + 1
		}
		total += m.Bytes()
		switch {
		case m.Begun():
			row.State, row.Tone = stateOf(m)
			if m.Checked() {
				done += m.Bytes()
			} else {
				next = false
			}
		case next:
			next = false
			row.State = copy.MovedNext(m.Old[0].ID, to)
		default:
			row.State = format.About(m.Copy)
		}
		vm.Rows = append(vm.Rows, row)
	}
	if at == 0 {
		return RestVM{}
	}
	vm.Title = copy.MovedOf(strconv.Itoa(at), format.Count(len(p.All)))
	vm.Pct, vm.SoFar = format.Percent(done, total), copy.MovedSoFar(format.BytesOf(done, total))
	return vm
}

// piece is a part of a text, and Kept one that must not break, such as "PS5 Vol. 1–3", which a
// browser would break after the dash.
type piece struct {
	Text string
	Kept bool
}

// keptApart cuts the first kept out of text.
func keptApart(text, kept string) []piece {
	before, after, found := strings.Cut(text, kept)
	if kept == "" || !found {
		return []piece{{Text: text}}
	}
	return slices.DeleteFunc([]piece{{Text: before}, {kept, true}, {Text: after}}, func(p piece) bool { return p.Text == "" })
}
