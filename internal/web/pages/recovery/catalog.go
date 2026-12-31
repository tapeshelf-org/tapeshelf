package recovery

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
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// CatalogApp is what the page "Rebuild your catalog from tapes" needs.
type CatalogApp interface {
	CatalogRecovery(ctx context.Context) (app.CatalogRecovery, error)
	Places(ctx context.Context) ([]library.Place, error)
	StartCatalogRebuild(ctx context.Context) (*job.Job, error)
	SkipRecoveryTape(ctx context.Context, number string) (app.CatalogRecovery, error)
	StartFresh(ctx context.Context, confirm string) (app.CatalogRecovery, error)
}

// The names of the fields in the forms.
const (
	fieldTape = "tape"
)

const (
	stepsID  = "recovery-steps"
	tapesID  = "recovery-tapes"
	driveID  = "recovery-drive"
	finishID = "recovery-finish"
	addID    = "recovery-add"
)

// CatalogHandler shows how far the catalog is that comes back from the tapes.
type CatalogHandler struct {
	render render.Renderer
	live   *sse.Live
	app    CatalogApp
	now    func() time.Time
}

// NewCatalog registers the fragments of the page. now is time.Now, except in tests.
func NewCatalog(rd render.Renderer, live *sse.Live, a CatalogApp, now func() time.Time) *CatalogHandler {
	h := &CatalogHandler{render: rd, live: live, app: a, now: now}
	add := func(id string, show func(progress, time.Time) templ.Component, also ...events.Event) {
		live.Add(id, access.Read, func(ctx context.Context) (templ.Component, error) {
			p, err := h.load(ctx)
			if err != nil {
				return nil, err
			}
			return show(p, h.now()), nil
		}, append(also, events.DriveUpdated{}, events.JobUpdated{}, events.TapeUpdated{}, events.SetupUpdated{})...)
	}
	add(stepsID, func(p progress, now time.Time) templ.Component { return Steps(newSteps(p, now)) }, events.ScanProgress{}, events.ScanDone{}, events.CollectionUpdated{})
	add(tapesID, func(p progress, now time.Time) templ.Component { return Tapes(newTapes(p, now)) })
	add(driveID, func(p progress, now time.Time) templ.Component { return Drive(newDrive(p, now)) })
	add(finishID, func(p progress, _ time.Time) templ.Component { return Finish(newFinish(p)) }, events.ScanDone{})
	add(addID, func(p progress, now time.Time) templ.Component { return Add(newAdd(p, now)) })
	return h
}

func (h *CatalogHandler) load(ctx context.Context) (p progress, err error) {
	if p.CatalogRecovery, err = h.app.CatalogRecovery(ctx); err != nil {
		return p, err
	}
	p.places, err = h.app.Places(ctx)
	return p, err
}

func (h *CatalogHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	p, err := h.load(r.Context())
	if err != nil {
		live.Fail(w, layout.Settings, err)
		return
	}
	vm := CatalogVM{Example: p.Example, Knocks: live.Fragment(elsewhere.KnocksID)}
	if p.Possible {
		vm.Steps, vm.Tapes, vm.Drive, vm.Finish = live.Fragment(stepsID), live.Fragment(tapesID), live.Fragment(driveID), live.Fragment(finishID)
	}
	if p.Adds {
		vm.Add = live.Fragment(addID)
	}
	vm.Shell = live.Recovery(copy.Recovery)
	h.render.OK(w, r, Catalog(vm))
}

// ReadTape reads the tape in the drive. The button is in one of two fragments, and Answer finds out in which.
func (h *CatalogHandler) ReadTape(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.StartCatalogRebuild(r.Context())
	h.live.Answer(w, r, stepsID, err)
}

// SkipTape goes on without a tape.
func (h *CatalogHandler) SkipTape(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.SkipRecoveryTape(r.Context(), r.FormValue(fieldTape))
	h.live.Answer(w, r, stepsID, err)
}

// StartFresh gives up and leads to the setup.
func (h *CatalogHandler) StartFresh(w http.ResponseWriter, r *http.Request) {
	if _, err := h.app.StartFresh(r.Context(), r.FormValue(ui.ConfirmField)); err != nil {
		h.live.Answer(w, r, finishID, err)
		return
	}
	w.Header().Set("HX-Redirect", routes.Setup())
}

