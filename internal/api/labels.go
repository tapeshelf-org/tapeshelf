package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
)

// LabelLayout is the layout of label sheets in JSON. It has the fields of
// label.Layout in the same order, so that one can be converted to the other.
type LabelLayout struct {
	Kind     label.Kind `json:"kind"`
	Width    float64    `json:"width_mm"`
	Height   float64    `json:"height_mm"`
	Columns  int        `json:"columns"`
	Rows     int        `json:"rows"`
	Top      float64    `json:"top_mm"`
	Left     float64    `json:"left_mm"`
	GapX     float64    `json:"gap_x_mm"`
	GapY     float64    `json:"gap_y_mm"`
	ShiftX   float64    `json:"shift_x_mm"`
	ShiftY   float64    `json:"shift_y_mm"`
	Barcode  bool       `json:"barcode"`
	NextFree int        `json:"next_free"`
	Spine    float64    `json:"spine_mm"`
	SpineUp  bool       `json:"spine_up"`
	Version  int64      `json:"version"`
}

// LabelSheet is a sheet of labels in JSON.
type LabelSheet struct {
	Layout LabelLayout `json:"layout"`
	Cells  []LabelCell `json:"cells"`
}

// LabelCell is a label of a sheet in JSON.
type LabelCell struct {
	Index int             `json:"index"`
	State label.CellState `json:"state"`
	Tape  string          `json:"tape"`
	Lines []string        `json:"lines"`
	URL   string          `json:"url"`
}

// LabelRequest says which labels to print, in JSON.
type LabelRequest struct {
	Select  printing.Selection `json:"select"`
	Tapes   []string           `json:"tapes"`
	Count   int                `json:"count"`
	Kinds   []label.Kind       `json:"kinds"`
	StartAt map[label.Kind]int `json:"start_at"`
}

func toLabelSheet(s label.Sheet) LabelSheet {
	return LabelSheet{Layout: LabelLayout(s.Layout), Cells: each(s.Cells, func(c label.Cell) LabelCell {
		return LabelCell{Index: c.Index, State: c.State, Tape: c.Tape, Lines: each(c.Lines, same), URL: c.URL}
	})}
}

func (a *API) getLabelLayout(r *http.Request) (*response, error) {
	l, err := a.app.LabelLayout(r.Context(), label.Kind(r.PathValue("kind")))
	if err != nil {
		return nil, err
	}
	return ok(LabelLayout(l))
}

func (a *API) setLabelLayout(r *http.Request) (*response, error) {
	kind := label.Kind(r.PathValue("kind"))
	// A shift that somebody has forgotten must not become 0.
	required := []string{"version", "width_mm", "height_mm", "shift_x_mm", "shift_y_mm"}
	if kind == label.Insert {
		required = append(required, "spine_mm", "spine_up") // everything else follows from the size
	} else {
		required = append(required, "columns", "rows", "top_mm", "left_mm", "gap_x_mm", "gap_y_mm", "barcode", "next_free")
	}
	if err := readAllFields(r, required...); err != nil {
		return nil, err
	}
	body := LabelLayout{Kind: kind}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	if body.Kind != kind {
		return nil, fault.Invalid("kind", "is not the one in the address.")
	}
	l, err := a.app.SetLabelLayout(r.Context(), label.Layout(body))
	if err != nil {
		return nil, err
	}
	return ok(LabelLayout(l))
}

// labelCaseForm is which labels the user wants on the cases, in JSON.
type labelCaseForm struct {
	Form label.Kind `json:"form"`
}

func (a *API) getLabelCaseForm(r *http.Request) (*response, error) {
	form, err := a.app.LabelCaseForm(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(labelCaseForm{form})
}

func (a *API) setLabelCaseForm(r *http.Request) (*response, error) {
	var body labelCaseForm
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	if err := a.app.SetLabelCaseForm(r.Context(), body.Form); err != nil {
		return nil, err
	}
	return ok(body)
}

// readAllFields returns an error when a field is missing or null in the body, and
// leaves the body for readBody.
func readAllFields(r *http.Request, names ...string) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(content))
	var fields map[string]json.RawMessage
	if len(bytes.TrimSpace(content)) > 0 && json.Unmarshal(content, &fields) != nil {
		return nil // readBody says what is wrong
	}
	for _, name := range names {
		if value, there := fields[name]; !there || string(value) == "null" {
			return fault.Invalid(name, "is required.")
		}
	}
	return nil
}

func (a *API) labelSheets(r *http.Request) (*response, error) {
	var body LabelRequest
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	sheets, err := a.app.LabelSheets(r.Context(), printing.Request(body))
	if err != nil {
		return nil, err
	}
	return ok(each(sheets, toLabelSheet))
}

func (a *API) labelPDF(r *http.Request) (*response, error) {
	var body LabelRequest
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	document, err := a.app.PrintLabels(r.Context(), printing.Request(body))
	if err != nil {
		return nil, err
	}
	return file("application/pdf", document)
}

func (a *API) labelTestPrint(r *http.Request) (*response, error) {
	var body struct {
		Kind label.Kind `json:"kind"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	document, err := a.app.LabelTestPrint(r.Context(), body.Kind)
	if err != nil {
		return nil, err
	}
	return file("application/pdf", document)
}
