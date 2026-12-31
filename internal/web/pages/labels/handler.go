// Package labels is the page Print labels: which labels go onto which sheet, the
// sheets themselves, and the PDF.
//
// What somebody wants to print is in the address of the page, so a link or a reload
// leads to the same preview. The sheets are stored, and every change of one is saved
// at once.
package labels

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/fetch"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// App is what the page needs. app.App has it, and fixture.App has it with the sample
// data.
type App interface {
	Tapes(ctx context.Context) ([]library.Tape, error)
	LabelLayout(ctx context.Context, kind label.Kind) (label.Layout, error)
	LabelCaseForm(ctx context.Context) (label.Kind, error)
	UnprintedLabels(ctx context.Context, kinds []label.Kind) ([]string, error)
	LabelSheets(ctx context.Context, r printing.Request) ([]label.Sheet, error)

	SetLabelLayout(ctx context.Context, l label.Layout) (label.Layout, error)
	SetLabelCaseForm(ctx context.Context, kind label.Kind) error
	PrintLabels(ctx context.Context, r printing.Request) ([]byte, error)
	LabelTestPrint(ctx context.Context, kind label.Kind) ([]byte, error)
}

// The fragments. The forms with the sheets change with every print, because it uses
// labels of them. The one for cases has the sizes of the form that is chosen for them,
// a sticker or an insert. The one for the stickers of old tapes is only there while the
// library has such a tape.
//
// changedID is an empty element. The choice of tapes and the preview depend on what
// the caller has chosen, and the QR codes on the address of the page, so the stream
// cannot send them: every page gets the same. It sends this element in their place,
// and the form with the choice then loads both again.
const (
	cartridgeID = "labels-cartridge"
	caseID      = "labels-case"
	oldTapeID   = "labels-old-tape"

	caseFormField = "case_form" // not "form", which would hide the property with which htmx finds the form
	changedID     = "labels-changed"
)

var layoutIDs = map[label.Kind]string{label.Cartridge: cartridgeID, label.Case: caseID, label.Insert: caseID, label.OldTape: oldTapeID}

type Handler struct {
	render render.Renderer
	live   *sse.Live
	app    App
}

// New registers the fragments of the page.
func New(rd render.Renderer, live *sse.Live, a App) *Handler {
	h := &Handler{render: rd, live: live, app: a}
	live.Add(cartridgeID, access.Read, func(ctx context.Context) (templ.Component, error) {
		l, err := h.app.LabelLayout(ctx, label.Cartridge)
		if err != nil {
			return nil, err
		}
		return box(newLayoutForm(l)), nil
	}, events.LabelLayoutUpdated{})
	live.Add(caseID, access.Read, func(ctx context.Context) (templ.Component, error) {
		form, err := h.app.LabelCaseForm(ctx)
		if err != nil {
			return nil, err
		}
		l, err := h.app.LabelLayout(ctx, form)
		if err != nil {
			return nil, err
		}
		return box(newLayoutForm(l)), nil
	}, events.LabelLayoutUpdated{})
	live.Add(oldTapeID, access.Read, func(ctx context.Context) (templ.Component, error) {
		tapes, err := h.app.Tapes(ctx)
		if err != nil {
			return nil, err
		}
		if len(oldTapes(tapes)) == 0 {
			return NoOldTapes(), nil
		}
		l, err := h.app.LabelLayout(ctx, label.OldTape)
		if err != nil {
			return nil, err
		}
		return box(newLayoutForm(l)), nil
	}, events.LabelLayoutUpdated{}, events.TapeUpdated{})
	live.Add(changedID, access.Read, func(context.Context) (templ.Component, error) { return Changed(), nil },
		events.LabelLayoutUpdated{}, events.TapeUpdated{}, events.CollectionUpdated{}, events.QueueChanged{})
	return h
}

// box returns the fragment with a form.
func box(vm LayoutVM) templ.Component {
	if vm.Fragment == caseID {
		return CaseBox(vm)
	}
	return LayoutForm(vm)
}

