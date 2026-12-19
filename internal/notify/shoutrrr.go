package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/nicholas-fedor/shoutrrr/pkg/format"
	"github.com/nicholas-fedor/shoutrrr/pkg/router"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/specialized/generic"
	"github.com/nicholas-fedor/shoutrrr/pkg/types"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// maxNtfyText is a little less than the 4096 bytes after which ntfy turns a
// message into an attachment or refuses it.
const maxNtfyText = 4000

func (n *Notifier) ntfy(s config.NotificationSettings, m Message) (to []service, missing string) {
	if s.NtfyURL.Value == "" {
		return nil, "No ntfy topic is set. Set its address in " + s.NtfyURL.EnvVar + "."
	}
	signIn := "Check the access token in the file that TAPESHELF_NTFY_TOKEN_FILE names, and whether it may write to this topic."
	if !n.secrets.NtfyToken.IsSet() {
		signIn = "It wants an access token: put one into a file and name the file in TAPESHELF_NTFY_TOKEN_FILE."
	}
	name := "ntfy"
	topic, err := url.Parse(s.NtfyURL.Value)
	if err == nil {
		name = topic.Host
	}
	return []service{{
		name:   name,
		public: true,
		hints: hints{
			sent:    " If it does not arrive, check whether the app has subscribed to this topic.",
			address: "Check the address of the topic, also whether it begins with http:// or https://.",
			signIn:  signIn,
			noTLS:   "Use http:// instead of https://, or the port for https://.",
		},
		send: func(ctx context.Context) error {
			if err != nil {
				return problem("The address of the ntfy topic is not valid.") // config has checked it
			}
			u := &url.URL{Scheme: "ntfy", Host: topic.Host, Path: strings.TrimRight(topic.Path, "/"), RawQuery: "scheme=" + topic.Scheme}
			if n.secrets.NtfyToken.IsSet() {
				// ntfy takes a password without a user as an access token.
				u.User = url.UserPassword("", n.secrets.NtfyToken.Reveal())
			}
			text := m.Text
			if len(text) > maxNtfyText {
				text = strings.ToValidUTF8(text[:maxNtfyText], "") + "…"
			}
			params := types.Params{"priority": map[Priority]string{Normal: "default", Low: "low", High: "high"}[m.Priority]}
			if m.Link != "" {
				params["click"] = m.Link
			}
			return inBackground(ctx, func() error { return n.viaShoutrrr(ctx, u, m.Title, text, params) })
		},
	}}, ""
}

// extra is one of the URLs in TAPESHELF_NOTIFY_URLS.
type extra struct {
	name string
	url  config.Secret
	// busy has room for one message. Not everything in shoutrrr ends when it
	// should: a mail server that stops to answer holds smtp:// for ever. This way
	// no more than one message for each URL can be left behind.
	busy chan struct{}
}

func newExtras(urls []config.Secret) []extra {
	var extras []extra
	for i, u := range urls {
		name, _, _ := strings.Cut(u.Reveal(), ":")
		if len(urls) > 1 {
			name = fmt.Sprintf("%s (URL %d)", name, i+1)
		}
		extras = append(extras, extra{name, u, make(chan struct{}, 1)})
	}
	return extras
}

