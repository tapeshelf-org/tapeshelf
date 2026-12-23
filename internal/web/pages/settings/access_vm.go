package settings

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

const (
	fieldProxy     = "access.trusted_proxy"
	fieldHeader    = "access.user_header"
	fieldProxyOnly = "access.proxy_only"

	// As in the API.
	fieldName   = "name"
	fieldScopes = "scopes"
)

type AccessPageVM struct {
	Frame FrameVM
	// InSetup means that the setup has not ended, and somebody may want back there.
	InSetup bool
	Caller  CallerVM
	SignIn  templ.Component
	// Both are nil for somebody who may not see the tokens.
	Tokens, NewToken templ.Component
	Call             string // an example for the API
	CallNote         string // may be empty
}

// CallerVM says who looks at the page, and why that is allowed.
type CallerVM struct {
	Kind ui.BoxKind
	// User and Header are set behind the proxy, Token and May with a token.
	User, Header string
	Token, May   string
	// Title and Text are the warning when there is no sign-in, or a way around it.
	Title, Text string
}

func newCaller(c access.Caller, s config.AccessSettings) CallerVM {
	switch {
	case c.Via == access.ViaToken:
		return CallerVM{Kind: ui.BoxInfo, Token: c.Name, May: copy.SettingsByTokenMay(copy.SettingsTokenCan(string(c.Scope)))}
	case c.Via == access.ViaProxy:
		vm := CallerVM{Kind: ui.BoxOk, User: c.Name, Header: s.UserHeader.Value}
		if !s.ProxyOnly.Value {
			vm.Kind, vm.Text = ui.BoxWarn, copy.SettingsPastProxyOpen
		}
		return vm
	case s.TrustedProxy.Value != "":
		return CallerVM{Kind: ui.BoxWarn, Title: copy.SettingsPastProxy, Text: copy.SettingsPastProxyMeans}
	}
	return CallerVM{Kind: ui.BoxWarn, Title: copy.SettingsNoSignIn, Text: copy.SettingsNoSignInMeans}
}

// SignInVM is the form.
type SignInVM struct {
	SaveURL, Version, Saved string

	Proxy, Header FieldVM
	// ProxyNetwork warns that the trusted proxy is a whole network. It is empty otherwise.
	ProxyNetwork string
	Only         TickVM
	OnlyNote     string
	Off          bool // there is no proxy yet
	Open         bool // something is not locked, so there is something to save
}

func newSignIn(s config.Settings, e entry) SignInVM {
	a := s.Access
	vm := SignInVM{
		SaveURL: routes.SettingsChange(), Version: versionOf(s, signInPlaces), Saved: e.saved,
		Proxy:  newField(signInID, fieldProxy, copy.SettingsProxy, copy.SettingsProxySample, a.TrustedProxy, e),
		Header: newField(signInID, fieldHeader, copy.SettingsProxyHeader, copy.SettingsProxyHeaderName, a.UserHeader, e),
		Only:   newTick(fieldProxyOnly, copy.SettingsProxyOnly, a.ProxyOnly, e),
		Off:    a.TrustedProxy.Value == "",
	}
	vm.Open = !vm.Proxy.Locked || !vm.Header.Locked || !vm.Only.Locked
	if a.TrustsNetwork() {
		vm.ProxyNetwork = copy.SettingsProxyNetwork
	}
	if vm.Off {
		vm.OnlyNote = copy.SettingsProxyOnlyNone
	}
	return vm
}

func (h *AccessHandler) changes(all config.Settings, sent url.Values) changes {
	before, set := all.Access, changes{}
	set.text(sent, fieldProxy, before.TrustedProxy)
	set.text(sent, fieldHeader, before.UserHeader)
	set.tick(sent, fieldProxyOnly, before.ProxyOnly)
	// Without a proxy, the tick has no meaning, and one that somebody has set would be
	// refused. So it goes back to the default together with the proxy.
	if string(set[fieldProxy]) == `""` && before.ProxyOnly.Source != config.FromEnv {
		delete(set, fieldProxyOnly)
		if before.ProxyOnly.Source == config.FromUI {
			set.put(fieldProxyOnly, nil)
		}
	}
	return set
}

