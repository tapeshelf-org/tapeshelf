package notify

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

var wordDecoder mime.WordDecoder

var message = Message{
	Title:    "Taśma T007 jest pełna 📼",
	Text:     "Włóż nową.\n.\nŻadna inna praca nie czeka.",
	Priority: High,
	Link:     "https://tapes.example.org/jobs",
}

func send(t *testing.T, n *Notifier, m Message, to ...Channel) []Result {
	t.Helper()
	return sendUntil(t.Context(), t, n, m, to...)
}

func sendUntil(ctx context.Context, t *testing.T, n *Notifier, m Message, to ...Channel) []Result {
	t.Helper()
	results, err := n.Send(ctx, m, to...)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		checkSecrets(t, "the result for "+string(r.Channel), r.Detail)
	}
	return results
}

func statuses(results []Result) []Status {
	var all []Status
	for _, r := range results {
		all = append(all, r.Status)
	}
	return all
}

const ntfyAnswer = `{"id":"1","time":1,"event":"message","topic":"t","message":"m"}`

func TestEveryChannelGetsTheMessage(t *testing.T) {
	ntfy := newWeb(t, false, answerWith(200, ntfyAnswer))
	gotify := newWeb(t, true, answerWith(200, `{"id":1}`))
	webhook := newWeb(t, false, answerWith(200, "ok"))
	certificate, roots := certificate(t)
	mails := (&mailServer{certificate: &certificate, auth: "PLAIN LOGIN", user: "me@example.org"}).start(t)

	n := newNotifier(t,
		"TAPESHELF_NTFY_URL="+ntfy.URL+"/behind/a/path/topic", withToken(t),
		"TAPESHELF_SMTP_URL=smtp://me@example.org@"+mails.address, withPassword(t), "TAPESHELF_MAIL_TO=you@example.org",
		"TAPESHELF_NOTIFY_URLS=gotify://"+gotify.Listener.Addr().String()+"/A"+extraSecret[:14]+",generic+"+webhook.URL+"/hook?key="+extraSecret)
	n.roots = roots
	results := send(t, n, message, Email, Extra, Ntfy)
	if got := statuses(results); !slices.Equal(got, []Status{Sent, Sent, Sent}) || results[0].Channel != Email || results[2].Channel != Ntfy {
		t.Fatalf("the results are %+v", results)
	}

	if got := ntfy.requests(); len(got) != 1 {
		t.Errorf("ntfy got %d requests, want 1", len(got))
	} else {
		r := got[0]
		if r.path != "/behind/a/path/topic" || r.body != message.Text {
			t.Errorf("ntfy got %q at %s", r.body, r.path)
		}
		for name, want := range map[string]string{
			"Title": message.Title, "Priority": "High", "Click": message.Link,
			"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+token)),
		} {
			if got := r.header.Get(name); got != want {
				t.Errorf("ntfy got %s: %q, want %q", name, got, want)
			}
		}
	}
	if got := gotify.requests(); len(got) != 1 || !strings.Contains(got[0].body, message.Title) || !strings.Contains(got[0].body, message.Link) {
		t.Errorf("gotify got %+v", got)
	}
	if got, want := webhook.requests(), message.Title+"\n\n"+message.Text+"\n\n"+message.Link; len(got) != 1 || got[0].body != want {
		t.Errorf("the webhook got %+v, want %q", got, want)
	}

	lines, received := mails.received()
	if !slices.Contains(lines, "TLS MAIL FROM:<me@example.org> BODY=8BITMIME") || !slices.Contains(lines, "TLS RCPT TO:<you@example.org>") {
		t.Errorf("the mail server got %q", lines)
	}
	if len(received) != 1 {
		t.Fatalf("the mail server got %d mails, want 1", len(received))
	}
	title, text, headers := parse(t, received[0])
	if title != message.Title || strings.TrimSpace(text) != message.Text+"\n\n"+message.Link {
		t.Errorf("the mail is %q, %q", title, text)
	}
	for name, want := range map[string]string{"From": `"tapeshelf" <me@example.org>`, "To": "<you@example.org>", "Auto-Submitted": "auto-generated"} {
		if got := headers.Get(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	if date, err := headers.Date(); err != nil || time.Since(date) > time.Hour || !strings.HasSuffix(headers.Get("Message-ID"), "@example.org>") {
		t.Errorf("the mail has the headers %q", headers)
	}
}

// parse reads a mail as a mail program does.
func parse(t *testing.T, content string) (subject, text string, headers mail.Header) {
	t.Helper()
	for line := range strings.Lines(content) {
		// The first line of the subject also has the name of the header.
		if len(line) > len("Subject: ")+78 || strings.ContainsFunc(line, func(r rune) bool { return r > 126 }) {
			t.Errorf("a line is too long or not ASCII: %q", line)
		}
	}
	m, err := mail.ReadMessage(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil {
		t.Fatal(err)
	}
	subject, err = wordDecoder.DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	return subject, strings.ReplaceAll(string(body), "\r\n", "\n"), m.Header
}

func TestNothingCanAddAHeader(t *testing.T) {
	ntfy := newWeb(t, false, answerWith(200, ntfyAnswer))
	mails := (&mailServer{}).start(t)
	n := newNotifier(t, "TAPESHELF_NTFY_URL="+ntfy.URL+"/t", "TAPESHELF_SMTP_URL=smtp://"+mails.address, "TAPESHELF_MAIL_TO=you@example.org")
	for _, title := range []string{"a\r\nBcc: evil@example.com", "ż\r\nBcc: evil@example.com\r\n\r\nbody", "a\xff\x00\nb"} {
		if got := statuses(send(t, n, Message{Title: title, Text: "x"}, Ntfy, Email)); !slices.Equal(got, []Status{Sent, Sent}) {
			t.Errorf("%q: %v", title, got)
		}
	}
	for _, r := range ntfy.requests() {
		if r.header.Get("Bcc") != "" || r.body != "x" {
			t.Errorf("ntfy got %+v", r)
		}
	}
	lines, received := mails.received()
	if len(received) != 3 {
		t.Fatalf("the server got %d mails", len(received))
	}
	for _, content := range received {
		subject, text, headers := parse(t, content)
		if headers.Get("Bcc") != "" || strings.TrimSpace(text) != "x" || strings.ContainsAny(subject, "\r\n\x00") {
			t.Errorf("the mail is %q", content)
		}
	}
	// Without a user, the mail is from the recipient.
	if !slices.Contains(lines, "MAIL FROM:<you@example.org> BODY=8BITMIME") {
		t.Errorf("the server got %q", lines)
	}
}

func TestLongMessages(t *testing.T) {
	ntfy := newWeb(t, false, answerWith(200, ntfyAnswer))
	mails := (&mailServer{}).start(t)
	n := newNotifier(t, "TAPESHELF_NTFY_URL="+ntfy.URL+"/t", "TAPESHELF_SMTP_URL=smtp://"+mails.address, "TAPESHELF_MAIL_TO=you@example.org")
	long := Message{Title: strings.TrimSpace(strings.Repeat("zażółć ", 60)), Text: "a" + strings.Repeat("ż", 5000)}
	send(t, n, long, Ntfy, Email)
	if got := ntfy.requests()[0].body; len(got) > 4096 || !strings.HasSuffix(got, "ż…") || strings.ContainsRune(got, '�') {
		t.Errorf("ntfy got %d bytes that end with %q", len(got), got[len(got)-10:])
	}
	_, received := mails.received()
	if title, text, _ := parse(t, received[0]); title != long.Title || strings.TrimSpace(text) != long.Text {
		t.Errorf("the mail is %q, %q", title, text)
	}
}

func TestWhatIsNotConfigured(t *testing.T) {
	for _, tt := range []struct {
		environ []string
		channel Channel
		want    string
	}{
		{nil, Ntfy, "TAPESHELF_NTFY_URL"},
		{nil, Email, "TAPESHELF_SMTP_URL"},
		{[]string{"TAPESHELF_SMTP_URL=smtp://127.0.0.1:1"}, Email, "TAPESHELF_MAIL_TO"},
		{[]string{"TAPESHELF_MAIL_TO=you@example.org"}, Email, "TAPESHELF_SMTP_URL"},
		{nil, Extra, "TAPESHELF_NOTIFY_URLS"},
	} {
		got, err := newNotifier(t, tt.environ...).Test(t.Context(), tt.channel)
		if err != nil || got.Status != NotConfigured || got.Channel != tt.channel || !strings.Contains(got.Detail, tt.want) {
			t.Errorf("%s with %q = %+v, %v, want %s in the detail", tt.channel, tt.environ, got, err, tt.want)
		}
	}
	for _, channel := range []Channel{"", "phone", "https://example.org"} {
		if _, err := newNotifier(t).Test(t.Context(), channel); !isBadRequest(err) {
			t.Errorf("Test(%q) = %v, want bad_request", channel, err)
		}
	}
}

func isBadRequest(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return ok && f.Code == fault.BadRequest && f.Details["field"] == "channel"
}

func TestSettingsThatCannotBeRead(t *testing.T) {
	n := newNotifier(t)
	broken := errors.New("disk")
	n.settings = func(context.Context) (config.Settings, error) { return config.Settings{}, broken }
	if results, err := n.Send(t.Context(), message, Ntfy); !errors.Is(err, broken) || results != nil {
		t.Errorf("Send = %v, %v", results, err)
	}
}

// connectTo makes every connection end at address, whatever it was for.
func connectTo(address string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
}

func TestFailuresOfNtfy(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	// A server that repeats the credentials in its answer, as some error pages do.
	echo := func(status int) string {
		return newWeb(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"code":40101,"http":401,"error":"`+r.Header.Get("Authorization")+token+`"}`)
		}).URL
	}
	trusted, other := newWeb(t, true, answerWith(200, ntfyAnswer)), newWeb(t, true, answerWith(200, ntfyAnswer))
	_, roots := certificate(t)

	for _, tt := range []struct {
		name  string
		url   string
		setUp func(*Notifier)
		want  string
	}{
		{name: "refused connection", url: "http://" + closed.Addr().String(), want: closed.Addr().String() + " has refused the connection. Check the port"},
		{name: "unknown host", url: "https://ntfy.example.org", want: "ntfy.example.org was not found. Check the name",
			setUp: func(n *Notifier) {
				n.dial = func(context.Context, string, string) (net.Conn, error) {
					return nil, &net.DNSError{Err: "no such host", Name: "ntfy.example.org", IsNotFound: true}
				}
			}},
		{name: "no route", url: "http://192.0.2.1", want: "192.0.2.1 cannot be reached: no route to host.",
			setUp: func(n *Notifier) {
				n.dial = func(context.Context, string, string) (net.Conn, error) {
					return nil, &net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH}
				}
			}},
		{name: "anything else", url: "http://192.0.2.1", want: "for a reason that tapeshelf does not know (*errors.errorString)",
			setUp: func(n *Notifier) {
				n.dial = func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("token " + token) }
			}},
		{name: "400", url: echo(400), want: "has refused the message (status 400). Check the address of the topic"},
		{name: "401", url: echo(401), want: "has refused the sign-in (status 401). Check the access token"},
		{name: "403", url: echo(403), want: "does not allow this message (status 403). Check the access token"},
		{name: "404", url: echo(404), want: "does not know the address (status 404). Check the address of the topic"},
		{name: "413", url: echo(413), want: "too long"},
		{name: "429", url: echo(429), want: "too many messages (status 429)"},
		{name: "502", url: echo(502), want: "a problem of its own (status 502)"},
		{name: "a sign-in page", url: newWeb(t, false, answerWith(200, "<html>Sign in "+token)).URL, want: "has answered, but has not accepted the message."},
		{name: "unknown authority", url: trusted.URL, want: "SSL_CERT_DIR"},
		{name: "certificate for another name", url: "https://ntfy.example.org", want: "certificate for another name",
			setUp: func(n *Notifier) { n.roots, n.dial = roots, connectTo(other.Listener.Addr().String()) }},
		{name: "no TLS", url: strings.Replace(echo(200), "http:", "https:", 1), want: "does not speak TLS on this port. Use http://"},
		{name: "no HTTP", url: "http://" + (&mailServer{}).start(t).address, want: "did not get the message"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNotifier(t, "TAPESHELF_NTFY_URL="+tt.url+"/topic", withToken(t))
			if tt.setUp != nil {
				tt.setUp(n)
			}
			got := send(t, n, message, Ntfy)[0]
			if got.Status != Failed || !strings.Contains(got.Detail, tt.want) {
				t.Errorf("got %+v, want %q", got, tt.want)
			}
			if !strings.Contains(allLogs.String(), got.Detail[:20]) {
				t.Error("the log has nothing about it")
			}
		})
	}

	n := newNotifier(t, "TAPESHELF_NTFY_URL="+echo(403)+"/topic")
	if got := send(t, n, message, Ntfy)[0]; !strings.Contains(got.Detail, "It wants an access token: put one into a file") {
		t.Errorf("without a token: %+v", got)
	}
}

// net/http would keep the token on the way to another port of the same host.
func TestRedirectsAreNotFollowed(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		target := newWeb(t, false, answerWith(200, ntfyAnswer))
		from := newWeb(t, false, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/"+extraSecret, status)
		})
		address := from.Listener.Addr().String()
		n := newNotifier(t, "TAPESHELF_NTFY_URL="+from.URL+"/topic", withToken(t),
			"TAPESHELF_NOTIFY_URLS=generic+"+from.URL+"/"+extraSecret+",matrix://me:"+extraSecret+"@"+address+"/?rooms=!a:b&disableTLS=yes")
		results := send(t, n, message, Ntfy, Extra)
		if got := statuses(results); !slices.Equal(got, []Status{Failed, Failed}) || !strings.Contains(results[0].Detail, "redirects to "+target.URL+".") {
			t.Errorf("%d: %+v", status, results)
		}
		if strings.Contains(results[1].Detail, target.URL) || strings.Count(results[1].Detail, "redirects to another address") != 2 {
			t.Errorf("%d: %+v, want two redirects to an address that is not shown", status, results[1])
		}
		if got := target.requests(); len(got) > 0 {
			t.Errorf("%d: the target got %+v", status, got)
		}
	}
}

func TestMailServers(t *testing.T) {
	certificate, roots := certificate(t)
	for _, tt := range []struct {
		name    string
		server  *mailServer
		url     string // with the address in place of HOST
		trusts  bool
		noPass  bool
		want    string // empty for success
		command string // one that the server must have got
	}{
		{name: "STARTTLS", server: &mailServer{certificate: &certificate, auth: "PLAIN", user: "me"}, url: "smtp://me@HOST", trusts: true,
			command: "TLS MAIL FROM:<you@example.org> BODY=8BITMIME"},
		{name: "TLS from the start", server: &mailServer{certificate: &certificate, implicitTLS: true, auth: "LOGIN PLAIN", user: "me@example.org"},
			url: "smtps://me%40example.org@HOST", trusts: true, command: "TLS MAIL FROM:<me@example.org> BODY=8BITMIME"},
		{name: "only LOGIN", server: &mailServer{certificate: &certificate, auth: "LOGIN", user: "me"}, url: "smtp://me@HOST", trusts: true, command: "TLS AUTH LOGIN"},
		{name: "no TLS and no password", url: "smtp://HOST", command: "RCPT TO:<you@example.org>"},
		{name: "STARTTLS without a password", server: &mailServer{certificate: &certificate}, url: "smtp://HOST", trusts: true, command: "TLS RCPT TO:<you@example.org>"},

		{name: "password without TLS", server: &mailServer{auth: "PLAIN LOGIN", user: "me"}, url: "smtp://me@HOST", want: "offers no encryption on this port, so the password was not sent"},
		{name: "wrong password", server: &mailServer{certificate: &certificate, auth: "PLAIN", user: "somebody"}, url: "smtp://me@HOST", trusts: true,
			want: "has refused the sign-in (status 535). Check the user"},
		{name: "wrong password with LOGIN", server: &mailServer{certificate: &certificate, auth: "LOGIN", user: "somebody"}, url: "smtp://me@HOST", trusts: true,
			want: "has refused the sign-in (status 535). Check the user"},
		{name: "no password", url: "smtp://me@HOST", noPass: true, want: "no password. Put it into a file"},
		{name: "wants a sign-in", server: &mailServer{user: "me"}, url: "smtp://HOST", want: "has refused the sign-in (status 530). Put the user into the address"},
		{name: "unknown way to sign in", server: &mailServer{certificate: &certificate, auth: "GSSAPI"}, url: "smtp://me@HOST", trusts: true, want: "no way to sign in"},
		{name: "unknown authority", server: &mailServer{certificate: &certificate}, url: "smtp://HOST", want: "SSL_CERT_DIR"},
		{name: "unknown authority from the start", server: &mailServer{certificate: &certificate, implicitTLS: true}, url: "smtps://HOST", want: "SSL_CERT_DIR"},
		{name: "smtps for a port with STARTTLS", server: &mailServer{certificate: &certificate}, url: "smtps://HOST", trusts: true, want: "does not speak TLS on this port. Use smtp://"},
		{name: "sender", server: &mailServer{answers: map[string]string{"MAIL": "553 " + password}}, url: "smtp://HOST", want: "does not accept mail from you@example.org (status 553)"},
		{name: "recipient", server: &mailServer{answers: map[string]string{"RCPT": "550 no"}}, url: "smtp://HOST", want: "does not accept mail to you@example.org (status 550)"},
		{name: "greylisting", server: &mailServer{answers: map[string]string{"RCPT": "451 later"}}, url: "smtp://HOST", want: "(status 451). Try again in a few minutes"},
		{name: "content", server: &mailServer{answers: map[string]string{"DATA": "554 spam"}}, url: "smtp://HOST", want: "has refused the message (status 554)"},
		{name: "greeting", server: &mailServer{answers: map[string]string{"EHLO": "554 go away", "HELO": "554 go away"}}, url: "smtp://HOST", want: "has refused the message (status 554)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := cmp.Or(tt.server, &mailServer{}).start(t)
			environ := []string{"TAPESHELF_SMTP_URL=" + strings.Replace(tt.url, "HOST", server.address, 1), "TAPESHELF_MAIL_TO=you@example.org"}
			if !tt.noPass {
				environ = append(environ, withPassword(t))
			}
			n := newNotifier(t, environ...)
			if tt.trusts {
				n.roots = roots
			}
			got := send(t, n, message, Email)[0]
			lines, mails := server.received()
			if tt.want == "" && (got.Status != Sent || len(mails) != 1) || tt.want != "" && (got.Status != Failed || len(mails) != 0) || !strings.Contains(got.Detail, tt.want) {
				t.Errorf("got %+v and %d mails, want %q", got, len(mails), tt.want)
			}
			if tt.command != "" && !slices.Contains(lines, tt.command) {
				t.Errorf("the server got %q, want %q", lines, tt.command)
			}
			for _, line := range lines {
				if !strings.HasPrefix(line, "TLS ") {
					checkSecrets(t, "what went over the network without encryption", line)
					if strings.HasPrefix(line, "AUTH") {
						t.Errorf("a sign-in without encryption: %s", line)
					}
				}
			}
		})
	}
}

func TestOneDeadServiceDoesNotStopTheOthers(t *testing.T) {
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closed.Close()
	works := newWeb(t, false, answerWith(200, "ok"))
	n := newNotifier(t, "TAPESHELF_NTFY_URL=http://"+closed.Addr().String()+"/t",
		"TAPESHELF_NOTIFY_URLS=gotify://"+closed.Addr().String()+"/A"+extraSecret[:14]+"?disabletls=yes,nonsense://"+extraSecret+",logger://,telegram://"+extraSecret+",generic+"+works.URL)
	results := send(t, n, message, Ntfy, Extra)
	if got := statuses(results); !slices.Equal(got, []Status{Failed, PartlySent}) {
		t.Errorf("got %+v", results)
	}
	for _, want := range []string{
		"gotify (URL 1) has refused the connection.",
		"nonsense (URL 2) is not a service that tapeshelf can send to.",
		"logger (URL 3) is not a service",
		"The URL of telegram (URL 4) in TAPESHELF_NOTIFY_URLS is not complete or not valid.",
		"generic+http (URL 5) has accepted the message.",
	} {
		if !strings.Contains(results[1].Detail, want) {
			t.Errorf("the detail is %q, want %q", results[1].Detail, want)
		}
	}
	if len(works.requests()) != 1 {
		t.Error("the working service did not get the message")
	}
}

// inBubble runs f with a Notifier whose servers accept a connection and then say
// nothing.
func inBubble(t *testing.T, f func(t *testing.T, n *Notifier)) {
	environ := []string{"TAPESHELF_NTFY_URL=http://ntfy.lan/t", "TAPESHELF_SMTP_URL=smtp://mail.lan:465", "TAPESHELF_MAIL_TO=you@example.org",
		"TAPESHELF_NOTIFY_URLS=generic+http://hook.lan/" + extraSecret}
	synctest.Test(t, func(t *testing.T) {
		n := newNotifier(t, environ...)
		n.dial = func(context.Context, string, string) (net.Conn, error) {
			ours, _ := net.Pipe()
			return ours, nil
		}
		f(t, n)
	})
}

func TestEveryMessageHasATimeLimit(t *testing.T) {
	inBubble(t, func(t *testing.T, n *Notifier) {
		start := time.Now()
		results := send(t, n, message, Channels...)
		if took := time.Since(start); took != limit {
			t.Errorf("it took %v, want %v", took, limit)
		}
		for i, want := range []string{"ntfy.lan did not answer within 15 seconds.", "Port 465 usually needs smtps://", "generic+http did not answer within 15 seconds."} {
			if results[i].Status != Failed || !strings.Contains(results[i].Detail, want) {
				t.Errorf("got %+v, want %q", results[i], want)
			}
		}
	})
}

func TestNothingWaitsWhenTheServerStops(t *testing.T) {
	inBubble(t, func(t *testing.T, n *Notifier) {
		stopping, stop := context.WithCancel(t.Context())
		n.stopping = stopping
		start := time.Now()
		time.AfterFunc(time.Second, stop)
		for _, r := range send(t, n, message, Ntfy, Extra) {
			if r.Status != Failed || !strings.Contains(r.Detail, "tapeshelf is stopping") {
				t.Errorf("got %+v", r)
			}
		}
		// Email is the same, but has the hint about the port.
		send(t, n, message, Channels...)
		if took := time.Since(start); took != time.Second {
			t.Errorf("it took %v, want 1s", took)
		}
	})
}

// shoutrrr waits for ever for a mail server that has stopped to answer.
func TestAServiceThatHangsHoldsOnlyOneMessage(t *testing.T) {
	address, connected, count, release := hung(t)
	n := newNotifier(t, "TAPESHELF_NOTIFY_URLS=smtp://me:"+extraSecret+"@"+address+"/?from=a@example.org&to=b@example.org")
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-connected
		cancel()
	}()
	if got := statuses(sendUntil(ctx, t, n, message, Extra)); got[0] != Failed {
		t.Errorf("got %v", got)
	}
	// The second one waits for its turn. Without that it would connect in this time.
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if got := sendUntil(ctx, t, n, message, Extra); got[0].Status != Failed || !strings.Contains(got[0].Detail, "smtp did not answer") {
		t.Errorf("got %+v", got)
	}
	if got := count(); got != 1 {
		t.Errorf("there were %d connections, want 1", got)
	}
	release()
	n.extras[0].busy <- struct{}{} // the place is free again
}

// Reaches agrees with what Send says about a channel that is not set up.
func TestReaches(t *testing.T) {
	n := &Notifier{}
	for _, tt := range []struct {
		name     string
		settings config.NotificationSettings
		want     []Channel
	}{
		{"nothing is set up", config.NotificationSettings{}, nil},
		{"ntfy", config.NotificationSettings{NtfyURL: config.Address{Setting: config.Setting[string]{Value: "https://ntfy.example.org/tapes"}}}, []Channel{Ntfy}},
		{"a server without an address", config.NotificationSettings{SMTPURL: config.Address{Setting: config.Setting[string]{Value: "smtp.example.org:465"}}}, nil},
	} {
		var got []Channel
		for _, c := range []Channel{Ntfy, Email, Extra} {
			if n.Reaches(tt.settings, c) {
				got = append(got, c)
			}
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// The dial boundary proves the default ports without opening privileged ports.
func TestDefaultSMTPPorts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ scheme, port string }{{"smtp", "587"}, {"smtps", "465"}} {
		t.Run(tt.scheme, func(t *testing.T) {
			t.Parallel()
			n := newNotifier(t, "TAPESHELF_SMTP_URL="+tt.scheme+"://mail.example.org", "TAPESHELF_MAIL_TO=you@example.org")
			called := make(chan string, 1)
			n.dial = func(_ context.Context, network, address string) (net.Conn, error) {
				called <- network + " " + address
				return nil, syscall.ECONNREFUSED
			}
			if result := send(t, n, message, Email)[0]; result.Status != Failed {
				t.Errorf("the refused connection returned %+v", result)
			}
			select {
			case got := <-called:
				if want := "tcp mail.example.org:" + tt.port; got != want {
					t.Errorf("dial = %q, want %q", got, want)
				}
			default:
				t.Error("no connection was tried")
			}
		})
	}
}