func (n *Notifier) extra(s config.NotificationSettings, m Message) (to []service, missing string) {
	where := s.ExtraURLs.EnvVar
	text := withLink(m)
	for _, e := range n.extras {
		to = append(to, service{
			name: e.name,
			hints: hints{
				address: "Check its URL in " + where + ".",
				signIn:  "Check the token or the password in its URL in " + where + ".",
				noTLS:   "Check its URL in " + where + ".",
			},
			send: func(ctx context.Context) error {
				u, err := url.Parse(e.url.Reveal())
				if err != nil {
					return problem("The URL of " + e.name + " in " + where + " is not valid.") // config has checked it
				}
				select {
				case e.busy <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
				return inBackground(ctx, func() error {
					defer func() { <-e.busy }()
					err := n.viaShoutrrr(ctx, u, m.Title, text, types.Params{})
					switch {
					case errors.Is(err, errUnknownService):
						return problem(e.name + " is not a service that tapeshelf can send to. Check its URL in " + where + ".")
					case errors.Is(err, errBadURL):
						return problem("The URL of " + e.name + " in " + where + " is not complete or not valid. The documentation of shoutrrr has the form for this service.")
					case errors.Is(err, errNotTried):
						return problem("shoutrrr has refused the message to " + e.name + " and sent nothing. Check its URL in " + where + "; the documentation of shoutrrr has the form for this service.")
					}
					return err
				})
			},
		})
	}
	return to, "No other service is set. Put its shoutrrr URL into TAPESHELF_NOTIFY_URLS, or into a file that TAPESHELF_NOTIFY_URLS_FILE names."
}

// withLink returns the text of a message for a channel that has no other place
// for the link.
func withLink(m Message) string {
	if m.Link == "" {
		return m.Text
	}
	return m.Text + "\n\n" + m.Link
}

// inBackground returns the error of do, or that of ctx as soon as it ends.
func inBackground(ctx context.Context, do func() error) error {
	done := make(chan error, 1)
	go func() {
		// A panic here would end the whole server.
		defer func() {
			if recover() != nil {
				done <- errors.New("shoutrrr panicked")
			}
		}()
		done <- do()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

var (
	errUnknownService = errors.New("unknown service")
	errBadURL         = errors.New("the service does not accept its URL")
	errNotTried       = errors.New("shoutrrr has refused the message before any request")
	errNotAccepted    = errors.New("the answer is not that of a success")
)

// viaShoutrrr sends one message with the service that the scheme of u names. A
// service that does not use HTTP may go on after the end of ctx.
func (n *Notifier) viaShoutrrr(ctx context.Context, u *url.URL, title, text string, params types.Params) error {
	requests := &transport{ctx: ctx, base: n.httpTransport()}
	err := sendWith(requests, u, title, text, params)
	requests.mu.Lock()
	defer requests.mu.Unlock()
	switch {
	// Some services hide the error of a request behind a text, and some take every
	// answer for a success.
	case requests.failure != nil && (err != nil || requests.lastFailed):
		return requests.failure
	case err != nil && requests.answered:
		return errNotAccepted
	case err != nil && requests.expected:
		return errNotTried
	}
	return err
}

func sendWith(t *transport, u *url.URL, title, text string, params types.Params) error {
	scheme, _, custom := strings.Cut(u.Scheme, "+") // as in generic+https://
	if scheme == "logger" {
		return errUnknownService // it writes into a log, so nobody would get the message
	}
	to, err := new(router.ServiceRouter).NewService(scheme)
	if err != nil {
		return errUnknownService
	}
	if custom {
		converter, ok := to.(types.CustomURLService)
		if !ok {
			return errBadURL
		}
		if u, err = converter.GetServiceURLFromCustom(u); err != nil {
			return errBadURL
		}
	}

	// Before Initialize, because Matrix signs in there, and again after it, because
	// others choose their client there.
	client := &http.Client{Transport: t}
	uses, usesHTTP := to.(types.HTTPClientSetter)
	if usesHTTP {
		uses.SetHTTPClient(client)
	}
	// Without a logger it writes to none.
	if err := to.Initialize(u, nil); err != nil {
		return errBadURL
	}
	if usesHTTP {
		uses.SetHTTPClient(client)
	}
	if c, ok := to.(io.Closer); ok {
		defer c.Close()
	}

	if takesTitle(format.GetServiceConfig(to)) {
		params[types.TitleKey] = title
	} else {
		text = title + "\n\n" + text
	}
	t.expected = usesHTTP
	return to.Send(text, &params)
}

// takesTitle says whether a service shows a title. It would refuse the parameter
// otherwise, or ignore it.
func takesTitle(c types.ServiceConfig) bool {
	if webhook, ok := c.(*generic.Config); ok && webhook.Template == "" {
		return false
	}
	return slices.Contains(format.GetConfigQueryResolver(c).QueryFields(), types.TitleKey)
}

func (n *Notifier) httpTransport() *http.Transport {
	return &http.Transport{
		Proxy:             http.ProxyFromEnvironment,
		DialContext:       n.dial,
		TLSClientConfig:   &tls.Config{RootCAs: n.roots},
		ForceAttemptHTTP2: true,
		DisableKeepAlives: true, // the next message may be days away
	}
}

// transport carries the HTTP requests for one message. It ends them with ctx,
// which shoutrrr does not know, follows no redirect, and remembers what went
// wrong.
type transport struct {
	ctx  context.Context
	base http.RoundTripper
	// expected means that a service which uses HTTP has got the message.
	expected bool

	mu         sync.Mutex
	answered   bool
	failure    error // the last one
	lastFailed bool  // whether that was the last request
}

// maxAnswer is more than any of these services answers. A wrong address could
// lead to a file of any size.
const maxAnswer = 1 << 20

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r.WithContext(t.ctx))
	failure := err
	switch {
	case err != nil:
	case res.StatusCode >= 300 && res.StatusCode < 400:
		// net/http would send the token on to a port or a subdomain of the same host,
		// put the old address into the header Referer, and turn the POST into a GET,
		// so that the message would get lost without an error.
		res.Body.Close()
		failure = redirected{}
		if to, parseErr := res.Location(); parseErr == nil && r.URL.Scheme+"://"+r.URL.Host != to.Scheme+"://"+to.Host {
			failure = redirected{to.Scheme + "://" + to.Host}
		}
		res, err = nil, failure
	default:
		res.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(res.Body, maxAnswer), res.Body}
		if res.StatusCode >= 400 {
			failure = refused{res.StatusCode}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.answered = t.answered || err == nil
	if t.lastFailed = failure != nil; t.lastFailed {
		t.failure = failure
	}
	return res, err
}
