package labels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// site serves the page for an application.
func site(app interface {
	App
	sse.App
	StillAllowed(context.Context) error
}) http.Handler {
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, app, eventstream.New(events.New(), app.StillAllowed)), app)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /labels", h.Page)
	mux.HandleFunc("PUT /labels/layouts/{kind}", h.SetLayout)
	mux.HandleFunc("PUT /labels/case-form", h.SetCaseForm)
	mux.HandleFunc("POST /labels/pdf", h.Print)
	mux.HandleFunc("POST /labels/test-print", h.TestPrint)
	return accesstest.As(accesstest.Owner, mux)
}

func ask(h http.Handler, method, target string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// page asks for the page, which must be there.
func page(t *testing.T, h http.Handler, query string) string {
	t.Helper()
	rec := ask(h, "GET", "/labels?"+query, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /labels?%s = %d %s", query, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

var (
	// dropStream removes the id of the last event, which is different every time.
	dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)
	// dropPrint removes what is printed. The package label tests that, and it is long.
	dropPrint = regexp.MustCompile(`(?s)<g class="label-print".*?</g>`)
	// part returns the form with the choice.
	part = regexp.MustCompile(`(?s)<form id="labels-choice".*?</form>`)
)

func TestPage(t *testing.T) {
	html := page(t, site(fixture.Open(fixture.Everyday)), "")
	golden.Check(t, "page", templ.Raw(dropPrint.ReplaceAllString(dropStream.ReplaceAllString(html, ""), "")))
	for _, text := range []string{"Retro Games", "Projects &amp; docs", `aria-label="A4 sheet with 51 cartridge labels, printed now: T004, T007, T008, T009"`} {
		if !strings.Contains(html, text) {
			t.Errorf("the page does not have %s", text)
		}
	}
}

func TestChoices(t *testing.T) {
	for name, tt := range map[string]struct {
		scenario fixture.Scenario
		query    string
	}{
		"choice-tapes":        {fixture.Everyday, "select=tapes&tapes=T101&tapes=T001"},
		"choice-no-tapes":     {fixture.Everyday, "select=tapes"},
		"choice-next-blank":   {fixture.Everyday, "select=next_blank"},
		"choice-count":        {fixture.Everyday, "select=next_blank&count=many"},
		"choice-count-large":  {fixture.Everyday, "select=next_blank&count=201"},
		"choice-all":          {fixture.Migration, "select=all"},
		"choice-first-day":    {fixture.FreshInstall, "select=nonsense"},
		"choice-unknown-tape": {fixture.Everyday, "select=tapes&tapes=T099"},
	} {
		html := page(t, site(fixture.Open(tt.scenario)), tt.query)
		golden.Check(t, name, templ.Raw(part.FindString(html)))
	}
}

// recorder is the sample data with actions that are written down.
type recorder struct {
	*fixture.App
	did []any
	err error // what the actions return
	// broken is what LabelSheets returns.
	broken error
}

func (a *recorder) SetLabelLayout(_ context.Context, l label.Layout) (label.Layout, error) {
	a.did = append(a.did, l)
	return l, a.err
}

func (a *recorder) PrintLabels(_ context.Context, r printing.Request) ([]byte, error) {
	a.did = append(a.did, r)
	return []byte("%PDF-labels"), a.err
}

func (a *recorder) SetLabelCaseForm(_ context.Context, kind label.Kind) error {
	a.did = append(a.did, kind)
	return a.err
}

func (a *recorder) LabelTestPrint(_ context.Context, kind label.Kind) ([]byte, error) {
	a.did = append(a.did, kind)
	return []byte("%PDF-test"), a.err
}

func (a *recorder) LabelSheets(ctx context.Context, r printing.Request) ([]label.Sheet, error) {
	if a.broken != nil {
		return nil, a.broken
	}
	return a.App.LabelSheets(ctx, r)
}

func TestActions(t *testing.T) {
	stored := layoutWith(label.Cartridge, same)
	shifted := stored
	shifted.ShiftX = 0.9
	typed := form(stored)
	typed.Set("shift_x_mm", "0,9")
	// The place on the sheet follows from the size: (297 − 228) / 2 mm from the left.
	insert := layoutWith(label.Insert, func(l *label.Layout) { l.Width, l.Left, l.Spine, l.SpineUp = 228, 34.5, 24, true })
	typedInsert := form(layoutWith(label.Insert, same))
	typedInsert.Set("width_mm", "228 mm")
	typedInsert.Set("spine_mm", "24")
	typedInsert.Set("spine_up", "on")
	for _, tt := range []struct {
		method, url string
		form        url.Values
		did         any
		file        string
	}{
		{"PUT", "/labels/layouts/cartridge", typed, shifted, ""},
		{"POST", "/labels/pdf", url.Values{"select": {"unprinted"}, "count": {"many"}, "kinds": {"cartridge case"}}, printing.Request{Select: printing.Unprinted, Kinds: printing.Kinds[:2]}, "tapeshelf-labels.pdf"},
		{"POST", "/labels/pdf", url.Values{"select": {"tapes"}, "tapes": {"T007", "T001"}, "kinds": {"case"}}, printing.Request{Select: printing.Chosen, Tapes: []string{"T007", "T001"}, Kinds: []label.Kind{label.Case}}, "tapeshelf-labels.pdf"},
		{"POST", "/labels/pdf", url.Values{"select": {"next_blank"}, "count": {" 7 "}, "kinds": {"case"}}, printing.Request{Select: printing.NextBlank, Count: 7, Kinds: []label.Kind{label.Case}}, "tapeshelf-labels.pdf"},
		{"POST", "/labels/test-print", nil, label.Kind(""), "tapeshelf-test-print.pdf"},
		{"PUT", "/labels/case-form", url.Values{caseFormField: {"insert"}}, label.Insert, ""},
		{"PUT", "/labels/layouts/insert", typedInsert, insert, ""},
	} {
		a := &recorder{App: fixture.Open(fixture.Everyday)}
		rec := ask(site(a), tt.method, tt.url, tt.form)
		if rec.Code != http.StatusOK || len(a.did) != 1 || !reflect.DeepEqual(a.did[0], tt.did) {
			t.Errorf("%s %s = %d, and it did %+v, want %+v", tt.method, tt.url, rec.Code, a.did, tt.did)
		}
		if tt.file == "" {
			want := `<form id="labels-cartridge"`
			if tt.url != "/labels/layouts/cartridge" {
				want = `<section id="labels-case"`
			}
			if !strings.HasPrefix(rec.Body.String(), want) {
				t.Errorf("%s answers with %.200s", tt.url, rec.Body)
			}
		} else if h := rec.Header(); h.Get("Content-Type") != "application/pdf" || h.Get("Content-Disposition") != `attachment; filename="`+tt.file+`"` || !bytes.HasPrefix(rec.Body.Bytes(), []byte("%PDF")) {
			t.Errorf("%s answers with %v %.50s", tt.url, h, rec.Body)
		}
	}
}

// An error that is not about a field leaves the form as it is. A PDF that cannot be
// made gives the page again, with the same choice.
func TestErrorsOfActions(t *testing.T) {
	a := &recorder{App: fixture.Open(fixture.Everyday), err: fault.New(fault.Conflict, "This was changed in the meantime.")}
	h := site(a)
	rec := ask(h, "PUT", "/labels/layouts/case", form(layoutWith(label.Case, same)))
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, `<div id="labels-case-error" class="error action-error" role="alert">This was changed`) || strings.Contains(body, "<form") {
		t.Errorf("a conflict gives %d %s", rec.Code, body)
	}
	rec = ask(h, "POST", "/labels/pdf", url.Values{"select": {"tapes"}, "tapes": {"T005"}, "kinds": {"case"}})
	body := rec.Body.String()
	if rec.Code != http.StatusConflict || !strings.Contains(body, `<div class="error" role="alert">This was changed in the meantime.</div>`) || !strings.Contains(body, `value="T005" checked`) || rec.Header().Get("Content-Disposition") != "" {
		t.Errorf("a print that fails gives %d %.3000s", rec.Code, body)
	}
	a.did = nil
	rec = ask(h, "POST", "/labels/pdf", url.Values{"select": {"next_blank"}, "count": {"ten"}, "kinds": {"case"}})
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || len(a.did) > 0 || !strings.Contains(body, "How many must be a whole number.") || !strings.Contains(body, `value="ten"`) {
		t.Errorf("a count that is none gives %d", rec.Code)
	}
	// Nothing of an error that only the log explains is on the page.
	a.broken = errors.New("disk I/O error")
	if rec := ask(h, "GET", "/labels", nil); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "I/O") {
		t.Errorf("a broken disk gives %d %s", rec.Code, rec.Body)
	}
}

