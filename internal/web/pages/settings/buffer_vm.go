package settings

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/askbuffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// BufferPageVM has the fragments of the page.
type BufferPageVM struct {
	Shell                 layout.ShellVM
	Steps, Folder, Others templ.Component
}

// BufferStepsVM is what happens, and what to do about it.
type BufferStepsVM struct {
	Better  []askbuffer.BetterVM
	Happens []HappensVM
	Waits   []string // what was done, and needs a job to show whether it helps
	Fine    bool     // there is nothing to say
	Steps   []BufferStepVM
	Version string
	SaveURL string
	Saved   string
}

// HappensVM is one folder that makes the tape stop, or would.
type HappensVM struct {
	Title   string
	Story   askbuffer.StoryVM
	Tape    string // of the table
	Without string // the headings of its columns
	With    string
	Rows    []CompareVM
	TakesIf bool
	// Short leaves out what the entry before it has explained.
	Short  bool
	Said   string // that the user wants no question
	Answer []ui.Action
}

// CompareVM is a line of the table without and with a buffer.
type CompareVM struct{ What, Without, With string }

// BufferStepVM is one thing to do. Only what is set is shown.
type BufferStepVM struct {
	Number, Title string
	Text          string
	Needs         []string
	Code          string
	Button        *SettingVM
	After         string
}

// SettingVM is a button that gives a setting a value.
type SettingVM struct{ ID, Label, Name, Value string }

// needsWork says whether there is something to do for a source that is worth it.
func needsWork(s buffer.Source) bool { return len(s.Remedies) > 0 && s.Proposal.Worth }

// shown are the sources that the page is about. Those about which the user wants to hear nothing
// are there only if there are no others, because whoever opens the page then wants to see them.
// What has happened comes before what is only expected.
func shown(all []buffer.Source) []buffer.Source {
	var asked, refused []buffer.Source
	for _, s := range all {
		switch {
		case !needsWork(s):
		case s.Ask:
			asked = append(asked, s)
		default:
			refused = append(refused, s)
		}
	}
	if len(asked) == 0 {
		asked = refused
	}
	slices.SortStableFunc(asked, func(a, b buffer.Source) int { return cmp.Compare(expected(a), expected(b)) })
	return asked
}

func expected(s buffer.Source) int {
	if s.State == buffer.Expected {
		return 1
	}
	return 0
}

func newBufferSteps(b app.Buffer, s config.Settings, now time.Time, e entry) BufferStepsVM {
	vm := BufferStepsVM{Version: strconv.FormatInt(s.Version, 10), SaveURL: routes.SettingsChange(), Saved: e.saved}
	todo := shown(b.Sources)
	for i, source := range todo {
		h := newHappens(source, b, now)
		h.Short = i > 0
		vm.Happens = append(vm.Happens, h)
	}
	for _, source := range b.Sources {
		if source.State == buffer.Stops && len(source.Remedies) == 0 {
			vm.Waits = append(vm.Waits, copy.BufferWaitsFor(source.Path))
		}
		if source.Improved(now) {
			vm.Better = append(vm.Better, askbuffer.NewBetter(source))
		}
	}
	vm.Fine = len(vm.Happens)+len(vm.Waits)+len(vm.Better) == 0
	vm.Steps = newSteps(todo, b, s)
	return vm
}

func newHappens(s buffer.Source, b app.Buffer, now time.Time) HappensVM {
	p := s.Proposal
	vm := HappensVM{
		Title: copy.BufferNowTitle, Story: askbuffer.NewStory(s, b.Folder.Path, b.StageBelow),
		Tape: copy.BufferTableOf(format.Generation(p.Tape.Generation)), Without: copy.BufferTableNow, With: copy.BufferTableWith, Said: said(s, now),
	}
	if s.Last == nil {
		vm.Title, vm.Without = copy.BufferAheadTitle, copy.BufferTableWould
	}
	// The intro of the page says what a buffer is. Only that the buffer is too slow is news here.
	if vm.Story.With == copy.BufferWith {
		vm.Story.With = ""
	}
	if p.Size == 0 {
		vm.With = copy.BufferTableFaster
	}
	vm.Rows = []CompareVM{{copy.BufferTableStops, askbuffer.Times(p.Without.Stops), askbuffer.Times(p.With.Stops)}}
	if p.Without.Time > 0 && p.With.Time > 0 {
		vm.Rows = append(vm.Rows, CompareVM{copy.BufferTableTakes, bare(p.Without.Time), bare(p.With.Time)})
		vm.TakesIf = p.Size > 0
	}
	if vm.Said != "" {
		vm.Answer = []ui.Action{askAgain(s.Path, bufferStepsID)}
	} else {
		vm.Answer = askbuffer.Answers(s.Path, bufferStepsID)
	}
	return vm
}

