package notify

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nicholas-fedor/shoutrrr/pkg/router"
)

// serviceURLs has every service of shoutrrr that uses HTTP, with a secret where the
// real one has it.
var serviceURLs = []string{
	"bark://:" + extraSecret + "@push.example.org",
	"discord://" + extraSecret + "@123456789012345678",
	"generic://hook.example.org/" + extraSecret + "?template=json&@Authorization=" + extraSecret,
	"gotify://push.example.org/A" + extraSecret[:14],
	"googlechat://chat.googleapis.com/v1/spaces/F/messages?key=" + extraSecret + "&token=" + extraSecret,
	"ifttt://" + extraSecret + "/?events=tape",
	"join://:" + extraSecret + "@join?devices=d1",
	"lark://open.larksuite.com/" + extraSecret + "?secret=" + extraSecret,
	"matrix://:" + extraSecret + "@matrix.example.org/?rooms=!a:matrix.example.org",
	"matrix://me:" + extraSecret + "@matrix.example.org/?rooms=!a:matrix.example.org",
	"mattermost://chat.example.org/" + extraSecret,
	"notifiarr://" + extraSecret,
	"ntfy://me:" + extraSecret + "@push.example.org/topic",
	"opsgenie://api.opsgenie.com/" + extraSecret,
	"pagerduty://events.pagerduty.com:443/" + extraSecret + extraSecret,
	"pushbullet://o." + extraSecret + extraSecret,
	"pushover://shoutrrr:" + extraSecret + "@user",
	"rocketchat://chat.example.org/" + extraSecret + "/" + extraSecret,
	"signal://me:" + extraSecret + "@signal.example.org:443/+48123456789/+48123456780",
	"signalgrid://" + extraSecret + "@channel",
	"slack://hook:T00000000-B00000000-" + extraSecret + "abcdefgh@webhook",
	"teams://?host=https%3A%2F%2Fprod-00.westus.logic.azure.com%3A443%2Fworkflows%2F" + extraSecret + "%3Fsig%3D" + extraSecret,
	"telegram://123456789:" + extraSecret + extraSecret + "abc@telegram?chats=@c",
	"twilio://AC" + extraSecret + ":" + extraSecret + "@+15551234567/+15551234568",
	"wecom://" + extraSecret,
	"zulip://bot@example.org:" + extraSecret + "@chat.example.org/?stream=s&topic=t",
}

// internet answers for every host, with and without TLS, and is never left.
func internet(t *testing.T, answer http.HandlerFunc) (dial func(context.Context, string, string) (net.Conn, error), roots *x509.CertPool, s *web) {
	t.Helper()
	s = newWeb(t, false, answer)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authority := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	content, err := x509.CreateCertificate(rand.Reader, authority, authority, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if authority, err = x509.ParseCertificate(content); err != nil {
		t.Fatal(err)
	}
	roots = x509.NewCertPool()
	roots.AddCert(authority)
	secure := httptest.NewUnstartedServer(s.Config.Handler)
	secure.TLS = &tls.Config{GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		template := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{hello.ServerName}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
		content, err := x509.CreateCertificate(rand.Reader, template, authority, &key.PublicKey, key)
		return &tls.Certificate{Certificate: [][]byte{content}, PrivateKey: key}, err
	}}
	secure.StartTLS()
	t.Cleanup(secure.Close)
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(address)
		to := s.Listener.Addr().String()
		if port == "443" {
			to = secure.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, to)
	}, roots, s
}

// Every service must use the transport of this package, which has the time limit
// and follows no redirect, and no secret may come back from it.
func TestEveryServiceOfShoutrrr(t *testing.T) {
	real := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = real })
	http.DefaultTransport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Error("a service uses a client of its own")
		return nil, errors.New("not in a test")
	}}
	var tested []string
	for _, u := range serviceURLs {
		name, _, _ := strings.Cut(u, ":")
		tested = append(tested, name)
		for what, tt := range map[string]struct {
			status int
			want   string
		}{
			"sign-in":  {401, name + " has refused the sign-in (status 401). Check the token or the password in its URL in TAPESHELF_NOTIFY_URLS."},
			"redirect": {302, name + " redirects to another address."},
		} {
			dial, roots, server := internet(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "https://evil.example.com/")
				w.WriteHeader(tt.status)
				io.WriteString(w, `{"error":"no access for `+r.URL.String()+" "+r.Header.Get("Authorization")+`"}`)
			})
			n := newNotifier(t, "TAPESHELF_NOTIFY_URLS="+u)
			n.dial, n.roots = dial, roots
			got := send(t, n, message, Extra)[0]
			if got.Status != Failed || !strings.HasPrefix(got.Detail, tt.want) {
				t.Errorf("%s: %s: got %+v, want %q", u, what, got, tt.want)
			}
			if len(server.requests()) == 0 {
				t.Errorf("%s: no request", u)
			}
		}
	}
	for _, name := range new(router.ServiceRouter).ListServices() {
		switch name {
		case "logger", "smtp", "mqtt", "mqtts", "hangouts": // no HTTP, or another name of googlechat
		default:
			if !slices.Contains(tested, name) {
				t.Errorf("there is no URL for %s", name)
			}
		}
	}
}
