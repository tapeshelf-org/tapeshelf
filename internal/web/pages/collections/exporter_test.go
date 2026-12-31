package collections

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func (a *recorder) Summary(ctx context.Context, id string) (*describing.Summary, error) {
	s, err := a.App.Summary(ctx, id)
	if err == nil && a.summary != nil {
		a.summary(s)
	}
	return s, err
}

func (a *recorder) UpdateSummary(_ context.Context, id string) (*describing.Summary, error) {
	a.did = append(a.did, "ask "+id)
	return nil, a.err
}

func (a *recorder) TestExporter(_ context.Context, id string, address *string) (*describing.Tested, error) {
	a.did = append(a.did, "test "+*address+" for "+id)
	return a.tested, a.err
}

func TestWhatTheExporterSaid(t *testing.T) {
	h := settingsHandler(newRecorder())
	failure := &catalog.SummaryFailure{
		At: golden.Now.Add(-24 * time.Minute), Reason: summary.ForWrite, Took: 10 * time.Minute, Message: "No answer from the exporter romm after 10 minutes.",
	}
	for name, change := range map[string]func(s *describing.Summary){
		"good":  func(*describing.Summary) {},
		"none":  func(s *describing.Summary) { s.Exporter = nil },
		"never": func(s *describing.Summary) { s.Last = nil },
		"running": func(s *describing.Summary) {
			s.Last.Failure = failure
			s.Running = &describing.Running{Since: golden.Now.Add(-time.Minute), Reason: summary.ForUpdate, Limit: 10 * time.Minute}
		},
		"failed":       func(s *describing.Summary) { s.Last.Failure = failure },
		"failed-first": func(s *describing.Summary) { s.Last = &catalog.Summary{Failure: failure} },
		"problems": func(s *describing.Summary) {
			s.Last.Reason, s.Last.Entries, s.Last.Kept, s.Last.WithoutPath, s.Last.LeftOut, s.Last.ItemsWithout = summary.ForWrite, 1, 12, 1, 7, 1
			s.Last.ProblemCount = 7
			for line := range 6 {
				s.Last.Problems = append(s.Last.Problems, summary.Problem{Line: line + 2, Reason: "year is not a whole number"})
			}
		},
		"pictures": func(s *describing.Summary) {
			s.Last.PicturesLeftOut, s.Last.ProblemCount = 1, 1
			s.Last.Problems = []summary.Problem{{Line: 3, Reason: "its picture is not in the bundle"}}
			s.Pictures = &describing.PictureState{Ready: 1500, Waiting: 1200, LeftOut: 1, Missing: 1, Reasons: []summary.Problem{{File: "pictures/12.png", Reason: "the program crashed"}}}
		},
		"no-program": func(s *describing.Summary) {
			s.Pictures = &describing.PictureState{Waiting: 1716, Trouble: "The program that makes them, vipsthumbnail, is missing or does not work. The log of tapeshelf says more."}
		},
	} {
		s, err := newRecorder().App.Summary(t.Context(), "retro-games")
		if err != nil {
			t.Fatal(err)
		}
		change(s)
		golden.Check(t, "exporter-"+name, Said(newSaid(*s, golden.Now)))
	}
	if _, err := h.said(t.Context(), "none"); err == nil {
		t.Error("a collection that does not exist has a summary")
	}
}

func TestSaveExporter(t *testing.T) {
	for name, tt := range map[string]struct {
		collection string
		typed      url.Values
		want       *collection.ExporterChanges
	}{
		"nothing":  {"retro-games", nil, nil},
		"none":     {"ps4", url.Values{fieldMinutes: {"30"}}, nil},
		"new":      {"ps4", url.Values{fieldAddress: {" http://films:8080 "}}, &collection.ExporterChanges{Address: new("http://films:8080"), TimeLimit: new(10)}},
		"minutes":  {"retro-games", url.Values{fieldMinutes: {"30"}}, &collection.ExporterChanges{Address: new("http://romm-exporter:8080"), TimeLimit: new(30)}},
		"empty":    {"retro-games", url.Values{fieldAddress: {" "}}, &collection.ExporterChanges{Remove: true}},
		"snapshot": {"projects-docs", url.Values{fieldAddress: {"http://films:8080"}}, nil},
	} {
		a := newRecorder()
		h := settingsHandler(a)
		form := fieldsOf(t, settingsPage(t, a, tt.collection), sse.ID(settingsID, tt.collection))
		for field, value := range tt.typed {
			form[field] = value
		}
		if rec := save(h, tt.collection, form); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		got := a.set.Exporter
		if (got == nil) != (tt.want == nil) || got != nil && (got.Remove != tt.want.Remove || !same(got.Address, tt.want.Address) || !same(got.TimeLimit, tt.want.TimeLimit)) {
			t.Errorf("%s: the changes are %+v, want %+v", name, got, tt.want)
		}
	}

	a := newRecorder()
	h := settingsHandler(a)
	form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)
	a.err = fault.Invalid(fieldAddress, "must begin with http:// or https://.")
	form.Set(fieldAddress, "romm:8080")
	body := save(h, "retro-games", form).Body.String()
	if !strings.Contains(body, `<a href="#`+retroForm+`-exporter-address">Address must begin with http:// or https://.`) || !strings.Contains(body, `value="romm:8080"`) {
		t.Errorf("a wrong address gives %s", body)
	}
}