// bare is format.About for a column whose heading says that it is about.
func bare(d time.Duration) string { return strings.TrimPrefix(format.About(d), "about ") }

func askAgain(source, fragment string) ui.Action {
	return ui.Action{Label: copy.BufferAgain, Of: source, URL: routes.BufferAnswer(source, ""), Target: "#" + fragment, Size: ui.Size40}
}

// said is what the user wants to hear about a source, or "".
func said(s buffer.Source, now time.Time) string {
	until := s.Given.At.Add(buffer.NotNowFor)
	switch {
	case s.Given.Answer == buffer.Never:
		return copy.BufferSaidNever
	case s.Given.Answer == buffer.NotNow && now.Before(until):
		return copy.BufferSaidNotNow(format.Date(until, now))
	}
	return ""
}

// newSteps puts together what the remedies of all sources ask for. Each step is there once, and
// the disk has to be good enough for all of them.
func newSteps(todo []buffer.Source, b app.Buffer, s config.Settings) (steps []BufferStepVM) {
	if len(todo) == 0 {
		return nil
	}
	var room, size, least int64
	var paths, always []string
	needs := map[buffer.Remedy]bool{}
	for _, source := range todo {
		p := source.Proposal
		room, size, least = max(room, p.Room), max(size, p.Size), max(least, p.DiskSpeed)
		if source.Path != b.Folder.Path {
			paths = append(paths, source.Path)
		}
		for _, r := range source.Remedies {
			needs[r] = true
			if r == buffer.StageSource {
				always = append(always, source.Path)
			}
		}
	}
	dir, restart := b.Folder.Path, false
	add := func(step BufferStepVM) { steps = append(steps, step) }

	if needs[buffer.MountFolder] || needs[buffer.OtherDisk] {
		disk := BufferStepVM{Title: copy.BufferDisk, Text: copy.BufferDiskHow}
		if room > 0 {
			disk.Needs = append(disk.Needs, copy.BufferDiskRoom(format.Bytes(room)))
		}
		disk.Needs = append(disk.Needs, copy.BufferDiskSpeed(format.Rate(least)))
		if needs[buffer.OtherDisk] {
			disk.Needs = append(disk.Needs, copy.BufferDiskOther)
		}
		if len(paths) > 0 {
			disk.Needs = append(disk.Needs, copy.BufferDiskNot(paths))
		}
		disk.Needs = append(disk.Needs, copy.BufferDiskNotNet)
		add(disk)
		add(BufferStepVM{Title: copy.BufferFolder, Text: copy.BufferFolderHow, Code: copy.BufferFolderMake})
		line := BufferStepVM{Title: copy.BufferLine, Text: copy.BufferLineHow(dir), Code: copy.BufferMount(dir)}
		if needs[buffer.OtherDisk] {
			line.Title, line.Text = copy.BufferLineChange, copy.BufferLineChangeHow(dir)
		}
		add(line)
		restart = true
	}
	if needs[buffer.RepairFolder] {
		if b.Folder.State == storage.ReadOnly {
			add(BufferStepVM{Title: copy.BufferWrite, Text: copy.BufferWriteHow, Code: copy.BufferMount(dir)})
		} else {
			add(BufferStepVM{Title: copy.BufferAnswers, Text: copy.BufferAnswersHow})
		}
		restart = true
	}
	if needs[buffer.MakeRoom] {
		add(BufferStepVM{Title: copy.BufferRoom, Text: copy.BufferRoomHow(dir, format.Bytes(b.Folder.FreeBytes), format.Bytes(room))})
	}

	// A setting from compose.yml has a line for it in place of the button.
	set := func(step BufferStepVM, id, label, name, value string, from config.Source, variable, line string) {
		if from == config.FromEnv {
			step.Text = strings.TrimSpace(step.Text + " " + copy.BufferLocked)
			step.Code, restart = copy.BufferVariable(variable, line), true
		} else {
			step.Button, step.After = &SettingVM{ID: id, Label: label, Name: name, Value: value}, copy.BufferTakesOver
		}
		add(step)
	}
	if needs[buffer.RaiseSize] {
		// A whole number of GB, as in the setting.
		value, from := strconv.FormatInt(size/1e9, 10), s.Writing.StagingGB
		set(BufferStepVM{Title: copy.BufferSize(format.Bytes(size)), Text: copy.BufferSizeHow(format.Bytes(b.Size))},
			"settings-buffer-size", copy.BufferSizeDo(format.Bytes(size)), fieldStagingGB, value, from.Source, from.EnvVar, value)
	}
	if needs[buffer.StageBelow] {
		value, from := strconv.Itoa(config.StageBelowSlowest), s.Writing.StageBelowMBps
		set(BufferStepVM{Title: copy.BufferBelow, Text: copy.BufferBelowHow},
			"settings-buffer-below", copy.BufferBelowDo, fieldStageBelow, value, from.Source, from.EnvVar, value)
	}
	if from := s.Writing.StageAlways; len(always) > 0 && from.Source == config.FromEnv {
		all := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(from.Value), always...))))
		set(BufferStepVM{Title: copy.BufferAlwaysAll(always), Text: copy.BufferAlwaysHow}, "", "", "", "", from.Source, from.EnvVar, strings.Join(all, ","))
	} else {
		for i, path := range always {
			set(BufferStepVM{Title: copy.BufferAlwaysAll([]string{path}), Text: copy.BufferAlwaysHow},
				"settings-buffer-always-"+strconv.Itoa(i), copy.BufferAlwaysDo(path), fieldStageSource, path, from.Source, "", "")
		}
	}

	if restart {
		add(BufferStepVM{Title: copy.BufferRestart, Text: copy.BufferRestartHow, Code: copy.BufferRestartDo})
	}
	add(BufferStepVM{Title: copy.BufferBack, Text: copy.BufferBackHow})
	for i := range steps {
		steps[i].Number = strconv.Itoa(i + 1)
		if restart && steps[i].Button != nil {
			steps[i].After = "" // the new start makes the job take it over
		}
	}
	return steps
}

