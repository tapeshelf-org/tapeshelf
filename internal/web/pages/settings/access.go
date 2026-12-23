package settings

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// AccessApp is what the page Access & API needs.
type AccessApp interface {
	Me(ctx context.Context) (access.Caller, error)
	Settings(ctx context.Context) (config.Settings, error)
	Tokens(ctx context.Context) ([]token.Token, error)

	CreateToken(ctx context.Context, name string, scopes []string) (token.Token, config.Secret, error)
	RevokeToken(ctx context.Context, id string) error
	SetupState(ctx context.Context) (app.SetupState, error)
}

// The fragments. The tokens are for administrators only, as in the API.
const (
	signInID   = "settings-signin"
	tokensID   = "settings-tokens"
	newTokenID = "settings-token"

	// callerID is no fragment, because it says something else to everybody. It is made
	// with the page, and again when somebody changes the sign-in.
	callerID = "settings-caller"
)

type AccessHandler struct {
	render render.Renderer
	live   *sse.Live
	app    AccessApp
	now    func() time.Time
}

// NewAccess registers the fragments of the page.
func NewAccess(rd render.Renderer, live *sse.Live, a AccessApp, now func() time.Time) *AccessHandler {
	h := &AccessHandler{render: rd, live: live, app: a, now: now}
	live.Add(signInID, access.Read, h.form, events.SettingsUpdated{})
	live.Add(tokensID, access.Admin, h.tokens, events.TokensChanged{})
	live.Add(newTokenID, access.Admin, func(context.Context) (templ.Component, error) { return NewToken(newNewToken(entry{})), nil })
	return h
}

func (h *AccessHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	caller, s, err := h.load(r.Context())
	if err != nil {
		live.Fail(w, layout.Settings, err)
		return
	}
	begun, err := h.app.SetupState(r.Context())
	if err != nil {
		live.Fail(w, layout.Settings, err)
		return
	}
	address := addressOf(r, caller, s)
	vm := AccessPageVM{
		InSetup: !begun.Done,
		Caller:  newCaller(caller, s.Access), SignIn: live.Fragment(signInID),
		Call: copy.SettingsTokenCall(address), CallNote: callNote(address, caller),
	}
	// Nobody else may ask for these fragments, and an error in their place would look as
	// if something was broken.
	if access.Check(r.Context(), access.Admin) == nil {
		vm.Tokens, vm.NewToken = live.Fragment(tokensID), live.Fragment(newTokenID)
	}
	vm.Frame = newFrame(live, Access)
	vm.Frame.Sub = copy.SettingsAccessSub
	h.render.OK(w, r, AccessPage(vm))
}

func (h *AccessHandler) load(ctx context.Context) (access.Caller, config.Settings, error) {
	caller, err := h.app.Me(ctx)
	if err != nil {
		return access.Caller{}, config.Settings{}, err
	}
	s, err := h.app.Settings(ctx)
	return caller, s, err
}

func (h *AccessHandler) form(ctx context.Context) (templ.Component, error) {
	s, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return SignInForm(newSignIn(s, entry{})), nil
}

func (h *AccessHandler) tokens(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Tokens(ctx)
	if err != nil {
		return nil, err
	}
	return Tokens(newTokens(all, h.now())), nil
}

func (h *AccessHandler) formID() string { return signInID }

// answer has the box above the form too: after a change, the same request can be one that
// came past the proxy.
func (h *AccessHandler) answer(ctx context.Context, s config.Settings, e entry) (templ.Component, error) {
	caller, err := access.CallerWith(ctx, s.Access)
	if err != nil {
		return nil, err
	}
	return templ.Join(SignInForm(newSignIn(s, e)), render.Partial(callerID, Caller(newCaller(caller, s.Access)))), nil
}

// CreateToken is the only answer with a secret. Nothing keeps it: the secret is in no
// fragment, so neither GET /frag nor the event stream has it, the browser must not store
// the answer, and app.js takes it off the page when somebody leaves.
func (h *AccessHandler) CreateToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.ParseForm()
	made, secret, err := h.app.CreateToken(r.Context(), r.PostForm.Get(fieldName), r.PostForm[fieldScopes])
	if err != nil {
		h.refused(w, r, r.PostForm, err)
		return
	}
	list, err := h.tokens(r.Context())
	if err != nil {
		list = h.render.LoadFailed(r, tokensID, err) // the secret must get to the page anyway
	}
	h.render.OK(w, r, templ.Join(
		render.Partial(newTokenID, NewToken(NewTokenVM{Made: copy.SettingsTokenMade(made.Name), Secret: secret.Reveal()})),
		render.Partial(tokensID, list),
	))
}

// refused puts an error next to its field, with everything that was typed.
func (h *AccessHandler) refused(w http.ResponseWriter, r *http.Request, typed url.Values, refusal error) {
	wrong := problemsOf(refusal, map[string]place{
		fieldName: {fieldName, copy.SettingsTokenName}, fieldScopes: {fieldScopes, copy.SettingsTokenWhat},
	})
	if len(wrong) == 0 {
		h.live.Answer(w, r, newTokenID, refusal)
		return
	}
	h.render.FailPage(w, r, refusal, func(string) templ.Component {
		return render.Partial(newTokenID, NewToken(newNewToken(entry{typed: typed, wrong: wrong})))
	})
}

// RevokeToken answers only with the list: the secret of another token may still be on the
// page, waiting to be copied.
func (h *AccessHandler) RevokeToken(w http.ResponseWriter, r *http.Request) {
	h.live.Answer(w, r, tokensID, h.app.RevokeToken(r.Context(), r.PathValue("id")))
}