func same[T comparable](a, b *T) bool { return a == b || a != nil && b != nil && *a == *b }

// Remove changes nothing but the exporter, and what was typed elsewhere stays.
func TestRemoveExporter(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	form := fieldsOf(t, settingsPage(t, a, "retro-games"), retroForm)
	form.Set(fieldLabelName, "Mine")
	form.Set(fieldAddress, "http://other:1")
	form.Set(fieldNoExporter, "true")
	form.Set(fieldVersion, "3") // something else has changed since
	a.change = func(c *collection.Collection) {
		if len(a.did) > 0 {
			c.Settings.Exporter = nil
		}
	}
	a.summary = func(s *describing.Summary) {
		if len(a.did) > 0 {
			s.Exporter = nil
		}
	}
	rec := save(h, "retro-games", form)
	body := rec.Body.String()
	if set := a.set; a.version != 7 || set.Exporter == nil || !set.Exporter.Remove || set.LabelName != nil || set.Name != nil {
		t.Errorf("with version %d, the changes are %+v", a.version, set)
	}
	if rec.Code != 200 || !strings.Contains(body, copy.ExporterRemoved) || !strings.Contains(body, `value="Mine"`) || !strings.Contains(body, " data-unsaved") ||
		!strings.Contains(body, `name="exporter.address" value=""`) || strings.Contains(body, copy.ExporterRemove) {
		t.Errorf("%d %s", rec.Code, body)
	}

	// The question was about another exporter.
	a = newRecorder()
	a.change = func(c *collection.Collection) {
		if c.Settings.Exporter != nil {
			c.Settings.Exporter = &collection.ExporterSettings{Address: "http://new:1", TimeLimit: 10}
		}
	}
	a.err = fault.New(fault.Conflict, "The collection has changed.")
	save(settingsHandler(a), "retro-games", form)
	if a.version != 3 {
		t.Errorf("another exporter is removed with version %d", a.version)
	}
}

func TestTestAndUpdate(t *testing.T) {
	a := newRecorder()
	h := settingsHandler(a)
	press := func(address string) string {
		return ask(h.TestExporter, "POST", "/collections/{id}/summary/test", "/collections/retro-games/summary/test", url.Values{fieldAddress: {address}}).Body.String()
	}
	a.tested = &describing.Tested{OK: true, About: summary.About{Exporter: "romm", Version: "0.1"}}
	golden.Check(t, "exporter-answers", templ.Raw(press("http://romm:1")))
	a.tested = &describing.Tested{Detail: "Nothing answers at this port."}
	golden.Check(t, "exporter-silent", templ.Raw(press("http://romm:2")))
	a.err = fault.Invalid("address", "must begin with http:// or https://.")
	if got := press("romm"); !strings.Contains(got, ">Address must begin with") {
		t.Errorf("with a wrong address: %s", got)
	}
	a.err = nil
	body := ask(h.UpdateSummary, "POST", "/collections/{id}/summary/update", "/collections/retro-games/summary/update", nil).Body.String()
	if !strings.HasPrefix(body, `<div id="`+sse.ID(saidID, "retro-games")+`"`) {
		t.Errorf("Update now answers %s", body)
	}
	if want := "test http://romm:1 for retro-games, test http://romm:2 for retro-games, test romm for retro-games, ask retro-games"; strings.Join(a.did, ", ") != want {
		t.Errorf("did %q", a.did)
	}
}