// CatalogVM has the fragments of a recovery, or none of them if there is a catalog. Add is there after the setup.
type CatalogVM struct {
	Shell                       layout.SetupVM
	Example                     bool
	Steps, Tapes, Drive, Finish templ.Component
	Add                         templ.Component
	Knocks                      templ.Component // the computers with a drive that want to connect
}

// StepsVM is what happens one after the other. The buttons belong to the current step.
type StepsVM struct {
	ID    string
	Steps []StepVM
}

type StepVM struct {
	ui.StepProps
	Texts    []string
	Links    []ui.Link
	Actions  []ui.Action
	Settings []SettingVM
	After    string // below the Settings
}

// SettingVM is something that no tape has.
type SettingVM struct {
	Title, Text, Pill string
	Tone              ui.Tone
	Link              ui.Link // without an address if there is nothing to set
}

// TapesVM lists what the newest catalog knows.
type TapesVM struct {
	ID, Sub string
	Rows    []TapeVM
	Since   string // what to do with a tape that is not in the list
}

type TapeVM struct {
	Number, Volume, Written string
	Pill                    string
	Tone                    ui.Tone
	Current                 bool // the page asks for it
}

// DriveVM is the tape in the drive.
type DriveVM struct {
	ID, Pill, Name string
	Tone           ui.Tone
	Facts          []FactVM
	Text           string
	Note           string // where the facts come from
	Link           ui.Link
}

// AddVM adds the tape in the drive to a catalog in use.
type AddVM struct {
	Drive   DriveVM
	Notes   []string // about the job, or about what keeps the tape from being read
	Links   []ui.Link
	Actions []ui.Action
}

type FactVM struct {
	Label, Text string
	Mono        bool
}

// FinishVM is the end of the page. Left says how many steps are missing, or is empty.
type FinishVM struct {
	ID, Left string
	Fresh    ui.TypedWordProps // to begin with an empty catalog
	// Nothing means that nothing was read and no tape is there, so there is nothing to give up.
	Nothing bool
	Finish  ui.Action
}

// progress is how far the recovery is.
type progress struct {
	app.CatalogRecovery
	places []library.Place
}

// place returns where a tape was seen, and whether the drive is there. A place that nobody
// knows counts as here.
func (p progress) place(id string) (name string, here bool) {
	for _, one := range p.places {
		if one.ID == id {
			return one.Name, one.HasDrive
		}
	}
	return id, true
}

// with returns the tapes in a state. The one that was written last comes first.
func (p progress) with(state app.RecoveredState) []app.RecoveredTape {
	var all []app.RecoveredTape
	for _, t := range p.Tapes {
		if t.State == state {
			all = append(all, t)
		}
	}
	slices.SortStableFunc(all, func(a, b app.RecoveredTape) int { return at(b).Compare(at(a)) })
	return all
}

func at(t app.RecoveredTape) time.Time {
	if t.WrittenAt == nil {
		return t.FormattedAt
	}
	return *t.WrittenAt
}

// done returns how many of the four steps are over. The last one is for the user, who
// ends it with the button Finish, also while the third one goes on.
func (p progress) done() int {
	switch {
	case p.Read == nil && len(p.Tapes) == 0:
		return 0
	case len(p.with(app.RecoveredWanted)) > 0:
		return 1
	case p.Match != app.MatchDone:
		return 2
	}
	return 3
}

func named(t app.RecoveredTape) string { return t.ID + " · " + t.Name }

func numbers(tapes []app.RecoveredTape) string {
	all := make([]string, len(tapes))
	for i, t := range tapes {
		all[i] = t.ID
	}
	return strings.Join(all, ", ")
}

