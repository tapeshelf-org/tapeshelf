package tapes

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

const (
	questionID = "tapes-question" // a fragment for each tape
	dialogID   = "tapes-dialog"
	placeID    = "tapes-dialogs" // where the dialog goes
)

// GiveUpVM is the button "Nobody needs it", or why somebody cannot press it now. It is empty for a tape that is
// not an old one.
type GiveUpVM struct {
	Tape   string
	Button ui.DialogBtnProps
	Why    string
	Link   ui.Link
}

type QuestionDialogVM struct {
	Dialog  ui.DialogProps
	Content ui.LazyProps
	Loading string
}

// QuestionVM is the question behind the button. With Why, there is nothing to decide.
type QuestionVM struct {
	ID    string
	Why   string
	Link  ui.Link
	Kind  ui.BoxKind
	Title string
	Text  []string
	Files ui.Link // the list of what exists nowhere else
	Then  []string
	Yes   ui.Action
}

func newGiveUp(g library.GivingUp) GiveUpVM {
	vm := GiveUpVM{Tape: g.Tape.ID}
	if g.Refused == library.NotOld {
		return vm
	}
	if vm.Why, vm.Link = whyNot(g); vm.Why == "" {
		url := routes.TapeGiveUp(g.Tape.ID)
		vm.Button = ui.DialogBtnProps{Label: copy.GiveUp, Of: g.Tape.ID, URL: url, Place: placeID, Size: ui.Size44}
	}
	return vm
}

// whyNot is empty if somebody can give up the tape.
func whyNot(g library.GivingUp) (why string, link ui.Link) {
	id := g.Tape.ID
	switch g.Refused {
	case library.AllThatIsLeft:
		return copy.GiveUpLeft(id, g.Tape.Name), link
	case library.HasSnapshots:
		return copy.GiveUpSnapshots(id), link
	case library.NeededBySnapshots:
		return copy.GiveUpNeededBySnapshots(id, copy.And(g.For...)), link
	case library.NeededByJob:
		return copy.GiveUpNeeded(id, number(g.Job)), ui.Link{Label: copy.TapeSeeJob, Href: routes.Jobs()}
	case library.NotOld:
		if g.Tape.Condition == library.Retired {
			return copy.CaseRetired, link
		}
		return copy.GiveUpNotOld(id), link
	}
	return "", link
}

func newQuestion(g app.GivingUp, c collection.Collection, now time.Time) QuestionVM {
	t, e := g.Tape, g.Elsewhere
	vm := QuestionVM{ID: sse.ID(questionID, t.ID)}
	if vm.Why, vm.Link = whyNot(g.GivingUp); vm.Why != "" {
		return vm
	}
	vm.Yes = ui.Action{
		Label: copy.GiveUp, URL: routes.TapeGiveUp(t.ID), Name: "missing", Value: number(e.Nowhere.Files), Version: t.Version,
		Target: "#" + vm.ID, Kind: ui.BtnSolid, Size: ui.Size40,
	}

	all, lost, one := countFiles(e.Files.Files), countFiles(e.Nowhere.Files), e.Nowhere.Files == 1
	doubts := newDoubts(g)
	switch {
	case e.Files.Files == 0 && (t.Unlisted || t.Usage.Used() > 0):
		vm.Kind, vm.Title, vm.Text = ui.BoxBad, copy.GiveUpUnknown(t.ID), []string{copy.GiveUpUnknownNote}
		if t.Unlisted {
			vm.Text = append(vm.Text, unlistedHelp(t, c.Kind == collection.Snapshot))
		}
		vm.Yes.Confirm = copy.GiveUpUnknownAsk(t.ID)
	case e.Files.Files == 0:
		vm.Kind, vm.Title = ui.BoxInfo, copy.RecoveryNoFiles
	case e.Nowhere.Files > 0:
		vm.Kind, vm.Title = ui.BoxBad, copy.LostSomeSafe(format.Count(e.Nowhere.Files), all, t.ID, one)
		if e.Nowhere.Files == e.Files.Files {
			vm.Title = copy.LostNoneSafe(all, t.ID)
		}
		vm.Text = []string{copy.GiveUpLoses(one)}
		vm.Files = ui.Link{Label: copy.RecoverySeeFiles(lost), Href: routes.TapeLostFiles(t.ID)}
		vm.Yes.Label, vm.Yes.Confirm = copy.GiveUpFiles(lost), copy.GiveUpFilesAsk(t.ID, lost)
		if t.Unlisted {
			vm.Text = append(vm.Text, copy.UnlistedNote(t.ID)+" "+copy.UnlistedNumbers, unlistedHelp(t, c.Kind == collection.Snapshot))
			vm.Yes.Confirm = copy.GiveUpUnlistedAsk(t.ID, lost)
		}
	case t.Unlisted:
		vm.Kind, vm.Title = ui.BoxBad, copy.UnlistedTitle(t.ID)
		vm.Text = []string{copy.UnlistedNote(t.ID) + " " + copy.UnlistedNumbers, unlistedHelp(t, c.Kind == collection.Snapshot)}
		vm.Yes.Confirm = copy.GiveUpUnlistedAsk(t.ID, "")
	case len(doubts) > 0:
		vm.Kind, vm.Title = ui.BoxWarn, copy.LostMaybeSafe(all, t.ID)
	default:
		vm.Kind, vm.Title = ui.BoxOk, copy.LostAllSafe(all, t.ID)
	}
	if e.OnNAS.Files+e.OnTapes.Files > 0 {
		vm.Text = append(vm.Text, copy.LostSafeOn(some(e.OnNAS.Files), some(e.OnTapes.Files)))
	}
	if e.OnNAS.Files > 0 && g.ScannedAt != nil {
		vm.Text = append(vm.Text, copy.GiveUpScanned(format.DateTime(*g.ScannedAt, now)))
	}
	vm.Text = append(vm.Text, doubts...)

	switch t.Condition {
	case library.Replaced:
		vm.Then = []string{copy.GiveUpReplaced(t.ID, g.Newer), copy.GiveUpCartridge, copy.GiveUpNoChecks}
	case library.Damaged:
		vm.Then = []string{copy.GiveUpDamaged(t.ID), copy.GiveUpCartridge, copy.GiveUpNoChecks}
	default:
		as := ""
		if t.Copy > 1 {
			as = strconv.Itoa(t.Copy)
		}
		vm.Then = []string{copy.GiveUpCounts(t.ID, as, g.Newer)}
		if c.Copies > 1 {
			vm.Then = append(vm.Then, copy.GiveUpCopies(c.Name, countCopies(c.Copies)))
		}
		vm.Then = append(vm.Then, copy.GiveUpCartridge, copy.GiveUpChecks)
	}
	vm.Then = append(vm.Then, copy.GiveUpFinal)
	return vm
}