// BufferFolderVM is the state of the folder.
type BufferFolderVM struct {
	Rows    []FolderRowVM
	Verdict string
	Tone    ui.Tone
	Status  string // for screen readers
	Check   ui.Action
}

// FolderRowVM is one fact. Tone is ui.Ok for what is right, ui.Warn for what is not, or "".
type FolderRowVM struct {
	Label, Value string
	Code         bool
	Tone         ui.Tone
}

func newBufferFolder(b app.Buffer) BufferFolderVM {
	f := b.Folder
	vm := BufferFolderVM{
		Rows:  []FolderRowVM{{Label: copy.BufferBoxPath, Value: f.Path, Code: true}},
		Check: ui.Action{Label: copy.BufferBoxCheck, URL: routes.BufferCheck(), Target: "#" + bufferFolderID, Size: ui.Size40},
	}
	add := func(label, value string, tone ui.Tone) {
		vm.Rows = append(vm.Rows, FolderRowVM{Label: label, Value: value, Tone: tone})
	}
	var room int64
	for _, s := range b.Sources {
		if s.Proposal != nil {
			room = max(room, s.Proposal.Room)
		}
	}
	if room == 0 {
		room = b.Room()
	}
	size := func() { add(copy.BufferBoxSize, format.Bytes(b.Size), "") }
	vm.Tone, vm.Verdict = ui.Warn, copy.BufferNotReady
	switch {
	case f.State == storage.Missing:
		add(copy.BufferBoxMounted, copy.BufferBoxMissing, "")
		size()
		vm.Tone, vm.Verdict = "", ""
		if len(shown(b.Sources)) == 0 {
			vm.Verdict = copy.BufferIsNothing
		}
		return vm
	case f.State == storage.ReadOnly:
		add(copy.BufferBoxMounted, copy.BufferBoxReadOnly, ui.Warn)
		size()
		return vm
	case f.State != storage.Available:
		add(copy.BufferBoxMounted, copy.BufferBoxLost, ui.Warn)
		size()
		return vm
	case f.InContainer:
		add(copy.BufferBoxMounted, copy.BufferBoxInside, ui.Warn)
		size()
		return vm
	}
	add(copy.BufferBoxMounted, copy.BufferBoxOwn(f.Filesystem), ui.Ok)

	tone := ui.Ok
	if f.FreeBytes < room {
		tone, vm.Verdict = ui.Warn, copy.BufferSmallDisk
	}
	add(copy.BufferBoxFree, copy.BufferBoxRoom(format.Bytes(f.FreeBytes), format.Bytes(room)), tone)

	// Reading alone is at least as fast as reading and writing together.
	tooSlow := b.Speed.Read > 0 && b.Speed.Read < b.Least
	slow, same := tooSlow && b.Speed.Read+b.Speed.Write < b.Least, false
	for _, s := range shown(b.Sources) {
		if slices.Contains(s.Remedies, buffer.OtherDisk) {
			slow, same = slow || s.Reason == buffer.SlowDisk, same || s.Reason != buffer.SlowDisk
		}
	}
	text, speedTone := bufferSpeed(b.Speed, b.Least, slow || tooSlow)
	add(copy.BufferBoxSpeed, text, speedTone)
	size()
	switch b.Speed.State {
	case storage.Waiting, storage.Measuring:
		vm.Check.Label, vm.Check.Busy = copy.BufferBoxBusy, true
	}
	switch {
	case slow:
		vm.Verdict = copy.BufferSlowDisk
	case same:
		vm.Verdict = copy.BufferSharesDisk
	case tone == ui.Warn:
	case tooSlow:
		vm.Verdict = copy.BufferInTurns
	case f.Kind != storage.Local:
		vm.Verdict = copy.BufferIsShared
	case b.Speed.State == storage.Measured:
		vm.Tone, vm.Verdict = ui.Ok, copy.BufferReady
		vm.Status = vm.Verdict
	default: // its speed is not known, so nobody can say
		vm.Tone, vm.Verdict = "", ""
	}
	vm.Status = cmp.Or(vm.Verdict, text)
	return vm
}

