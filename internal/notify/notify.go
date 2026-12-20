// Package notify delivers messages to the user: through ntfy, by email, and to
// any other service that shoutrrr knows. It does not know why a message is sent
// or at what time of day.
//
// The errors of net/http and of shoutrrr contain addresses with tokens in them.
// So no text of another error leaves this package, also not for the log:
// explain.go has a sentence of our own for each kind of failure.
package notify

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// limit is how long one message to one service may take.
const limit = 15 * time.Second

// Channel is a way to reach the user.
type Channel string

const (
	Ntfy  Channel = "ntfy"  // the column Phone of the rules
	Email Channel = "email" // the column Email of the rules
	// Extra is all services in TAPESHELF_NOTIFY_URLS together.
	Extra Channel = "extra"
)

// Channels has every channel.
var Channels = []Channel{Ntfy, Email, Extra}

// Priority says how much a message may disturb. Only ntfy makes a difference:
// the priority of another service is a part of its URL.
type Priority int

const (
	Normal Priority = iota
	Low             // without sound, such as a weekly summary
	High            // such as a problem
)

// Message is what the user gets.
type Message struct {
	// Title is one line. It must say enough for a lock screen.
	Title string
	// Text may have several lines. ntfy gets at most its first 4000 bytes.
	Text     string
	Priority Priority
	// Link is the complete URL of a page of tapeshelf, or empty.
	Link string
}

// Status is what became of a message in one channel.
type Status string

const (
	Sent Status = "sent"
	// PartlySent is for Extra only: some of its services have the message.
	PartlySent Status = "partly_sent"
	Failed     Status = "failed"
	// NotConfigured means that the user has not set up the channel, so nothing is
	// wrong and nothing was tried.
	NotConfigured Status = "not_configured"
)

// Result is the result for one channel.
type Result struct {
	Channel Channel
	Status  Status
	// Detail is for the user: what answered, and what to check after a failure.
	// It has no secret.
	Detail string
}

// Sender sends messages. Notifier is the real one, and notifytest has one for
// tests.
type Sender interface {
	// Send sends m through all the given channels at the same time, and returns
	// their results in the same order. It returns after 15 seconds at the latest,
	// and earlier when ctx ends. A failure is already in the log. The error means
	// that the settings could not be read and nothing was sent.
	Send(ctx context.Context, m Message, to ...Channel) ([]Result, error)
}

// Notifier sends messages to what is configured at that moment. It is safe for
// concurrent use.
type Notifier struct {
	// stopping ends when the server stops, which does not wait for a message.
	stopping context.Context
	log      *slog.Logger
	settings func(context.Context) (config.Settings, error)
	secrets  config.Secrets
	extras   []extra

	// Tests replace these two.
	dial  func(ctx context.Context, network, address string) (net.Conn, error)
	roots *x509.CertPool // nil for the authorities of the system
}

var _ Sender = (*Notifier)(nil)

// New returns a Notifier. settings returns the settings in effect. When stopping
// ends, every message that is under way is given up.
func New(stopping context.Context, log *slog.Logger, settings func(context.Context) (config.Settings, error), secrets config.Secrets) *Notifier {
	return &Notifier{
		stopping: stopping,
		log:      log,
		settings: settings,
		secrets:  secrets,
		extras:   newExtras(secrets.NotifyURLs),
		dial:     (&net.Dialer{}).DialContext,
	}
}

// Send implements Sender.
func (n *Notifier) Send(ctx context.Context, m Message, to ...Channel) ([]Result, error) {
	current, err := n.settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("read where to send a notification: %w", err)
	}
	// A line break in the title would end the header that it is sent in.
	m.Title = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(m.Title, "?"), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	m.Text = strings.ToValidUTF8(m.Text, "?")

	results := make([]Result, len(to))
	var all sync.WaitGroup
	for i, channel := range to {
		all.Go(func() { results[i] = n.sendTo(ctx, channel, current.Notify, m) })
	}
	all.Wait()
	return results, nil
}

// Reaches reports whether a channel is set up, so that a message has a way to leave.
func (n *Notifier) Reaches(s config.NotificationSettings, channel Channel) bool {
	services, _ := n.services(channel, s, Message{})
	return len(services) > 0
}

// TestTitle is that of a test message.
const TestTitle = "Test from tapeshelf"

// Test sends a message that says that it is a test. It returns a *fault.Error if
// there is no such channel.
func (n *Notifier) Test(ctx context.Context, channel Channel) (Result, error) {
	if !slices.Contains(Channels, channel) {
		return Result{}, fault.Invalid("channel", "must be ntfy, email or extra.")
	}
	results, err := n.Send(ctx, Message{
		Title: TestTitle,
		Text:  "This is a test. Messages from tapeshelf reach you here.",
	}, channel)
	if err != nil {
		return Result{}, err
	}
	return results[0], nil
}

// service is one address that a message goes to.
type service struct {
	name string // how a sentence calls it, such as "ntfy.sh" or "gotify"
	// public means that the address is in the settings. That of an extra service
	// is a secret as a whole.
	public bool
	hints  hints
	// send returns when ctx ends, at the latest.
	send func(ctx context.Context) error
}

// services returns where a message of a channel goes, or else what the user has to set first.
func (n *Notifier) services(channel Channel, s config.NotificationSettings, m Message) (to []service, missing string) {
	switch channel {
	case Ntfy:
		return n.ntfy(s, m)
	case Email:
		return n.email(s, m)
	default: // Extra
		return n.extra(s, m)
	}
}

func (n *Notifier) sendTo(ctx context.Context, channel Channel, s config.NotificationSettings, m Message) Result {
	services, missing := n.services(channel, s, m)
	if len(services) == 0 {
		return Result{channel, NotConfigured, missing}
	}

	details := make([]string, len(services))
	failed := make([]bool, len(services))
	var all sync.WaitGroup
	for i, to := range services {
		all.Go(func() {
			err := n.try(ctx, to)
			if err == nil {
				details[i] = to.name + " has accepted the message." + to.hints.sent
				return
			}
			failed[i] = true
			details[i] = err.Error()
			n.log.WarnContext(ctx, "a notification was not delivered", "channel", channel, "reason", details[i])
		})
	}
	all.Wait()

	status := PartlySent
	if !slices.Contains(failed, true) {
		status = Sent
	} else if !slices.Contains(failed, false) {
		status = Failed
	}
	return Result{channel, status, strings.Join(details, " ")}
}

var errStopping = errors.New("the server stops")

// try sends to one service within the limit. Its error is a sentence for the user.
func (n *Notifier) try(ctx context.Context, to service) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(n.stopping, func() { cancel(errStopping) })()
	ctx, release := context.WithTimeout(ctx, limit)
	defer release()

	err := to.send(ctx)
	if err == nil {
		return nil
	}
	if known, ok := errors.AsType[problem](err); ok {
		return known
	}
	// What fails after the end is only a result of it.
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return explain(err, to)
}