func newSteps(p progress, now time.Time) StepsVM {
	done := p.done()
	vm := StepsVM{ID: stepsID, Steps: []StepVM{newReadStep(p, now), newNewerStep(p, now), newMatchStep(p), newCheckStep(p, now)}}
	for i, title := range []string{copy.RecoveryStepRead, copy.RecoveryStepNewer, copy.RecoveryStepMatch, copy.RecoveryStepCheck} {
		s := &vm.Steps[i]
		s.Title, s.Number, s.State = title, strconv.Itoa(i+1), ui.StepTodo
		switch {
		case i < done:
			s.State = ui.StepDone
		case i == done:
			s.State = ui.StepCurrent
		}
		if i == 2 && i < done && len(p.NotFound) > 0 {
			s.State = ui.StepWarned
		}
		if i > done {
			s.Actions = nil
		}
		if i == done && p.Problem != "" {
			s.Texts = append(s.Texts, p.Problem)
			if p.Job == nil && p.Found != nil && p.Found.Kind == app.FoundRead { // any other tape has the button in its step
				s.Actions = append(s.Actions, read(copy.RecoveryReadButton, ""))
			}
		}
	}
	return vm
}

func read(label, tape string) ui.Action {
	return ui.Action{Label: label, URL: routes.RecoveryReadTape(), Target: "#" + stepsID, Kind: ui.BtnPrimary, Size: ui.Size44, Key: cmp.Or(tape, "any")}
}

// readable says whether the tape in the drive is worth a try.
func (p progress) readable() bool {
	return p.Found != nil && (p.Found.Kind == app.FoundUnread || p.Found.Kind == app.FoundDamaged)
}

// work says what the job does that reads a tape, or for what it waits.
func (p progress) work(s *StepVM) {
	text := copy.RecoveryReading
	if p.Job.State == job.Waiting || p.Job.State == job.Stopped {
		for _, one := range p.Job.Steps {
			text = cmp.Or(one.Detail, text)
		}
		s.Links = []ui.Link{{Label: copy.Jobs, Href: routes.Jobs()}}
	}
	s.Texts = append(s.Texts, text)
}

func newReadStep(p progress, now time.Time) StepVM {
	s := StepVM{}
	switch {
	case p.Read != nil:
		s.Texts = []string{copy.RecoveryReadFrom(p.Read.Tape+" · "+p.Read.Name, format.Date(p.Read.At, now), copy.RecoveryContents(
			format.CountOf(p.Read.Tapes, "tape", "tapes"), files(p.Read.Files), format.CountOf(p.Read.Collections, "collection", "collections"),
		), format.Duration(p.Read.Took))}
	case len(p.Tapes) > 0:
		s.Texts = []string{copy.RecoveryFromLists(format.CountOf(len(p.Tapes), "tape", "tapes"))}
	case p.Job != nil:
		p.work(&s)
	case p.readable():
		s.Texts, s.Actions = []string{copy.RecoveryReadReady}, []ui.Action{read(copy.RecoveryReadButton, "")}
	default:
		s.Texts = []string{copy.RecoveryReadAny}
	}
	return s
}

func newNewerStep(p progress, now time.Time) (s StepVM) {
	if p.Read == nil && len(p.Tapes) == 0 {
		s.Texts = []string{copy.RecoveryNewerTodo}
		return s
	}
	if len(p.with(app.RecoveredWanted)) == 0 {
		// A tape of which the catalog does not know can still come.
		defer func() {
			switch {
			case p.Job != nil:
				p.work(&s)
			case p.readable():
				s.Texts, s.Actions = append(s.Texts, copy.RecoveryUnknown(cmp.Or(p.Found.Tape, copy.RecoveryUnnamed))), []ui.Action{read(copy.RecoveryReadButton, "")}
			}
		}()
	}
	missing := append(p.with(app.RecoveredSkipped), p.with(app.RecoveredDamaged)...)
	if old := slices.DeleteFunc(slices.Clone(missing), func(t app.RecoveredTape) bool { return !t.OldList }); len(old) > 0 {
		missing = slices.DeleteFunc(missing, func(t app.RecoveredTape) bool { return t.OldList })
		defer func() { s.Texts = append(s.Texts, copy.RecoveryOldList(numbers(old), len(old) > 1)) }()
	}
	if p.Read == nil { // nothing is asked for then, because no tape knows about the others
		s.Texts = []string{copy.RecoveryNewerAll}
		if len(missing) > 0 {
			s.Texts = []string{copy.RecoveryUnlisted(numbers(missing), len(missing) > 1)}
		}
		return s
	}
	wanted := p.with(app.RecoveredWanted)
	if len(wanted) == 0 {
		s.Texts = []string{copy.RecoveryNewerAll}
		if len(missing) > 0 {
			s.Texts = []string{copy.RecoveryWentOn(numbers(missing), format.Date(p.Read.At, now), len(missing) > 1)}
		}
		return s
	}
	first := wanted[0]
	text := copy.RecoveryMayBeNewer(named(first), numbers(wanted[1:]))
	if name, here := p.place(first.Place); !here {
		text += " " + copy.RecoveryIsAway(name)
	}
	s.Texts = []string{text}
	if len(missing) > 0 {
		s.Texts = append(s.Texts, copy.RecoveryWentOn(numbers(missing), format.Date(p.Read.At, now), len(missing) > 1))
	}
	if p.Job != nil {
		p.work(&s)
		return s
	}
	insert := read(copy.RecoveryInsertedTape(first.ID), first.ID)
	if p.readable() && p.Found.Tape != first.ID {
		// The order does not matter, so the tape that is there is as good.
		s.Texts = append(s.Texts, copy.RecoveryAnother(cmp.Or(p.Found.Tape, copy.RecoveryUnnamed)))
		insert.Label = copy.RecoveryReadButton
	}
	s.Actions = []ui.Action{
		insert,
		{Label: copy.RecoverySkip(first.ID), URL: routes.RecoverySkipTape(), Name: fieldTape, Value: first.ID, Target: "#" + stepsID, Size: ui.Size44},
	}
	return s
}