// Page is also the answer when somebody makes another choice: the form takes the
// preview and itself out of it.
func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	vm, err := h.load(r.Context(), newChoice(r.URL.Query()))
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	h.render.OK(w, r, Page(h.complete(vm, live)))
}

// complete adds what comes from the event stream.
func (h *Handler) complete(vm PageVM, live *sse.Page) PageVM {
	vm.Changed, vm.Cartridge, vm.Case, vm.OldTape = live.Fragment(changedID), live.Fragment(cartridgeID), live.Fragment(caseID), live.Fragment(oldTapeID)
	vm.Shell = live.Shell(copy.Labels, layout.Tapes)
	return vm
}

// SetLayout saves the sheets of one kind. An error about one field comes next to it,
// with everything that was typed; any other one leaves the form as it is.
func (h *Handler) SetLayout(w http.ResponseWriter, r *http.Request) {
	kind := label.Kind(r.PathValue("kind"))
	r.ParseForm()
	l, err := readLayout(kind, r.PostForm)
	if err == nil {
		_, err = h.app.SetLabelLayout(r.Context(), l)
	}
	if field := fieldOf(err); layoutFields[field] && layoutIDs[kind] != "" {
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			return box(typedLayoutForm(kind, r.PostForm, field, message))
		})
		return
	}
	id := layoutIDs[kind]
	if id == "" {
		id = cartridgeID // the error says that there is no such kind
	}
	h.live.Answer(w, r, id, err)
}

// SetCaseForm saves which labels the cases get. The preview follows.
func (h *Handler) SetCaseForm(w http.ResponseWriter, r *http.Request) {
	h.live.Answer(w, r, caseID, h.app.SetLabelCaseForm(r.Context(), label.Kind(r.FormValue(caseFormField))))
}

// Print answers with the PDF. The browser saves it and stays on the page, which gets
// the new state from the event stream.
func (h *Handler) Print(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	var document []byte
	request, err := newChoice(r.PostForm).request(kinds(r.PostForm.Get("kinds"))...)
	if err == nil {
		document, err = h.app.PrintLabels(r.Context(), request)
	}
	h.answerPDF(w, r, "tapeshelf-labels.pdf", document, err)
}

// TestPrint answers with the outlines of the sheets that are in use: those that have a form on the
// page. app decides which they are.
func (h *Handler) TestPrint(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	document, err := h.app.LabelTestPrint(r.Context(), "")
	h.answerPDF(w, r, "tapeshelf-test-print.pdf", document, err)
}

