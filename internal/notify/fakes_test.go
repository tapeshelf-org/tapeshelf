package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// The credentials have characters that are written in another way in a URL, in JSON
// and in a quoted string.
const (
	token    = `tk_s3cr3t/ż+%41"x`
	password = `pa55 word/ż+%41"x`
	// extraSecret is for the URLs of services, some of which take only digits and
	// letters up to F.
	extraSecret = "a1b2c3d4e5f60718"
)

// forms returns a secret in every form in which it could get into a text.
func forms(secret string) []string {
	all := []string{secret, url.QueryEscape(secret), url.PathEscape(secret), strings.Trim(strconv.Quote(secret), `"`), strings.Trim(strconv.QuoteToASCII(secret), `"`),
		strings.TrimPrefix(url.UserPassword("", secret).String(), ":")}
	for _, plain := range []string{secret, ":" + secret, "me:" + secret, "\x00me\x00" + secret, "\x00me@example.org\x00" + secret} {
		all = append(all, base64.StdEncoding.EncodeToString([]byte(plain)), base64.URLEncoding.EncodeToString([]byte(plain)))
	}
	return all
}

func checkSecrets(t *testing.T, where, text string) {
	t.Helper()
	for _, secret := range []string{token, password, extraSecret} {
		for _, form := range forms(secret) {
			if strings.Contains(text, form) {
				t.Errorf("%s has a secret: %s", where, text)
				return
			}
		}
	}
}

// syncBuffer is a log that several goroutines write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// allLogs is also what libraries write to the logger of the package log.
var allLogs syncBuffer

func TestMain(m *testing.M) {
	log.SetOutput(&allLogs)
	code := m.Run()
	for _, secret := range []string{token, password, extraSecret} {
		for _, form := range forms(secret) {
			if strings.Contains(allLogs.String(), form) {
				fmt.Fprintf(os.Stderr, "the log has a secret: %s\n", allLogs.String())
				code = 1
			}
		}
	}
	os.Exit(code)
}

func secretFile(t *testing.T, secret string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// withToken and withPassword set the files with the two secrets.
func withToken(t *testing.T) string { return "TAPESHELF_NTFY_TOKEN_FILE=" + secretFile(t, token) }
func withPassword(t *testing.T) string {
	return "TAPESHELF_SMTP_PASSWORD_FILE=" + secretFile(t, password)
}

func newNotifier(t *testing.T, environ ...string) *Notifier {
	t.Helper()
	cfg, err := config.Load(append(environ, "TAPESHELF_DATA_DIR="+t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	settings := func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) }
	return New(t.Context(), slog.New(slog.NewTextHandler(&allLogs, nil)), settings, cfg.Secrets)
}

// request is what a fake HTTP server got.
type request struct {
	path, query, body string
	header            http.Header
}

// web is a fake HTTP server that answers every request in the same way.
type web struct {
	*httptest.Server
	mu  sync.Mutex
	got []request
}

func newWeb(t *testing.T, withTLS bool, answer http.HandlerFunc) *web {
	t.Helper()
	s := &web{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got = append(s.got, request{r.URL.Path, r.URL.RawQuery, string(body), r.Header})
		s.mu.Unlock()
		answer(w, r)
	})
	s.Server = httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	if withTLS {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	return s
}

func (s *web) requests() []request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

// answerWith returns a handler for newWeb.
func answerWith(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

// certificate is for 127.0.0.1 and example.com, from an authority that only roots
// knows.
func certificate(t *testing.T) (certificate tls.Certificate, roots *x509.CertPool) {
	t.Helper()
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	roots = x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return s.TLS.Certificates[0], roots
}

// mailServer is a fake SMTP server. The fields must not change after start.
type mailServer struct {
	certificate *tls.Certificate
	implicitTLS bool   // TLS from the start; otherwise STARTTLS if there is a certificate
	auth        string // what it offers, such as "PLAIN LOGIN"
	user        string // it wants a sign-in if this is set
	// answers replaces the answer to a command, such as "RCPT": "550 no". DATA is
	// the answer to the content.
	answers map[string]string

	address string
	mu      sync.Mutex
	lines   []string // every command, with "TLS " in front if it was encrypted
	mails   []string
}

func (s *mailServer) start(t *testing.T) *mailServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.address = ln.Addr().String()
	var all sync.WaitGroup
	all.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			all.Go(func() {
				defer conn.Close()
				s.serve(conn)
			})
		}
	})
	t.Cleanup(func() {
		ln.Close()
		all.Wait()
	})
	return s
}

