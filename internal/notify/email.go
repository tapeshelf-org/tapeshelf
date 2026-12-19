package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"time"

	shoutrrr "github.com/nicholas-fedor/shoutrrr/pkg/services/email/smtp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// Email does not go through shoutrrr. Its smtp service has no time limit after it
// is connected, goes on without encryption when the server offers none, and sends
// no Message-ID, which spam filters want.

func (n *Notifier) email(s config.NotificationSettings, m Message) (to []service, missing string) {
	switch {
	case s.SMTPURL.Value == "" && s.MailTo.Value == "":
		return nil, "Email is not set up. Set the mail server in " + s.SMTPURL.EnvVar + " and the recipient in " + s.MailTo.EnvVar + "."
	case s.SMTPURL.Value == "":
		return nil, "No mail server is set. Set it in " + s.SMTPURL.EnvVar + "."
	case s.MailTo.Value == "":
		return nil, "No recipient is set for email. Set it in " + s.MailTo.EnvVar + "."
	}
	name := "The mail server"
	u, err := url.Parse(s.SMTPURL.Value)
	if err == nil {
		name = u.Hostname()
	}
	signIn := "Check the user in the address, and the password in the file that TAPESHELF_SMTP_PASSWORD_FILE names. Some providers want a password that is made for one app."
	if err == nil && u.User.Username() == "" {
		signIn = "Put the user into the address, as in smtps://user@host:465, and the password into a file that TAPESHELF_SMTP_PASSWORD_FILE names."
	}
	return []service{{
		name:   name,
		public: true,
		hints: hints{
			sent:    " If it does not arrive, look into the spam folder of " + s.MailTo.Value + ".",
			address: "Check the address and the port of the mail server.",
			signIn:  signIn,
			noTLS:   "Use smtp:// instead of smtps://, which also encrypts if the server can, or the port for smtps://, usually 465.",
		},
		send: func(ctx context.Context) error {
			if err != nil {
				return problem("The address of the mail server is not valid.") // config has checked it
			}
			return n.sendMail(ctx, u, s.MailTo.Value, m)
		},
	}}, ""
}

// sendMail hands one message to a mail server. smtps:// uses TLS from the start.
// smtp:// uses STARTTLS if the server offers it, and goes on without encryption
// only if there is no password to protect.
func (n *Notifier) sendMail(ctx context.Context, server *url.URL, to string, m Message) error {
	host, user, password := server.Hostname(), server.User.Username(), n.secrets.SMTPPassword
	if user != "" && !password.IsSet() {
		return problem("There is a user for " + host + ", but no password. Put it into a file and name the file in TAPESHELF_SMTP_PASSWORD_FILE.")
	}
	fromTheStart := server.Scheme == "smtps"
	port := server.Port()
	switch {
	case port != "":
	case fromTheStart:
		port = "465"
	default:
		port = "587" // for programs that hand in mail; 25 is for servers
	}

	raw, err := n.dial(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	defer raw.Close()
	// net/smtp knows no context.
	defer context.AfterFunc(ctx, func() { raw.Close() })()
	conn, encryption := raw, &tls.Config{ServerName: host, RootCAs: n.roots}
	if fromTheStart {
		conn = tls.Client(conn, encryption)
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		if port == "465" && !fromTheStart && ctx.Err() != nil {
			return problem(host + " did not answer. Port 465 usually needs smtps:// instead of smtp://.")
		}
		return err
	}
	// Extension would hide an error of it.
	if err := client.Hello("localhost"); err != nil {
		return err
	}
	if !fromTheStart {
		if offered, _ := client.Extension("STARTTLS"); offered {
			if err := client.StartTLS(encryption); err != nil {
				return err
			}
		} else if user != "" {
			return problem(host + " offers no encryption on this port, so the password was not sent. " +
				"Turn on TLS in the mail server, or remove the user from the address if it takes mail without a sign-in.")
		}
	}
	if user != "" {
		auth, err := signIn(client, user, password.Reveal(), host)
		if err != nil {
			return err
		}
		if err := client.Auth(auth); err != nil {
			return err
		}
	}

	// There is no setting for the sender. Most servers take only the address that
	// belongs to the user. Without one, the user writes to themselves.
	from := to
	if address, err := mail.ParseAddress(user); err == nil {
		from = address.Address
	}
	if err := client.Mail(from); err != nil {
		return refusedAddress(err, host, "from", from)
	}
	if err := client.Rcpt(to); err != nil {
		return refusedAddress(err, host, "to", to)
	}
	body, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := body.Write(compose(m, from, to, time.Now())); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	// The server has the message now, so nothing after this is a failure, and
	// nothing is worth waiting for.
	client.Text.PrintfLine("QUIT")
	return nil
}

// signIn chooses a way to sign in that the server offers. The connection is
// encrypted.
func signIn(client *smtp.Client, user, password, host string) (smtp.Auth, error) {
	_, offered := client.Extension("AUTH")
	ways := strings.Fields(strings.ToUpper(offered))
	switch {
	case slices.Contains(ways, "PLAIN"):
		return smtp.PlainAuth("", user, password, host), nil
	case slices.Contains(ways, "LOGIN"):
		return shoutrrr.LoginAuth(user, password, host), nil
	}
	return nil, problem(host + " offers no way to sign in that tapeshelf knows, which are PLAIN and LOGIN. Check the port; 465 and 587 are usual.")
}

// refusedAddress explains the answer to the sender or the recipient.
func refusedAddress(err error, host, direction, address string) error {
	answer, ok := errors.AsType[*textproto.Error](err)
	if !ok || answer.Code < 500 || answer.Code == 530 {
		return err
	}
	return problem(fmt.Sprintf("%s does not accept mail %s %s (status %d). Check the address, and whether the server wants a user and a password.",
		host, direction, address, answer.Code))
}

// compose returns the message with its headers.
func compose(m Message, from, to string, now time.Time) []byte {
	var b bytes.Buffer
	// Encode returns words of at most 75 characters with a space between them. A
	// line must not be longer than 998.
	subject := strings.ReplaceAll(mime.QEncoding.Encode("utf-8", m.Title), "?= =?", "?=\r\n =?")
	_, domain, _ := strings.Cut(from, "@")
	for _, header := range [][2]string{
		{"From", (&mail.Address{Name: "tapeshelf", Address: from}).String()},
		{"To", (&mail.Address{Address: to}).String()},
		{"Subject", subject},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + rand.Text() + "@" + domain + ">"},
		{"Auto-Submitted", "auto-generated"}, // so that nobody's absence is reported back
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		fmt.Fprintf(&b, "%s: %s\r\n", header[0], header[1])
	}
	b.WriteString("\r\n")
	// Neither fails, because a Buffer does not.
	text := quotedprintable.NewWriter(&b)
	text.Write([]byte(withLink(m) + "\n"))
	text.Close()
	return b.Bytes()
}