// office is the real application with tapes of the collection Retro Games.
type office struct {
	*testing.T
	http.Handler
	app     *app.App
	library *library.Library
}

func newOffice(t *testing.T, tapes int) *office {
	t.Helper()
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_BASE_URL=https://tapes.example.org"})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(log, st, nil, job.New(job.Config{Log: log, Store: st, Bus: bus}), app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	l := library.New(st, bus, current)
	a.UseLibrary(l)
	a.UseLabels(printing.New(st, bus, l, current))
	if _, err := catalog.New(st).AddCollection(t.Context(), catalog.Collection{
		Slug: "games", Name: "Games", LabelName: "Retro <b>Games</b>", Kind: "archive", Colour: "magenta", CreatedAt: golden.Now,
	}); err != nil {
		t.Fatal(err)
	}
	err = l.Change(t.Context(), func(tx *library.Tx) error {
		for n := int64(1); n <= int64(tapes); n++ {
			_, err1 := tx.Reserve(n, library.Target{Collection: "games", Copy: 1})
			begun, err2 := tx.Begin(n, tape.Tape{Cartridge: fmt.Sprint("C", n), Generation: 5})
			_, err3 := tx.Formatted(n, tape.VolumeInfo{UUID: fmt.Sprint("U", n), Barcode: begun.Barcode}, tape.Usage{Capacity: 100, Free: 90})
			if err := errors.Join(err1, err2, err3); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &office{t, site(a), a, l}
}

func (o *office) has(html string, texts ...string) {
	o.Helper()
	for _, text := range texts {
		if !strings.Contains(html, text) {
			o.Errorf("the page does not have %s", text)
		}
	}
}

func (o *office) layout(kind label.Kind) label.Layout {
	o.Helper()
	l, err := o.app.LabelLayout(o.Context(), kind)
	if err != nil {
		o.Fatal(err)
	}
	return l
}

// TestWithTheRealApplication prints labels from the first tape to the second print.
func TestWithTheRealApplication(t *testing.T) {
	o := newOffice(t, 0)
	o.has(page(t, o, ""), "Not printed yet · 0", "There is no tape yet.", "number only, from T001 on")

	o = newOffice(t, 2)
	html := page(t, o, "")
	o.has(html, "Not printed yet · 2", "PDF for 2 pairs", "All 2 tapes", "labels 1–2 of this sheet · 49 left", "Retro &lt;b&gt;Games")
	if strings.Contains(html, "<b>Games") || strings.Contains(html, "get no QR code") {
		t.Error("the name is not escaped, or the labels have no QR code")
	}

	// A shift moves what is printed.
	values := form(o.layout(label.Cartridge))
	values.Set("shift_x_mm", "+1.5 mm")
	if rec := ask(o, "PUT", "/labels/layouts/cartridge", values); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `value="+1.5 mm"`) {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body)
	}
	if page(t, o, "") == html || o.layout(label.Cartridge).ShiftX != 1.5 {
		t.Error("the shift does not change the preview")
	}
	// The form from before the change is out of date.
	if rec := ask(o, "PUT", "/labels/layouts/cartridge", values); rec.Code != http.StatusConflict {
		t.Errorf("an old version gives %d", rec.Code)
	}

	// Three labels that are 75 mm wide do not fit. Everything typed is still there.
	values = form(o.layout(label.Cartridge))
	values.Set("width_mm", "75")
	rec := ask(o, "PUT", "/labels/layouts/cartridge", values)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("labels that do not fit give %d", rec.Code)
	}
	o.has(rec.Body.String(), `<form id="labels-cartridge"`, `name="width_mm" value="75"`, `name="columns" value="3" autocomplete="off" aria-invalid="true" aria-describedby="labels-cartridge-columns-error"`,
		`role="alert">Columns do not fit:`, `name="version" value="2"`)

	// Other sheets begin with their first label and keep the shift.
	values = form(o.layout(label.Case))
	values.Set("stock", "2x5")
	values.Set("shift_y_mm", "-1")
	values.Set("next_free", "4")
	ask(o, "PUT", "/labels/layouts/case", values)
	if l := o.layout(label.Case); l.Rows != 5 || l.ShiftY != -1 || l.NextFree != 1 {
		t.Errorf("the new sheet is %+v", l)
	}
	if rec := ask(o, "PUT", "/labels/layouts/box", values); rec.Code != http.StatusNotFound {
		t.Errorf("a kind that does not exist gives %d", rec.Code)
	}

	// Only the cases, and then what is left.
	rec = ask(o, "POST", "/labels/pdf", url.Values{"select": {"unprinted"}, "kinds": {"case"}})
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		t.Fatalf("the PDF is %d %.200s", rec.Code, rec.Body)
	}
	o.has(page(t, o, ""), "Not printed yet · 2", "PDF for 2 cartridge labels", "Nothing to print on this sheet.", "2 used on this sheet before")
	ask(o, "POST", "/labels/pdf", url.Values{"select": {"unprinted"}, "kinds": {"cartridge"}})
	html = page(t, o, "")
	o.has(html, "Not printed yet · 0", "Every tape has its labels.")
	if strings.Contains(html, `name="kinds"`) {
		t.Error("there is a button for nothing")
	}
	if rec := ask(o, "POST", "/labels/pdf", url.Values{"select": {"unprinted"}, "kinds": {"cartridge case"}}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "There is no label to print.") {
		t.Errorf("a print of nothing gives %d", rec.Code)
	}

	// With a barcode, only case labels can be printed in advance.
	values = form(o.layout(label.Cartridge))
	values.Set("barcode", "on")
	ask(o, "PUT", "/labels/layouts/cartridge", values)
	o.has(page(t, o, "select=next_blank&count=3"), "Turn the barcode off to print cartridge labels in advance.", "PDF for 3 case labels")

	if rec := ask(o, "POST", "/labels/test-print", nil); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		t.Errorf("the test print is %d %.200s", rec.Code, rec.Body)
	}
}

