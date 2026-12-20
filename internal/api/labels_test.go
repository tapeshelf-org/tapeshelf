package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const (
	layoutsURL   = "/api/v1/labels/layouts"
	sheetURL     = "/api/v1/labels/sheet"
	pdfURL       = "/api/v1/labels/pdf"
	testPrintURL = "/api/v1/labels/test-print"
)

// newLabelClient returns a client for a library with the tapes T001 to T00n of the
// collection games.
func newLabelClient(t *testing.T, n int) *client {
	t.Helper()
	c := newClient(t, app.Versions{})
	if rec := c.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive","label_name":"Retro Games"}`); rec.Code != 201 {
		t.Fatalf("no collection: %s", rec.Body)
	}
	l := library.New(c.store, events.New(), openSettings(t, c.store))
	err := l.Change(t.Context(), func(t *library.Tx) error {
		for job := int64(1); job <= int64(n); job++ {
			_, err1 := t.Reserve(job, library.Target{Collection: "games", Copy: 1})
			begun, err2 := t.Begin(job, tape.Tape{Cartridge: fmt.Sprint("C", job), Generation: 5})
			_, err3 := t.Formatted(job, tape.VolumeInfo{UUID: fmt.Sprint("U", job), Barcode: begun.Barcode}, tape.Usage{Capacity: 100, Free: 90})
			if err := errors.Join(err1, err2, err3); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// labels writes the answer of a preview as "cartridge 1:T001 2:T002, case 1:T001".
func (c *client) labels(body string) string {
	c.t.Helper()
	rec := c.call("POST", sheetURL, body)
	var sheets []LabelSheet
	if err := json.Unmarshal(rec.Body.Bytes(), &sheets); err != nil || rec.Code != 200 {
		c.t.Fatalf("POST %s %s = %d %s", sheetURL, body, rec.Code, rec.Body)
	}
	var all []string
	for _, s := range sheets {
		text := string(s.Layout.Kind)
		for _, cell := range s.Cells {
			if cell.State == "now" {
				text += fmt.Sprintf(" %d:%s", cell.Index, cell.Tape)
			}
		}
		all = append(all, text)
	}
	return strings.Join(all, ", ")
}

func (c *client) pdf(url, body string, headers ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	rec := c.call("POST", url, body, headers...)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(rec.Body.Bytes(), []byte("%PDF-")) {
		c.t.Fatalf("POST %s %s = %d %.200s, want a PDF", url, body, rec.Code, rec.Body)
	}
	return rec
}

const cartridgeLayout = `{"kind":"cartridge","width_mm":70,"height_mm":16.9,"columns":3,"rows":17,"top_mm":4.85,"left_mm":0,"gap_x_mm":0,"gap_y_mm":0,` +
	`"shift_x_mm":0,"shift_y_mm":0,"barcode":false,"next_free":1,"spine_mm":0,"spine_up":false,"version":1}`

func TestLabelLayouts(t *testing.T) {
	t.Parallel()
	c := newLabelClient(t, 0)
	url := layoutsURL + "/cartridge"
	c.want(200, cartridgeLayout, "GET", url, "")
	c.want(200, `{"kind":"case","width_mm":99.1,"height_mm":67.7,"columns":2,"rows":4,"top_mm":13.1,"left_mm":4.65,"gap_x_mm":2.5,"gap_y_mm":0,`+
		`"shift_x_mm":0,"shift_y_mm":0,"barcode":false,"next_free":1,"spine_mm":0,"spine_up":false,"version":1}`, "GET", layoutsURL+"/case", "")

	// "Start at label 5" and a printer that prints too far to the left.
	changed := strings.NewReplacer(`"next_free":1`, `"next_free":5`, `"shift_x_mm":0`, `"shift_x_mm":0.3`).Replace(cartridgeLayout)
	stored := strings.Replace(changed, `"version":1`, `"version":2`, 1)
	c.want(200, stored, "PUT", url, changed)
	c.want(200, stored, "GET", url, "")
	if details := c.wantError(409, "conflict", "PUT", url, changed); details["version"] != 2.0 {
		t.Errorf("the details of a stale version are %v", details)
	}
	if got := c.labels(`{"select":"next_blank","count":1,"kinds":["cartridge"]}`); got != "cartridge 5:T001" {
		t.Errorf("the preview is %s, want label 5", got)
	}

	for body, field := range map[string]string{
		"": "version", "{}": "version", "null": "", "[": "",
		strings.Replace(stored, `"shift_x_mm":0.3,`, "", 1):                 "shift_x_mm",
		strings.Replace(stored, `"shift_x_mm":0.3`, `"shift_x_mm":null`, 1): "shift_x_mm",
		strings.Replace(stored, `"cartridge"`, `"case"`, 1):                 "kind",
		strings.Replace(stored, `"width_mm":70`, `"width_mm":80`, 1):        "width_mm",
		strings.Replace(stored, `"next_free":5`, `"next_free":52`, 1):       "next_free",
		strings.Replace(stored, `"rows"`, `"lines"`, 1):                     "rows",
		strings.Replace(stored, `{`, `{"shows":"all",`, 1):                  "shows",
	} {
		details := c.wantError(400, "bad_request", "PUT", url, body)
		if field != "" && details["field"] != field {
			t.Errorf("PUT %s names the field %v, want %s", body, details["field"], field)
		}
	}
	c.wantError(404, "not_found", "GET", layoutsURL+"/box", "")
	c.wantError(404, "not_found", "PUT", layoutsURL+"/box", strings.Replace(stored, `"cartridge"`, `"box"`, 1))
	c.want(200, stored, "GET", url, "")
}

func TestInsertsForCases(t *testing.T) {
	t.Parallel()
	c := newLabelClient(t, 2)
	const url, formURL = layoutsURL + "/insert", "/api/v1/labels/case-form"
	const insert = `{"kind":"insert","width_mm":225,"height_mm":108,"columns":1,"rows":1,"top_mm":51,"left_mm":36,"gap_x_mm":0,"gap_y_mm":0,` +
		`"shift_x_mm":0,"shift_y_mm":0,"barcode":false,"next_free":1,"spine_mm":22,"spine_up":false,"version":1}`
	c.want(200, insert, "GET", url, "")
	const mine = `{"width_mm":230,"height_mm":110,"spine_mm":25,"spine_up":true,"shift_x_mm":0.5,"shift_y_mm":0,"version":1}`
	changed := strings.NewReplacer(`:225`, `:230`, `:108`, `:110`, `:51`, `:50`, `:36`, `:33.5`, `:22`, `:25`, `"shift_x_mm":0`, `"shift_x_mm":0.5`,
		`up":false`, `up":true`, `"version":1`, `"version":2`).Replace(insert)
	c.want(200, changed, "PUT", url, mine)
	c.want(200, changed, "GET", url, "")
	for body, field := range map[string]string{
		strings.Replace(mine, `"spine_mm":25,`, "", 1):               "spine_mm",
		strings.Replace(mine, `"spine_up":true,`, "", 1):             "spine_up",
		strings.Replace(mine, `"width_mm":230`, `"width_mm":300`, 1): "width_mm",
	} {
		if details := c.wantError(400, "bad_request", "PUT", url, body); details["field"] != field {
			t.Errorf("PUT %s names the field %v, want %s", body, details["field"], field)
		}
	}

	pages := func(body string) int {
		t.Helper()
		return bytes.Count(c.pdf(testPrintURL, body).Body.Bytes(), []byte("/Type /Page\n"))
	}
	landscape := func(body string) bool {
		t.Helper()
		return bytes.Contains(c.pdf(testPrintURL, body).Body.Bytes(), []byte("/MediaBox [ 0 0 841.89 595.28 ]"))
	}
	c.want(200, `{"form":"case"}`, "GET", formURL, "")
	if pages(`{}`) != 2 || landscape(`{}`) {
		t.Error("the test print is not for stickers")
	}
	c.want(200, `{"form":"insert"}`, "PUT", formURL, `{"form":"insert"}`)
	c.want(200, `{"form":"insert"}`, "GET", formURL, "")
	if pages(`{}`) != 2 || !landscape(`{}`) || landscape(`{"kind":"case"}`) {
		t.Error("the test print is not for inserts")
	}
	for _, body := range []string{"", "{}", `{"form":"cartridge"}`} {
		c.wantError(400, "bad_request", "PUT", formURL, body)
	}

	const pairs = `{"select":"unprinted","kinds":["cartridge","insert"]}`
	if got := c.labels(pairs); got != "cartridge 1:T001 2:T002, insert 1:T001, insert 1:T002" {
		t.Errorf("not printed yet: %s", got)
	}
	c.pdf(pdfURL, pairs)
	c.wantError(409, "conflict", "POST", pdfURL, pairs)
	c.caller = withScope(access.Read)
	c.want(200, `{"form":"insert"}`, "GET", formURL, "")
	c.wantError(403, "forbidden_scope", "PUT", formURL, `{"form":"case"}`)
}

func TestPrintLabels(t *testing.T) {
	t.Parallel()
	c := newLabelClient(t, 3)
	const pairs = `{"select":"unprinted","kinds":["cartridge","case"]}`
	if got := c.labels(`{"select":"tapes","tapes":["T002","T001"],"kinds":["case"],"start_at":{"case":7}}`); got != "case 7:T002 8:T001" {
		t.Errorf("chosen tapes: %s", got)
	}
	rec := c.call("POST", sheetURL, `{"select":"tapes","tapes":["T002"],"kinds":["case"],"start_at":{"case":2}}`)
	if want := `"cells":[{"index":1,"state":"used","tape":"","lines":[],"url":""},{"index":2,"state":"now","tape":"T002",` +
		`"lines":["Retro Games","T002","Vol. 2 · LTO-5"],"url":""},{"index":3,"state":"free",`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("the sheet is %s, want in it\n%s", rec.Body, want)
	}
	printed := func(want bool) {
		t.Helper()
		if body := c.call("GET", tapesURL+"/T003", "").Body.String(); !strings.Contains(body, fmt.Sprintf(`"label_printed":%t`, want)) {
			t.Errorf("T003 is %s, want label_printed %t", body, want)
		}
	}

	// Neither a test print nor a preview changes anything.
	both, cartridge := c.pdf(testPrintURL, `{}`), c.pdf(testPrintURL, `{"kind":"cartridge"}`)
	if a, b := bytes.Count(both.Body.Bytes(), []byte("/Type /Page\n")), bytes.Count(cartridge.Body.Bytes(), []byte("/Type /Page\n")); a != 2 || b != 1 {
		t.Errorf("the test prints have %d and %d pages, want 2 and 1", a, b)
	}
	c.wantError(404, "not_found", "POST", testPrintURL, `{"kind":"box"}`)
	printed(false)
	c.want(200, cartridgeLayout, "GET", layoutsURL+"/cartridge", "")
	if got := c.labels(pairs); got != "cartridge 1:T001 2:T002 3:T003, case 1:T001 2:T002 3:T003" {
		t.Errorf("not printed yet: %s", got)
	}

	// The client loses the answer and asks again.
	first := c.pdf(pdfURL, pairs, "Idempotency-Key", "k1")
	again := c.pdf(pdfURL, pairs, "Idempotency-Key", "k1")
	if !bytes.Equal(first.Body.Bytes(), again.Body.Bytes()) || again.Header().Get("Idempotency-Replayed") != "true" {
		t.Error("the second answer for one key is another one")
	}
	printed(true)
	c.want(200, strings.NewReplacer(`"next_free":1`, `"next_free":4`, `"version":1`, `"version":2`).Replace(cartridgeLayout), "GET", layoutsURL+"/cartridge", "")
	c.wantError(409, "conflict", "POST", pdfURL, pairs, "Idempotency-Key", "k2")

	if got := c.labels(`{"select":"all","kinds":["cartridge"]}`); got != "cartridge 4:T001 5:T002 6:T003" {
		t.Errorf("all: %s", got)
	}
	c.pdf(pdfURL, `{"select":"next_blank","count":6,"kinds":["case"]}`)
	if got := c.labels(`{"select":"all","kinds":["case"]}`); got != "case 2:T001 3:T002 4:T003" {
		t.Errorf("on the next sheet: %s", got)
	}

	for body, field := range map[string]string{
		"": "select", `{"select":"all"}`: "kinds", `{"select":"all","kinds":["cartridge"],"start_at":{"cartridge":52}}`: "start_at.cartridge",
		fmt.Sprintf(`{"select":"next_blank","count":%d,"kinds":["case"]}`, printing.MaxTapes+1): "count",
	} {
		for _, url := range []string{sheetURL, pdfURL} {
			if details := c.wantError(400, "bad_request", "POST", url, body); details["field"] != field {
				t.Errorf("POST %s %s names the field %v, want %s", url, body, details["field"], field)
			}
		}
	}
	c.wantError(404, "not_found", "POST", pdfURL, `{"select":"tapes","tapes":["T009"],"kinds":["case"]}`)
}

// The keys keep answers up to 1 MB, which must be enough for every PDF.
func TestALargePDFIsRepeated(t *testing.T) {
	t.Parallel()
	c := newLabelClient(t, 0)
	body := fmt.Sprintf(`{"select":"next_blank","count":%d,"kinds":["cartridge","case"]}`, printing.MaxTapes)
	c.pdf(pdfURL, body, "Idempotency-Key", "k1")
	if again := c.pdf(pdfURL, body, "Idempotency-Key", "k1"); again.Header().Get("Idempotency-Replayed") != "true" {
		t.Error("the PDF was made twice")
	}
}

func TestScopesOfLabels(t *testing.T) {
	t.Parallel()
	c := newLabelClient(t, 1)
	const body = `{"select":"all","kinds":["case"]}`
	c.caller = withScope(access.Read)
	c.want(200, cartridgeLayout, "GET", layoutsURL+"/cartridge", "")
	c.labels(body)
	c.pdf(testPrintURL, "")
	c.caller = withScope(access.Queue)
	c.wantError(403, "forbidden_scope", "PUT", layoutsURL+"/cartridge", cartridgeLayout)
	c.wantError(403, "forbidden_scope", "POST", pdfURL, body)
	c.caller = withScope(access.Manage)
	c.want(200, cartridgeLayout, "PUT", layoutsURL+"/cartridge", cartridgeLayout)
	c.pdf(pdfURL, body)
}