// shownFolders is how many folders a text names.
const shownFolders = 5

func newMatchStep(p progress) StepVM {
	s := StepVM{Texts: []string{copy.RecoveryMatchNote}}
	compare := func(label string) []ui.Action {
		return []ui.Action{{Label: label, URL: routes.Scan(), Target: "#" + stepsID, Size: ui.Size44}}
	}
	switch p.Match {
	case app.MatchRunning:
		s.Texts = []string{copy.RecoveryMatching}
		if found := p.Scan.Found.Files; found > 0 {
			of := ""
			if p.Scan.Expected > found {
				of = format.Count(p.Scan.Expected)
			}
			s.Texts = append(s.Texts, copy.RecoveryCompared(files(found), of))
		}
	case app.MatchStopped:
		s.Texts, s.Actions = []string{copy.RecoveryStopped}, compare(copy.RecoveryCompare)
	case app.MatchDone:
		s.Texts = []string{copy.RecoveryMatched(files(p.Matched.Files), format.Bytes(p.Matched.Bytes)), copy.RecoveryNoWaiting}
		if w := p.Waiting; w.Files > 0 {
			s.Texts[1] = copy.RecoveryWaiting(files(w.Files), format.Bytes(w.Bytes))
		}
		if n := len(p.NotFound); n > 0 {
			names := slices.Clone(p.NotFound[:min(n, shownFolders)])
			if n > shownFolders {
				names = append(names, copy.RecoveryMoreFolders(format.Count(n-shownFolders)))
			}
			s.Texts = append(s.Texts, copy.RecoveryNotFound(copy.And(names...), n > 1))
			s.Links = append(s.Links, ui.Link{Label: copy.RecoverySeeProblems, Href: routes.Problems()})
			s.Actions = compare(copy.RecoveryCompareMore)
		}
		if len(p.NoFolder) > 0 {
			var names []string
			for _, c := range p.NoFolder {
				names = append(names, c.Name)
				s.Links = append(s.Links, ui.Link{Label: copy.RecoveryFoldersOf + " " + c.Name, Href: routes.CollectionSettings(c.ID)})
			}
			s.Texts = append(s.Texts, copy.RecoveryNoFolder(copy.And(names...)))
		}
	}
	return s
}