func (s *mailServer) serve(conn net.Conn) {
	encrypted := ""
	if s.implicitTLS {
		conn, encrypted = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{*s.certificate}}), "TLS "
	}
	in := bufio.NewReader(conn)
	say := func(line string) { io.WriteString(conn, line+"\r\n") }
	read := func() (string, bool) {
		line, err := in.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		defer s.mu.Unlock()
		if err == nil {
			s.lines = append(s.lines, encrypted+line)
		}
		return line, err == nil
	}
	signedIn := s.user == ""
	checkSignIn := func(user, pass string) {
		if signedIn = user == s.user && pass == password; signedIn {
			say("235 welcome")
		} else {
			// Like some real servers, it repeats what it got.
			say("535 5.7.8 wrong user or password: " + user + " " + pass)
		}
	}
	decode := func(line string) string {
		plain, _ := base64.StdEncoding.DecodeString(line)
		return string(plain)
	}

	say("220 fake ESMTP")
	for {
		line, ok := read()
		if !ok {
			return
		}
		verb, argument, _ := strings.Cut(line, " ")
		verb = strings.ToUpper(verb)
		if answer, ok := s.answers[verb]; ok && verb != "DATA" {
			say(answer)
			continue
		}
		switch verb {
		case "EHLO":
			say("250-fake")
			if s.certificate != nil && encrypted == "" {
				say("250-STARTTLS")
			}
			if s.auth != "" {
				say("250-AUTH " + s.auth)
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go on")
			conn, encrypted = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{*s.certificate}}), "TLS "
			in = bufio.NewReader(conn)
		case "AUTH":
			way, initial, _ := strings.Cut(argument, " ")
			if way == "PLAIN" {
				parts := strings.Split(decode(initial)+"\x00\x00", "\x00")
				checkSignIn(parts[1], parts[2])
				continue
			}
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			user, _ := read()
			say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			pass, _ := read()
			checkSignIn(decode(user), decode(pass))
		case "MAIL":
			if !signedIn {
				say("530 5.7.0 sign in first")
				continue
			}
			say("250 ok")
		case "RCPT":
			say("250 ok")
		case "DATA":
			say("354 go on")
			var mail strings.Builder
			for {
				line, err := in.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				mail.WriteString(strings.TrimPrefix(line, "."))
			}
			if answer, ok := s.answers["DATA"]; ok {
				say(answer)
				continue
			}
			s.mu.Lock()
			s.mails = append(s.mails, mail.String())
			s.mu.Unlock()
			say("250 accepted")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 unknown")
		}
	}
}

func (s *mailServer) received() (lines, mails []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.lines), slices.Clone(s.mails)
}

// hung accepts connections and never says anything. count returns how many there
// were, connected gets a value for the first one, and release closes them.
func hung(t *testing.T) (address string, connected chan struct{}, count func() int, release func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	total := 0
	connected = make(chan struct{}, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns, total = append(conns, conn), total+1
			mu.Unlock()
			select {
			case connected <- struct{}{}:
			default:
			}
		}
	}()
	release = func() {
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			conn.Close()
		}
		conns = nil
	}
	t.Cleanup(func() {
		ln.Close()
		release()
	})
	return ln.Addr().String(), connected, func() int {
		mu.Lock()
		defer mu.Unlock()
		return total
	}, release
}
