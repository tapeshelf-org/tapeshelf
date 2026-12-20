package collections

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// The section Exporter of the settings. Its two fields belong to the form, and Save stores
// them. What the exporter has said is a fragment in the form, because a write job asks it
// while somebody looks at the page.

const (
	fieldAddress = "exporter.address"
	fieldMinutes = "exporter.time_limit_minutes"
	// fieldNoExporter is what the button Remove sends with the form.
	fieldNoExporter = "no_exporter"
)

// ExporterVM is the section in the form.
type ExporterVM struct {
	Address, Minutes FieldVM
	Test             ui.Action
	Tested           TestedVM
	Said             SaidVM
	Remove           *ui.Action // nil without an exporter
}

// TestedVM is the answer to the button Test, or empty.
type TestedVM struct {
	ID, Text string
	Bad      bool
}

// SaidVM is what is known about the last question to an exporter. Without Update, there is no
// exporter and nothing to say.
type SaidVM struct {
	ID     string
	Asked  string // the first line
	Counts string // the second one
	// SummaryURL shows the entries. It is at the end of Counts.
	SummaryURL string
	Trouble    string // why no pictures are made
	Failed     string
	Problems   []string // what is wrong with parts of the answer
	Update     *ui.Action
}

// exporterValues returns the fields of the section as they are stored.
func exporterValues(v url.Values, c collection.Collection) {
	if c.Kind == collection.Snapshot && c.HasTape() {
		return
	}
	address, minutes := "", int(summary.DefaultTime/time.Minute)
	if e := c.Settings.Exporter; e != nil {
		address, minutes = e.Address, e.TimeLimit
	}
	v.Set(fieldAddress, address)
	v.Set(fieldMinutes, strconv.Itoa(minutes))
}

// exporterChanges reads the two fields. It is nil if the user has changed none of them. An
// empty address is no exporter.
func exporterChanges(v url.Values) *collection.ExporterChanges {
	same := func(field string) bool { return v.Has(wasPrefix+field) && v.Get(wasPrefix+field) == v.Get(field) }
	address := strings.TrimSpace(v.Get(fieldAddress))
	switch {
	case !v.Has(fieldAddress), same(fieldAddress) && (address == "" || same(fieldMinutes)):
		return nil
	case address == "":
		return &collection.ExporterChanges{Remove: true}
	}
	return &collection.ExporterChanges{Address: &address, TimeLimit: number[int](v, fieldMinutes)}
}

func newExporter(idPrefix string, v url.Values, s describing.Summary, wrong problem, now time.Time) ExporterVM {
	id := s.Collection
	vm := ExporterVM{
		Address: FieldVM{
			ID: idPrefix + "-exporter-address", Name: fieldAddress, Label: copy.ExporterAddress, Value: valueOf(v, fieldAddress),
			Error: wrong.in(fieldAddress, copy.ExporterAddress),
		},
		Minutes: FieldVM{
			ID: idPrefix + "-exporter-minutes", Name: fieldMinutes, Label: copy.ExporterWait, Value: valueOf(v, fieldMinutes),
			Error: wrong.in(fieldMinutes, copy.ExporterWait),
		},
		Tested: TestedVM{ID: sse.ID(testedID, id)},
		Said:   newSaid(s, now),
	}
	minutes := []int64{1, 5, 10, 30, 60}
	if n, err := strconv.ParseInt(vm.Minutes.Value, 10, 64); err == nil && n > 0 && !slices.Contains(minutes, n) {
		minutes = append(minutes, n)
		slices.Sort(minutes)
	}
	for _, n := range minutes {
		value := strconv.FormatInt(n, 10)
		vm.Minutes.Options = append(vm.Minutes.Options, OptionVM{value, copy.ExporterMinutes(value, n == 1), value == vm.Minutes.Value})
	}
	vm.Test = ui.Action{Label: copy.ExporterTest, URL: routes.CollectionSummaryTest(id), Target: "#" + vm.Tested.ID, Size: ui.Size36}
	if s.Exporter != nil {
		vm.Remove = &ui.Action{
			Label: copy.ExporterRemove, URL: routes.Collection(id), Method: "PATCH", Name: fieldNoExporter, Value: "true", Target: "#" + idPrefix,
			Size: ui.Size36, Confirm: copy.ExporterRemoveAsk(s.Exporter.Address),
		}
	}
	return vm
}

// shownProblems is how many the page has. The API has more.
const shownProblems = 5