// newCheckStep lists what no tape has, as soon as the user can set it: before that, another
// tape can still bring another catalog.
func newCheckStep(p progress, now time.Time) StepVM {
	s := StepVM{Texts: []string{copy.RecoveryCheckNote, copy.RecoveryCheckAgain}}
	if !p.Ready {
		return s
	}
	s.Texts = s.Texts[:1]
	add := func(v SettingVM) { s.Settings = append(s.Settings, v) }

	drive := SettingVM{copy.RecoverySetDrive, copy.RecoverySetNoDrive, copy.RecoverySetMissing, ui.Warn, ui.Link{Label: copy.RecoverySetDriveLink, Href: routes.Drives()}}
	if len(p.Again.Writers) > 0 {
		var names []string
		for _, d := range p.Again.Writers {
			names = append(names, format.DriveModel(d, p.Again.Writers))
		}
		drive.Text, drive.Pill, drive.Tone = copy.RecoverySetWriter(copy.And(names...), len(names) == 1), copy.RecoverySetOK, ui.Ok
	}
	add(drive)

	messages := SettingVM{copy.RecoverySetNotify, copy.RecoverySetNoNotify, copy.RecoverySetMissing, ui.Warn, ui.Link{Label: copy.RecoverySetNotify, Href: routes.SettingsNotify()}}
	if len(p.Again.Messages) > 0 {
		var names []string
		for _, m := range p.Again.Messages {
			names = append(names, copy.JobsNotifyChannel(string(m.Channel)))
		}
		messages.Text, messages.Pill, messages.Tone = copy.RecoverySetMessages(copy.And(names...)), copy.RecoverySetOK, ui.Ok
	}
	add(messages)

	for _, c := range p.Again.Commands {
		add(SettingVM{copy.RecoverySetCommand(c.Name), copy.RecoverySetCommandNote, copy.RecoverySetLook, ui.Muted, ui.Link{Label: copy.RecoverySetOpen, Href: routes.CollectionSettings(c.ID)}})
	}

	if p.Again.NoSignIn {
		add(SettingVM{copy.SettingsSignIn, copy.RecoverySetNoSignIn, copy.RecoverySetMissing, ui.Warn, ui.Link{Label: copy.RecoverySetTokensLink, Href: routes.SettingsAccess()}})
	}

	tokens := SettingVM{copy.RecoverySetTokens, copy.RecoverySetTokensNote, copy.RecoverySetLook, ui.Muted, ui.Link{Label: copy.RecoverySetTokensLink, Href: routes.SettingsAccess()}}
	if n := p.Again.Tokens; n > 0 {
		tokens.Text, tokens.Pill, tokens.Tone = copy.RecoverySetTokensMade(format.CountOf(n, "token", "tokens")), copy.RecoverySetOK, ui.Ok
	}
	add(tokens)

	if len(p.Again.Photos) > 0 {
		add(SettingVM{Title: copy.RecoverySetPhotos, Text: copy.RecoverySetPhotosNote, Pill: copy.RecoverySetByItself, Tone: ui.Info})
	}
	if p.Read != nil {
		s.After = copy.RecoveryAsOf(format.Date(p.Read.At, now))
	}
	return s
}

func newTapes(p progress, now time.Time) TapesVM {
	vm := TapesVM{ID: tapesID}
	if len(p.Tapes) == 0 {
		return vm
	}
	wanted := p.with(app.RecoveredWanted)
	newer := len(wanted) + len(p.with(app.RecoveredSkipped)) + len(p.with(app.RecoveredDamaged))
	vm.Since = copy.RecoveryTapesMissing
	vm.Sub = copy.RecoveryTapesSub(format.CountOf(len(p.Tapes), "tape", "tapes"), count(newer), p.Read != nil)
	for _, t := range p.Tapes {
		row := TapeVM{Number: t.ID, Volume: t.Name, Written: format.Date(at(t), now), Current: len(wanted) > 0 && t.ID == wanted[0].ID}
		if t.Copy > 1 {
			row.Volume = copy.RecoveryCopyOf(copy.TapesCopyNumber(strconv.Itoa(t.Copy)), t.Name)
		}
		place, here := p.place(t.Place)
		row.Pill, row.Tone = copy.RecoveryKnown, ui.Ok
		switch t.State {
		case app.RecoveredSource:
			row.Pill, row.Tone = copy.RecoverySource, ui.Info
		case app.RecoveredOlder:
			row.Pill, row.Tone = copy.RecoveryOlder, ui.Ok
		case app.RecoveredWanted:
			row.Pill, row.Tone, row.Written = copy.RecoveryWanted, ui.Warn, row.Written+" "+copy.RecoveryOrLater
			if !here {
				row.Pill = copy.RecoveryWantedAt(place)
			}
		case app.RecoveredSkipped:
			row.Pill, row.Tone, row.Written = copy.RecoverySkipped, ui.Muted, row.Written+" "+copy.RecoveryOrLater
		case app.RecoveredDamaged:
			row.Pill, row.Tone, row.Written = copy.RecoveryDamagedTape, ui.Bad, row.Written+" "+copy.RecoveryOrLater
			if p.Read == nil { // then this is what the tape itself says
				row.Pill, row.Written = copy.RecoveryDamagedList, format.Date(at(t), now)
			}
			if t.OldList {
				row.Pill, row.Tone, row.Written = copy.RecoveryOldListTape, ui.Warn, format.Date(at(t), now)+" "+copy.RecoveryOrLater
			}
		default:
			if !here {
				row.Pill = copy.RecoveryAtPlace(place)
			}
		}
		vm.Rows = append(vm.Rows, row)
	}
	return vm
}