// bufferSpeed is the result of the last test, or how far the next one is.
func bufferSpeed(s storage.DiskSpeed, least int64, slow bool) (string, ui.Tone) {
	switch s.State {
	case storage.Waiting:
		return copy.BufferBoxWaiting, ""
	case storage.Measuring:
		return copy.BufferBoxMeasuring, ""
	case storage.TooLittleRoom:
		return copy.BufferBoxNoRoom, ui.Warn
	case storage.Failed:
		return copy.BufferBoxFailed, ui.Warn
	case storage.Measured:
	default:
		return copy.BufferBoxUnknown, ""
	}
	text, tone := copy.BufferBoxBoth(format.Rate(s.Read), format.Rate(s.Write)), ui.Ok
	if least > 0 {
		text = copy.BufferBoxNeeded(text, format.Rate(least))
	}
	if slow {
		tone = ui.Warn
	}
	return text, tone
}

// OtherVM is a folder in the list of all of them. Its state is plain text: the boxes above say what
// is wrong.
type OtherVM struct {
	Path, State string
	Said        string
	Again       ui.Action
}

func newBufferOthers(all []buffer.Source, now time.Time) (list []OtherVM) {
	for _, s := range all {
		vm := OtherVM{Path: s.Path, State: copy.BufferUnknown, Said: said(s, now)}
		switch s.State {
		case buffer.Steady:
			vm.State = copy.BufferIsSteady
		case buffer.Buffered:
			vm.State = copy.BufferIsUsed
		case buffer.Stops:
			vm.State = copy.BufferIsStop
			if !s.Proposal.Worth {
				vm.State = copy.BufferNoUse
			}
		case buffer.Expected:
			vm.State = copy.BufferIsWould
		}
		if vm.Said != "" {
			vm.Again = askAgain(s.Path, bufferOthersID)
		}
		list = append(list, vm)
	}
	return list
}