// More tapes than one print can have must not keep the page away.
func TestManyTapes(t *testing.T) {
	o := newOffice(t, 201)
	o.has(page(t, o, ""), "These are labels for 201 tapes, and a request can have 200. Choose the tapes.", "Not printed yet · 201")
	o.has(page(t, o, "select=tapes&tapes=T001"), "PDF for 1 pair")
}

// Somebody chooses the insert, types in the size of another case and prints.
func TestInsertWithTheRealApplication(t *testing.T) {
	o := newOffice(t, 2)
	o.has(page(t, o, ""), `name="case_form" value="case" checked`, "PDF for 2 pairs")
	rec := ask(o, "PUT", "/labels/case-form", url.Values{caseFormField: {"insert"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("the choice gives %d %s", rec.Code, rec.Body)
	}
	o.has(rec.Body.String(), `name="case_form" value="insert" checked`, `name="spine_mm" value="22 mm"`)
	html := page(t, o, "")
	o.has(html, `name="case_form" value="insert" checked`, "225 × 108 mm, spine 22 mm · one per A4, on its side", "2 sheets of plain paper", `value="cartridge insert"`)
	if strings.Count(html, `name="next_free"`) != 1 {
		t.Error("an insert has a next free label")
	}

	values := form(o.layout(label.Insert))
	values.Set("width_mm", "290")
	rec = ask(o, "PUT", "/labels/layouts/insert", values)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an insert that is wider than the paper gives %d", rec.Code)
	}
	o.has(rec.Body.String(), `<section id="labels-case"`, `name="width_mm" value="290"`, `id="labels-insert-width_mm-error"`, "Width must be at most 278.4 mm. An insert that is 290 mm wide does not fit on an A4 sheet")
	values.Set("width_mm", "230")
	if rec := ask(o, "PUT", "/labels/layouts/insert", values); rec.Code != http.StatusOK || o.layout(label.Insert).Left != 33.5 {
		t.Errorf("another case gives %d and %+v", rec.Code, o.layout(label.Insert))
	}
	if rec := ask(o, "PUT", "/labels/case-form", url.Values{caseFormField: {"box"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("a form that does not exist gives %d", rec.Code)
	}

	// A sticker that was printed before is no insert.
	ask(o, "POST", "/labels/pdf", url.Values{"select": {"unprinted"}, "kinds": {"cartridge case"}})
	o.has(page(t, o, ""), "Not printed yet · 2", "PDF for 2 inserts")
	ask(o, "POST", "/labels/pdf", url.Values{"select": {"unprinted"}, "kinds": {"insert"}})
	o.has(page(t, o, ""), "Not printed yet · 0")
	ask(o, "PUT", "/labels/case-form", url.Values{caseFormField: {"case"}})
	o.has(page(t, o, ""), `name="case_form" value="case" checked`, "Not printed yet · 0", "2 used on this sheet before")
}

// replacedOne is the sample data with T001 replaced by T012, so that it gets a sticker. It writes
// down for which tapes it was asked to lay out labels of each kind.
type replacedOne struct {
	*recorder
	asked map[label.Kind][]string
}

func newReplacedOne() *replacedOne {
	return &replacedOne{recorder: &recorder{App: fixture.Open(fixture.Everyday)}, asked: map[label.Kind][]string{}}
}

func (a *replacedOne) Tapes(ctx context.Context) ([]library.Tape, error) {
	all, err := a.recorder.Tapes(ctx)
	for i, t := range all {
		if t.ID == "T001" {
			all[i].Condition, all[i].Mark = library.Replaced, &library.Mark{State: library.MarkWaiting, Main: "T012", MainName: "PS5 Vol. 1–3"}
		}
	}
	return all, err
}

// LabelSheets lays out the stickers, which the sample data does not have, for the old tape.
func (a *replacedOne) LabelSheets(ctx context.Context, r printing.Request) ([]label.Sheet, error) {
	if r.Select == printing.Chosen {
		for _, kind := range r.Kinds {
			a.asked[kind] = r.Tapes
		}
	}
	if !slices.Equal(r.Kinds, []label.Kind{label.OldTape}) {
		return a.recorder.LabelSheets(ctx, r)
	}
	return layoutWith(label.OldTape, func(l *label.Layout) { l.NextFree = 1 }).Sheets([]label.Label{{Number: "T001", Generation: 5, Main: "T012", MainName: "PS5 Vol. 1–3"}})
}

// A choice of an old tape and another one has the stickers next to the other labels. Which tape gets
// which is up to the application.
func TestOldAndOtherTapes(t *testing.T) {
	a := newReplacedOne()
	h := site(a)
	html := page(t, h, "select=tapes&tapes=T001&tapes=T007")
	both := []string{"T001", "T007"}
	if want := map[label.Kind][]string{label.Cartridge: both, label.Insert: both, label.OldTape: both}; !reflect.DeepEqual(a.asked, want) {
		t.Errorf("the labels are for %v, want %v", a.asked, want)
	}
	golden.Check(t, "choice-old-and-other", templ.Raw(part.FindString(html)))
	for _, text := range []string{"PDF for 1 old tape sticker", `aria-label="Stickers for old tapes"`} {
		if !strings.Contains(html, text) {
			t.Errorf("the page does not have %s", text)
		}
	}
	rec := ask(h, "POST", "/labels/pdf", url.Values{"select": {"tapes"}, "tapes": both, "kinds": {"old_tape"}})
	want := printing.Request{Select: printing.Chosen, Tapes: both, Kinds: []label.Kind{label.OldTape}}
	if rec.Code != http.StatusOK || len(a.did) != 1 || !reflect.DeepEqual(a.did[0], want) {
		t.Errorf("the PDF of the stickers is %d, for %+v", rec.Code, a.did)
	}

	clear(a.asked)
	page(t, h, "select=tapes&tapes=T001")
	if want := map[label.Kind][]string{label.OldTape: {"T001"}}; !reflect.DeepEqual(a.asked, want) {
		t.Errorf("for an old tape alone, the labels are for %v, want %v", a.asked, want)
	}
}

// The sheet of the stickers has a form of its own while the library has an old tape.
func TestTheSheetOfTheStickers(t *testing.T) {
	if html := page(t, site(fixture.Open(fixture.Everyday)), ""); !strings.Contains(html, `<div id="labels-old-tape" hidden></div>`) || strings.Contains(html, `<form id="labels-old-tape"`) {
		t.Error("a library without an old tape has the sheet of the stickers")
	}
	a := newReplacedOne()
	h := site(a)
	if html := page(t, h, ""); !strings.Contains(html, `<form id="labels-old-tape" class="box box--raised" hx-put="/labels/layouts/old_tape"`) {
		t.Errorf("the page has no sheet of the stickers:\n%s", html)
	}
	values := form(layoutWith(label.OldTape, same))
	values.Set("shift_y_mm", "-1")
	rec := ask(h, "PUT", "/labels/layouts/old_tape", values)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `<form id="labels-old-tape"`) || len(a.did) != 1 || a.did[0].(label.Layout).ShiftY != -1 {
		t.Errorf("a change gives %d %.200s, and did %+v", rec.Code, rec.Body, a.did)
	}
	// Other sheets are sheets for stickers too.
	a.did = nil
	values.Set("stock", "plain")
	if rec := ask(h, "PUT", "/labels/layouts/old_tape", values); rec.Code != http.StatusOK || len(a.did) != 1 || a.did[0].(label.Layout).Kind != label.OldTape || a.did[0].(label.Layout).Rows != 16 {
		t.Errorf("other sheets give %d, and did %+v", rec.Code, a.did)
	}
	values.Set("stock", values.Get("stock_before"))
	values.Set("rows", "many")
	rec = ask(h, "PUT", "/labels/layouts/old_tape", values)
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.HasPrefix(body, `<form id="labels-old-tape"`) || !strings.Contains(body, `id="labels-old-tape-rows-error"`) || !strings.Contains(body, `value="many"`) {
		t.Errorf("a wrong field gives %d %.300s", rec.Code, body)
	}
}

// replaced lets a new tape T003 take the place of the full tapes T001 and T002, which then need
// stickers.
func (o *office) replaced() {
	o.Helper()
	used := tape.Usage{Capacity: 100, Free: 10}
	err := o.library.Change(o.Context(), func(tx *library.Tx) error {
		for _, id := range []string{"T001", "T002"} {
			if err := errors.Join(tx.Written(id, used), tx.Fill(id), tx.Complete(id)); err != nil {
				return err
			}
		}
		_, err1 := tx.Reserve(3, library.Target{Collection: "games", Volume: 2, Copy: 1, Instead: true, Moves: true, From: 1})
		begun, err2 := tx.Begin(3, tape.Tape{Cartridge: "C3", Generation: 6})
		_, err3 := tx.Formatted(3, tape.VolumeInfo{UUID: "U3", Barcode: begun.Barcode}, tape.Usage{Capacity: 200, Free: 190})
		return errors.Join(err1, err2, err3, tx.Written(begun.ID, used), tx.Complete(begun.ID), tx.TakePlace(begun.ID, false))
	})
	if err != nil {
		o.Fatal(err)
	}
}

// testPages returns the number of pages of the test print.
func (o *office) testPages() int {
	o.Helper()
	rec := ask(o, "POST", "/labels/test-print", nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		o.Fatalf("the test print is %d %.200s", rec.Code, rec.Body)
	}
	return bytes.Count(rec.Body.Bytes(), []byte("/Type /Page\n"))
}

// The test print has the sheet of the stickers while the page has its form. The stickers have no QR
// code, which is no reason for the warning that the labels get none.
func TestOldTapesWithTheRealApplication(t *testing.T) {
	o := newOffice(t, 2)
	if html, pages := page(t, o, ""), o.testPages(); strings.Contains(html, `<form id="labels-old-tape"`) || pages != 2 {
		t.Errorf("without an old tape, the page has the sheet of the stickers, or the test print has %d pages", pages)
	}
	o.replaced()
	for query, stickers := range map[string]string{"": "2 old tape stickers", "select=tapes&tapes=T001&tapes=T003": "1 old tape sticker", "select=all": "2 old tape stickers"} {
		html := page(t, o, query)
		o.has(html, `<form id="labels-old-tape"`, `aria-label="Stickers for old tapes"`, "PDF for "+stickers, "PDF for 1 pair")
		if strings.Contains(html, "get no QR code") {
			t.Errorf("?%s: the page says that the labels get no QR code", query)
		}
	}
	if pages := o.testPages(); pages != 3 {
		t.Errorf("the test print has %d pages, want 3", pages)
	}
}