func count(n int) string {
	if n == 0 {
		return ""
	}
	return format.Count(n)
}

func newDrive(p progress, now time.Time) DriveVM {
	vm := DriveVM{ID: driveID}
	f := p.Found
	switch {
	case len(p.Drives) == 0:
		vm.Name, vm.Text, vm.Link = copy.RecoveryNoDrive, copy.RecoveryNoDriveNote, ui.Link{Label: copy.RecoverySeeDrive, Href: routes.Setup()}
		return vm
	case f == nil:
		vm.Name, vm.Text = copy.RecoveryEmpty, copy.RecoveryEmptyNote
		return vm
	}
	vm.Name, vm.Pill, vm.Tone = cmp.Or(format.Dots(f.Tape, f.Name), copy.RecoveryUnnamed), copy.RecoveryOurs, ui.Ok
	switch f.Kind {
	case app.FoundForeign:
		vm.Pill, vm.Tone, vm.Text = copy.RecoveryForeign, ui.Warn, copy.RecoveryForeignNote
	case app.FoundOther:
		vm.Pill, vm.Tone, vm.Text = copy.RecoveryNotAdded, ui.Warn, f.Why+" "+copy.RecoveryInsertOther
		if f.Another {
			vm.Pill = copy.RecoveryOther
		}
	case app.FoundDamaged:
		vm.Pill, vm.Tone, vm.Text = copy.RecoveryBad, ui.Bad, copy.RecoveryDamagedNote(p.Read != nil)
	case app.FoundNewer:
		vm.Pill, vm.Tone, vm.Text = copy.RecoveryNewerFormat, ui.Warn, copy.RecoveryFormatNote
	case app.FoundBlank:
		vm.Name, vm.Pill, vm.Tone, vm.Text = copy.RecoveryBlankTape, copy.RecoveryBlank, ui.Muted, copy.RecoveryBlankNote
	}
	if f.Copy != nil && p.Read != nil && f.Copy.Tape != p.Read.Tape {
		vm.Text = copy.RecoveryOlderCopy(f.Copy.Tape, p.Read.Tape)
	}
	fact := func(label, text string, mono bool) {
		if text != "" {
			vm.Facts = append(vm.Facts, FactVM{label, text, mono})
		}
	}
	fact(copy.RecoveryBarcode, f.Barcode, true)
	if f.WrittenAt != nil {
		fact(copy.RecoveryColWritten, format.Date(*f.WrittenAt, now), false)
		vm.Note = copy.RecoveryChip
	}
	if f.Files > 0 {
		fact(copy.RecoveryFound, copy.RecoveryFolderHas(files(int64(f.Files)), format.Bytes(f.Bytes)), true)
	}
	return vm
}

// addable is readable for a catalog in use.
func (p progress) addable() bool {
	return p.readable() || p.Found != nil && p.Found.Kind == app.FoundOther
}