func some(files int64) string {
	if files == 0 {
		return ""
	}
	return countFiles(files)
}

// newDoubts says why files may not be where the catalog has them, as the page about a lost tape does.
func newDoubts(g app.GivingUp) (all []string) {
	if g.Elsewhere.OnNAS.Files > 0 {
		if len(g.NotSeen) > 0 {
			all = append(all, copy.RecoveryNotSeen(g.NotSeen[0], len(g.NotSeen)-1))
		}
		if g.ScannedAt == nil {
			all = append(all, copy.RecoveryScanNotEnded)
		}
	}
	var suspect []string
	for _, o := range g.Others {
		if o.Tape.Suspect {
			suspect = append(suspect, o.Tape.ID)
		}
	}
	if len(suspect) > 0 {
		all = append(all, copy.RecoverySuspect(copy.And(suspect...), len(suspect) > 1))
	}
	return all
}

func (h *Handler) question(ctx context.Context, id string) (templ.Component, error) {
	g, err := h.app.BeforeGivingUp(ctx, id)
	if err != nil {
		return nil, err
	}
	d := data{}
	if d.collections, err = h.app.Collections(ctx); err != nil {
		return nil, err
	}
	return Question(newQuestion(g, d.collection(g.Tape.Collection), h.now())), nil
}

// AskGiveUp answers with the dialog for the button of the page. Anybody else gets the page with the dialog over it.
func (h *Handler) AskGiveUp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	live := h.live.Page(r)
	vm := QuestionDialogVM{
		Content: live.Lazy(sse.ID(questionID, id)), // which says it if there is no such tape
		Dialog:  ui.DialogProps{ID: dialogID, Title: copy.GiveUpTitle(id), Close: copy.GiveUpNo, Opener: ui.DialogBtnID(routes.TapeGiveUp(id))},
		Loading: copy.RecoveryLoading(id),
	}
	if _, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#"); target == placeID {
		h.render.OK(w, r, QuestionDialog(vm))
		return
	}
	if _, err := h.app.Tape(r.Context(), id); err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	vm.Dialog.PageURL = show(id)
	h.page(w, r, live, routes.TapesView{Tape: id}, &vm)
}

// GiveUp retires the tape after the question. Without a number or a version, it comes again.
func (h *Handler) GiveUp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	version, err := strconv.ParseInt(r.FormValue("version"), 10, 64)
	if err != nil || version == 0 {
		version = -1 // no tape has it
	}
	missing, err := strconv.ParseInt(r.FormValue("missing"), 10, 64)
	if err != nil {
		missing = -1
	}
	_, err = h.app.GiveUpTape(r.Context(), id, missing, version)
	if err != nil && app.Explain(err).Code == fault.Conflict {
		h.live.AnswerStale(w, r, sse.ID(questionID, id), err) // with the numbers of now
		return
	}
	h.live.Answer(w, r, sse.ID(questionID, id), err)
}

// Retire says what happens to a tape in whose place there is another one, with the rules of the API. "Mark later" on
// the page of a moved collection sends it, with a fragment of that page.
func (h *Handler) Retire(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	missing, _ := strconv.ParseInt(r.FormValue("missing"), 10, 64)
	version, _ := strconv.ParseInt(r.FormValue("version"), 10, 64) // 0 means that nobody knows
	_, err := h.app.RetireTape(r.Context(), id, library.Disposition(r.FormValue("disposition")), library.Discarded{Version: version, Nowhere: missing})
	h.live.Answer(w, r, sse.ID(panelID, id), err)
}
