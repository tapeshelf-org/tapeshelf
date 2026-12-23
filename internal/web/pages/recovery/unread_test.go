package recovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// unread is an app in which files are left only where the last check could not read them.
type unread struct {
	*fake
	asked []string
}

func (u *unread) UnreadForRebuild(_ context.Context, id string, gone bool) ([]rebuilding.Unread, error) {
	u.asked = append(u.asked, fmt.Sprintf("%s, gone %t", id, gone))
	return []rebuilding.Unread{{Tape: library.Tape{ID: "T101"}, Files: 3}}, nil
}

func htmlOf(t *testing.T, c templ.Component) string {
	t.Helper()
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := c.Render(r.Context(), w); err != nil {
			t.Error(err)
		}
	})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	return rec.Body.String()
}

func TestUnread(t *testing.T) {
	const button = `hx-action="/tapes/T101/check"`
	for i, tt := range []struct {
		name   string
		unread rebuilding.Unread
		change []func(*app.RecoveryPlan)
		has    []string
		hasNot []string
	}{
		{"unread", rebuilding.Unread{Files: 3, Without: "T001"}, nil, []string{
			"Without T001, 3 files are left only on T101", "They could not be read there the last time, so the job does not ask for T101 because of them. Check T101 first: another try often succeeds, and then the job takes them from there.", button, "Add a check to the queue",
		}, []string{"needs T101 now"}},
		{"unread, one file", rebuilding.Unread{Files: 1}, nil, []string{"1 file is left only on T101", "It could not be read there the last time", "because of it.", button}, []string{"Without T001, 1 file"}},
		{"unread, in a job", rebuilding.Unread{Files: 3, Job: 58}, nil, []string{"Job #58 needs T101 now.", "See the job"}, []string{button}},
		{"unread, being rebuilt", rebuilding.Unread{Files: 3}, []func(*app.RecoveryPlan){rebuilds}, nil, []string{"left only on T101", button}},
	} {
		d := of(t, fixture.Everyday, "T001", append([]func(*app.RecoveryPlan){is(library.Lost)}, tt.change...)...)
		tt.unread.Tape.ID = "T101"
		d.unread = []rebuilding.Unread{tt.unread}
		if i == 0 {
			golden.Check(t, "lost-unread", Lost(newLost(d, golden.Now)))
			golden.Check(t, "rebuild-unread", Rebuild(newRebuild(d, golden.Now)))
		}
		for id, html := range map[string]string{lostID: htmlOf(t, Lost(newLost(d, golden.Now))), rebuildID: htmlOf(t, Rebuild(newRebuild(d, golden.Now)))} {
			for _, want := range tt.has {
				if !strings.Contains(html, want) {
					t.Errorf("%s: %s does not have %q:\n%s", tt.name, id, want, html)
				}
			}
			for _, not := range tt.hasNot {
				if strings.Contains(html, not) {
					t.Errorf("%s: %s has %q", tt.name, id, not)
				}
			}
			if strings.Contains(html, button) && !strings.Contains(html, `hx-target="#`+id+`-T001"`) {
				t.Errorf("%s: the button on %s changes something else:\n%s", tt.name, id, html)
			}
		}
	}

	// Each fragment asks by itself: one as if the tape were gone, and the other one as it is.
	a := &unread{fake: &fake{App: fixture.Open(fixture.Everyday)}}
	h := &Handler{app: a, now: now}
	for _, tt := range []struct {
		gone bool
		show func(data) templ.Component
	}{
		{true, func(d data) templ.Component { return Lost(newLost(d, golden.Now)) }},
		{false, func(d data) templ.Component { return Rebuild(newRebuild(d, golden.Now)) }},
	} {
		c, err := h.part(tt.gone, tt.show)(t.Context(), "T001")
		if err != nil {
			t.Fatal(err)
		}
		if html := htmlOf(t, c); !strings.Contains(html, "3 files are left only on T101") {
			t.Errorf("gone %t: it does not say it:\n%s", tt.gone, html)
		}
	}
	if want := []string{"T001, gone true", "T001, gone false"}; !slices.Equal(a.asked, want) {
		t.Errorf("the pages ask %q, want %q", a.asked, want)
	}
}