// newAdd shows the tape in the drive, and what has become of it when it was read. The job is the only one that
// decides whether a tape is added.
func newAdd(p progress, now time.Time) AddVM {
	vm := AddVM{Drive: newDrive(p, now)}
	d, f := &vm.Drive, p.Found
	d.ID = addID
	if len(p.Drives) == 0 {
		d.Link = ui.Link{Label: copy.RecoverySeeDrive, Href: routes.Drives()}
		return vm
	}
	button := ui.BtnPrimary
	if f != nil {
		switch f.Kind {
		case app.FoundUnread:
			d.Pill, d.Tone, d.Text = copy.RecoveryAddUnknown, ui.Warn, copy.RecoveryAddUnknownNote
			if f.Known {
				d.Pill, d.Tone, d.Text, button = copy.RecoveryKnown, ui.Ok, copy.RecoveryAddKnownNote, ui.BtnOutline
			}
		case app.FoundRead:
			added := ""
			if f.Added.Files > 0 {
				added = files(f.Added.Files)
			}
			d.Pill, d.Tone, d.Text = copy.RecoveryAddRead, ui.Ok, copy.RecoveryAdded(f.Tape, added, format.Bytes(f.Added.Bytes))
			if f.Why != "" {
				d.Tone, d.Text = ui.Warn, f.Why
				if added != "" {
					d.Text = copy.RecoveryAdded(f.Tape, added, format.Bytes(f.Added.Bytes)) + " " + f.Why
				}
			}
			d.Link = ui.Link{Label: copy.RecoveryShowTape, Href: routes.TapesWith(routes.TapesView{Tape: f.Tape})}
		case app.FoundOther:
			d.Text, button = f.Why, ui.BtnOutline // what was in the way can be gone by now
		}
	}
	jobs := ui.Link{Label: copy.Jobs, Href: routes.Jobs()}
	queued := p.Job != nil && p.Job.State == job.Queued
	switch {
	case p.Holder != nil && p.Holder.State == job.Waiting && (p.Job == nil || queued):
		number := strconv.FormatInt(p.Holder.ID, 10)
		if queued || p.addable() {
			blank := p.Holder.Wait == nil || p.Holder.Wait.Reason != job.ReasonTape
			vm.Notes = append(vm.Notes, copy.RecoveryHeld(number, blank))
			if blank {
				vm.Links = append(vm.Links, jobs) // which has the button to cancel it
			} else {
				vm.Links = append(vm.Links, ui.Link{Label: copy.RecoveryOpenJob(number), Href: routes.JobInsertTape(p.Holder.ID)})
			}
		}
	case p.Holder != nil && (p.Job == nil || queued):
		vm.Notes, vm.Links = append(vm.Notes, copy.RecoveryInUse(strconv.FormatInt(p.Holder.ID, 10))), append(vm.Links, jobs)
		return vm
	case queued:
		vm.Notes, vm.Links = append(vm.Notes, copy.RecoveryAddBusy), append(vm.Links, jobs)
	}
	if p.Job != nil {
		if !queued {
			var s StepVM
			p.work(&s)
			vm.Notes, vm.Links = append(vm.Notes, s.Texts...), append(vm.Links, s.Links...)
		}
		return vm
	}
	if p.addable() {
		loaded := 0
		for _, d := range p.Drives {
			if d.Loaded != nil {
				loaded++
			}
		}
		if loaded > 1 {
			vm.Notes = append(vm.Notes, copy.RecoveryAddSeveral)
		}
		one := read(copy.RecoveryReadButton, "")
		one.Target, one.Kind = "#"+addID, button
		vm.Actions = []ui.Action{one}
	}
	return vm
}

func newFinish(p progress) FinishVM {
	vm := FinishVM{ID: finishID, Fresh: ui.TypedWordProps{
		ID: finishID + "-fresh", URL: routes.RecoveryStartFresh(), Target: "#" + finishID,
		Word: copy.RecoveryFreshWord, Label: copy.RecoveryFreshLabel, Hint: copy.RecoveryFreshHint, Button: copy.RecoveryFreshButton,
	}}
	vm.Nothing = !p.Needed
	if !p.Ready {
		vm.Left = copy.RecoveryStepsLeft(format.CountOf(4-min(p.done(), 2), "step", "steps"))
		return vm
	}
	vm.Finish = ui.Action{Label: copy.RecoveryFinish, URL: routes.SetupComplete(), Target: vm.Fresh.Target, Kind: ui.BtnPrimary, Size: ui.Size48}
	return vm
}