func (h *AccessHandler) places() map[string]place { return signInPlaces }

var signInPlaces = map[string]place{
	fieldProxy:     {fieldProxy, copy.SettingsProxy},
	fieldHeader:    {fieldHeader, copy.SettingsProxyHeader},
	fieldProxyOnly: {fieldProxyOnly, copy.SettingsProxyOnly},
}

// TokenVM is a row of the list.
type TokenVM struct {
	Name, Can, Used, Created string
	Revoke                   ui.Action
}

func newTokens(all []token.Token, now time.Time) []TokenVM {
	var rows []TokenVM
	for _, t := range all {
		row := TokenVM{
			Name: t.Name, Can: copy.SettingsTokenCan(string(t.Scope)), Used: copy.SettingsTokensNever,
			Created: copy.SettingsTokenCreated(format.Date(t.CreatedAt, now)),
			Revoke: ui.Action{
				Label: copy.SettingsTokenRevoke, Of: t.Name, URL: routes.Token(t.ID), Method: http.MethodDelete,
				Target: "#" + tokensID, Confirm: copy.SettingsTokenRevokeAsk(t.Name),
			},
		}
		if t.LastUsedAt != nil {
			row.Used = format.RelDate(*t.LastUsedAt, now)
		}
		rows = append(rows, row)
	}
	return rows
}

// NewTokenVM is the form for a token, or the secret of the one that was just made. Nothing
// else ever has a secret.
type NewTokenVM struct {
	Made, Secret string

	URL                   string
	Open                  bool // after a mistake
	Name                  FieldVM
	Scopes                []ui.ChoiceProps
	ScopesError, ErrorsID string
}

func newNewToken(e entry) NewTokenVM {
	vm := NewTokenVM{
		URL: routes.Tokens(), Open: len(e.wrong) > 0, ScopesError: e.wrong[fieldScopes], ErrorsID: newTokenID + "-scopes-error",
		Name: FieldVM{
			ID: newTokenID + "-name", Name: fieldName, Label: copy.SettingsTokenName, Sample: copy.SettingsTokenSample,
			Value: e.typed.Get(fieldName), Error: e.wrong[fieldName],
		},
	}
	// The smallest one is the default: whoever wants more has to say so.
	chosen := e.typed.Get(fieldScopes)
	if chosen == "" {
		chosen = string(access.Read)
	}
	for _, scope := range append(slices.Clone(access.Scopes), access.Drive) {
		name, note := copy.SettingsTokenScope(string(scope))
		vm.Scopes = append(vm.Scopes, ui.ChoiceProps{
			Radio: true, Name: fieldScopes, Value: string(scope), Title: name, Note: note, Checked: string(scope) == chosen,
		})
	}
	return vm
}

// host is a name or an address with a port, without anything that means something to a
// shell.
var host = regexp.MustCompile(`^([A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?$`)

// addressOf is the address for a script. Directly, it is the one that the browser has
// used. Behind a proxy that may be a name which only the proxy knows, so the setting wins.
// It is only for the page of whoever sent the request; compare access.Address.
func addressOf(r *http.Request, c access.Caller, s config.Settings) string {
	scheme := "http"
	if c.Via == access.ViaProxy {
		if s.Web.BaseURL.Value != "" {
			return s.Web.BaseURL.Value
		}
		if r.Header.Get("X-Forwarded-Proto") != "http" {
			scheme = "https"
		}
	}
	if !host.MatchString(r.Host) {
		return copy.SettingsAddressSample
	}
	return scheme + "://" + r.Host
}

func callNote(address string, c access.Caller) string {
	switch {
	case address == copy.SettingsAddressSample:
		return copy.SettingsTokenNoAddress
	case c.Via == access.ViaProxy:
		return copy.SettingsTokenProxy
	}
	return ""
}