// answerPDF answers a plain form, because a script cannot save a file. An error gives
// the page with the same choice.
func (h *Handler) answerPDF(w http.ResponseWriter, r *http.Request, name string, document []byte, err error) {
	if err != nil {
		live := h.live.Page(r)
		vm, loadErr := h.load(r.Context(), newChoice(r.PostForm))
		if loadErr != nil {
			live.Fail(w, layout.Tapes, loadErr)
			return
		}
		h.render.FailPage(w, r, err, func(message string) templ.Component {
			vm.Error = copy.LabelsProblem(fieldOf(err), message)
			return Page(h.complete(vm, live))
		})
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/pdf")
	header.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	header.Set("Content-Length", strconv.Itoa(len(document)))
	w.Write(document) // fails only when the browser is gone
}

// kinds reads the value of a button.
func kinds(value string) []label.Kind {
	var all []label.Kind
	for _, k := range strings.Fields(value) {
		all = append(all, label.Kind(k))
	}
	return all
}

// choice says which tapes somebody has chosen, as it was typed.
type choice struct {
	Select printing.Selection
	Tapes  []string
	Count  string
}

const defaultCount = "10"

// newChoice reads the address or the form. Without a choice, it is what is not printed
// yet.
func newChoice(form url.Values) choice {
	c := choice{Select: printing.Selection(form.Get("select")), Count: defaultCount}
	switch c.Select {
	case printing.All:
	case printing.Chosen:
		c.Tapes = form["tapes"]
	case printing.NextBlank:
		if form.Has("count") {
			c.Count = strings.TrimSpace(form.Get("count"))
		}
	default:
		c.Select = printing.Unprinted
	}
	return c
}

// request returns what app needs for this choice.
func (c choice) request(kinds ...label.Kind) (printing.Request, error) {
	r := printing.Request{Select: c.Select, Tapes: c.Tapes, Kinds: kinds}
	switch c.Select {
	case printing.Chosen:
		if len(c.Tapes) == 0 {
			return r, fault.New(fault.BadRequest, "%s", copy.LabelsNoneChosen)
		}
	case printing.NextBlank:
		n, err := strconv.Atoi(c.Count)
		if err != nil {
			return r, fault.Invalid("count", copy.LabelsWholeNumber)
		}
		r.Count = n
	}
	return r, nil
}

// fieldOf returns the field that an error is about, or "".
func fieldOf(err error) string {
	if err == nil {
		return ""
	}
	field, _ := app.Explain(err).Details["field"].(string)
	return field
}

// sheets is what would be printed of one kind.
type sheets struct {
	kind   label.Kind
	layout label.Layout
	sheets []label.Sheet
	err    *fault.Error // why there is none, if the user can do something about it
}

// load collects everything on the page that depends on the choice.
func (h *Handler) load(ctx context.Context, c choice) (PageVM, error) {
	var err error
	tapes := fetch.Get(ctx, &err, h.app.Tapes)
	form := fetch.Get(ctx, &err, h.app.LabelCaseForm)
	if err != nil {
		return PageVM{}, err
	}
	var prints []sheets
	kinds := []label.Kind{label.Cartridge, form}
	old := oldTapes(tapes)
	switch chosen := slices.DeleteFunc(slices.Clone(c.Tapes), func(id string) bool { return !old[id] }); {
	case c.Select == printing.Chosen && len(chosen) > 0 && len(chosen) == len(c.Tapes):
		// Old tapes keep their labels and get a sticker next to them.
		kinds = []label.Kind{label.OldTape}
	case c.Select == printing.Chosen && len(chosen) > 0:
		// The others get their labels; see printing.Request.Tapes.
		kinds = append(kinds, label.OldTape)
	case c.Select == printing.All && len(old) > 0:
		kinds = append(kinds, label.OldTape)
	case c.Select == printing.Unprinted && len(old) > 0:
		some, err := h.app.UnprintedLabels(ctx, []label.Kind{label.OldTape})
		if err != nil {
			return PageVM{}, err
		}
		if len(some) > 0 {
			kinds = append(kinds, label.OldTape)
		}
	}
	for _, kind := range kinds {
		one := sheets{kind: kind}
		if one.layout, err = h.app.LabelLayout(ctx, kind); err != nil {
			return PageVM{}, err
		}
		request, err := c.request(kind)
		if err == nil {
			one.sheets, err = h.app.LabelSheets(ctx, request)
		}
		if one.err, err = forTheUser(err); err != nil {
			return PageVM{}, err
		}
		prints = append(prints, one)
	}
	unprinted, err := h.app.UnprintedLabels(ctx, kinds)
	if err != nil {
		return PageVM{}, err
	}
	next, err := h.app.LabelSheets(ctx, printing.Request{Select: printing.NextBlank, Count: 1, Kinds: []label.Kind{label.Case}})
	if err != nil {
		return PageVM{}, err
	}
	return newPage(c, tapes, prints, len(unprinted), printed(next)[0]), nil
}

// oldTapes are those that get a sticker of label.OldTape: others have taken their place.
func oldTapes(tapes []library.Tape) map[string]bool {
	old := map[string]bool{}
	for _, t := range tapes {
		if t.Old() {
			old[t.ID] = true
		}
	}
	return old
}

// forTheUser separates the errors that the page explains from those that prevent it.
func forTheUser(err error) (*fault.Error, error) {
	if err == nil {
		return nil, nil
	}
	if f := app.Explain(err); f.Code != fault.Internal {
		return f, nil
	}
	return nil, err
}

// printed returns the tapes whose labels are printed now, in their order.
func printed(all []label.Sheet) []string {
	var tapes []string
	for _, s := range all {
		for _, c := range s.Cells {
			if c.State == label.Now {
				tapes = append(tapes, c.Tape)
			}
		}
	}
	return tapes
}
