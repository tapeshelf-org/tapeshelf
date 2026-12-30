package elsewhere

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// KnocksID is the fragment with the computers that knock: those whose token is not valid here, and which
// somebody can accept. The setup, the page Drives and Recovery have it. It is hidden without any.
const KnocksID = "elsewhere-knocks"

// KnocksApp is what the fragment needs.
type KnocksApp interface {
	DriveAgents() remote.HubState
	AcceptComputer(ctx context.Context, id string) (token.Token, error)
}

// KnocksHandler has the button.
type KnocksHandler struct {
	live *sse.Live
	app  KnocksApp
}

// NewKnocks registers the fragment. now is time.Now, except in tests.
func NewKnocks(live *sse.Live, a KnocksApp, now func() time.Time) *KnocksHandler {
	live.Add(KnocksID, access.Read, func(context.Context) (templ.Component, error) {
		return Knocks(newKnocks(a.DriveAgents().Knocks, now())), nil
	}, events.DriveUpdated{})
	return &KnocksHandler{live: live, app: a}
}

// Accept accepts the computer that the page has shown. If it is another one by now, nothing happens, and
// the page shows what is there.
func (h *KnocksHandler) Accept(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.AcceptComputer(r.Context(), r.PathValue("id"))
	if err != nil {
		if code := app.Explain(err).Code; code == fault.NotFound || code == fault.Conflict {
			h.live.AnswerStale(w, r, KnocksID, err)
			return
		}
	}
	h.live.Answer(w, r, KnocksID, err)
}

// KnocksVM is the fragment.
type KnocksVM struct {
	Status string // read out when a computer comes or was accepted
	Cards  []KnockVM
}

// KnockVM is one computer.
type KnockVM struct {
	ID, Title, State string
	Tone             ui.Tone
	Box              ui.BoxKind
	Text             []string
	Warn             string
	Facts            []KnockFactVM
	Accept           *ui.Action // nil if it cannot be accepted
	NewToken         bool
}

// KnockFactVM is a line about a computer.
type KnockFactVM struct {
	Label, Value string
	Code         bool
}

func newKnocks(all []remote.Knock, now time.Time) KnocksVM {
	var vm KnocksVM
	for _, k := range all {
		c := newKnock(k, now)
		vm.Cards = append(vm.Cards, c)
		vm.Status += c.Title + ": " + c.State + ". "
	}
	return vm
}

func newKnock(k remote.Knock, now time.Time) KnockVM {
	// The code stays when the computer comes from another address; the id of the button does not.
	c := KnockVM{ID: KnocksID + "-" + k.Code, Title: copy.KnockTitle(k.Name, cmp.Or(k.From, k.Proxy)), State: copy.KnockWants, Tone: ui.Info, Box: ui.BoxInfo}
	if !k.Accepted.IsZero() {
		c.State, c.Tone, c.Box, c.Text = copy.KnockAccepted, ui.Ok, ui.BoxOk, []string{copy.KnockConnects}
		return c
	}
	if k.Name == "" {
		c.Facts = append(c.Facts, KnockFactVM{Label: copy.KnockName, Value: copy.KnockNoName})
	}
	c.Facts = append(c.Facts, KnockFactVM{Label: copy.ElsewhereAddress, Value: copy.KnockAddress(k.From, k.Proxy)})
	if k.Program != "" {
		c.Facts = append(c.Facts, KnockFactVM{Label: copy.KnockProgram, Value: k.Program})
	}
	c.Facts = append(c.Facts,
		KnockFactVM{Label: copy.KnockFirst, Value: format.DateTime(k.First, now)},
		KnockFactVM{Label: copy.KnockLast, Value: format.DateTime(k.Last, now)},
		KnockFactVM{Label: copy.KnockCode, Value: k.Code, Code: true})
	if k.Before != "" {
		c.Warn = copy.KnockBefore(k.Before)
	}
	if !k.CanBeAccepted() { // its token was revoked
		c.State, c.Tone, c.Box, c.NewToken = copy.KnockRevoked, ui.Bad, ui.BoxWarn, true
		c.Text = []string{copy.KnockRevokedAt(k.Token, format.DateTime(k.Revoked, now)), copy.KnockNewToken}
		return c
	}
	c.Text = []string{copy.KnockWhy}
	c.Accept = &ui.Action{Label: copy.KnockAccept, Of: c.Title, URL: routes.KnockAccept(k.ID), Target: "#" + KnocksID, Kind: ui.BtnPrimary, Size: ui.Size44}
	return c
}