func newSaid(s describing.Summary, now time.Time) SaidVM {
	vm := SaidVM{ID: sse.ID(saidID, s.Collection)}
	if s.Exporter == nil {
		return vm
	}
	vm.Update = &ui.Action{Label: copy.ExporterUpdate, URL: routes.CollectionSummaryUpdate(s.Collection), Target: "#" + vm.ID, Size: ui.Size36}
	last := s.Last
	good := last != nil && last.Run != 0
	if good {
		vm.Asked = copy.ExporterAsked(format.DateTime(last.At, now), last.Reason == summary.ForUpdate, format.Duration(last.Took))
		one, many := last.Called()
		entries := format.CountOf(last.Entries, one, many)
		counts := []string{copy.ExporterCounts(entries, format.Count(last.Pictures))}
		if last.Kept > 0 {
			counts = append(counts, copy.ExporterKept(format.Count(last.Kept)))
		}
		if last.ItemsWithout > 0 {
			counts = append(counts, copy.ExporterItemsWithout(format.Count(last.ItemsWithout), last.ItemsWithout == 1))
		}
		if last.WithoutPath > 0 {
			counts = append(counts, copy.ExporterWithoutPath(format.Count(last.WithoutPath), last.WithoutPath == 1))
		}
		if last.LeftOut > 0 {
			counts = append(counts, copy.ExporterLeftOut(format.Count(last.LeftOut), last.LeftOut == 1))
		}
		if n := s.PicturesLeftOut(); n > 0 {
			counts = append(counts, copy.ExporterPicturesLeftOut(format.Count(n), n == 1))
		}
		if p := s.Pictures; p != nil {
			if p.Missing > 0 {
				counts = append(counts, copy.ExporterPicturesMissing(format.Count(p.Missing), p.Missing == 1))
			}
			if p.Waiting > 0 {
				waits := copy.ExporterPicturesWaiting(format.Count(p.Waiting), p.Waiting == 1)
				if p.Trouble == "" {
					counts = append(counts, waits)
				} else {
					vm.Trouble = waits + ". " + p.Trouble
				}
			}
		}
		vm.Counts, vm.SummaryURL = strings.Join(counts, " · "), routes.CollectionSummary(s.Collection)
		problems, more := s.Problems()
		shown := min(len(problems), shownProblems)
		for _, p := range problems[:shown] {
			vm.Problems = append(vm.Problems, p.String())
		}
		if more += int64(len(problems) - shown); more > 0 {
			vm.Problems = append(vm.Problems, copy.ExporterMoreProblems(format.Count(more)))
		}
	}
	if last != nil && last.Failure != nil {
		f := last.Failure
		stays := copy.ExporterNoSummary
		if good {
			stays = copy.ExporterStays
		}
		vm.Failed = copy.ExporterFailed(format.DateTime(f.At, now), f.Reason == summary.ForUpdate, f.Message) + " " + stays
	}
	switch r := s.Running; {
	case r != nil:
		vm.Update.Busy = true
		minutes := int64(r.Limit / time.Minute)
		vm.Asked = copy.ExporterAsking(format.DateTime(r.Since, now), copy.ExporterMinutes(format.Count(minutes), minutes == 1))
		vm.Failed = "" // it says nothing about this run
	case last == nil:
		vm.Asked = copy.ExporterNever
	}
	return vm
}

func (h *SettingsHandler) said(ctx context.Context, id string) (templ.Component, error) {
	s, err := h.app.Summary(ctx, id)
	if err != nil {
		return nil, err
	}
	return Said(newSaid(*s, h.now())), nil
}

// UpdateSummary asks the exporter now. The fragment says how that ends.
func (h *SettingsHandler) UpdateSummary(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := h.app.UpdateSummary(r.Context(), id)
	h.live.Answer(w, r, sse.ID(saidID, id), err)
}

// TestExporter asks who answers at the address in the form, which may not be saved yet.
func (h *SettingsHandler) TestExporter(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fragment := sse.ID(testedID, id)
	t, err := h.app.TestExporter(r.Context(), id, new(r.FormValue(fieldAddress)))
	if err != nil {
		if f := app.Explain(err); f.Details["field"] == "address" {
			wrong := problem{"address", f.Message}
			err = fault.New(f.Code, "%s", wrong.in("address", copy.ExporterAddress))
		}
		h.live.Answer(w, r, fragment, err)
		return
	}
	vm := TestedVM{ID: fragment, Text: t.Detail, Bad: !t.OK}
	if t.OK {
		vm.Text = copy.ExporterAnswered(t.Exporter, t.Version)
	}
	h.render.OK(w, r, Tested(vm))
}

// untested is the place for the answer to Test before there is one.
func (h *SettingsHandler) untested(_ context.Context, id string) (templ.Component, error) {
	return Tested(TestedVM{ID: sse.ID(testedID, id)}), nil
}
