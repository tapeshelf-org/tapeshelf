package notices

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notifytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// home is a watcher with two events, whose notices the test sets: "problem", which is urgent
// and repeated, and "tape_needed", which waits for the morning.
type home struct {
	t        *testing.T
	store    *store.Store
	bus      *events.Bus
	settings *settings.Service
	recorder *notifytest.Recorder
	sender   notify.Sender
	stop     func()

	mu               sync.Mutex
	problems, others []Notice
	fails            error // of the question about problems
	onceADay         bool
	notReady         bool
}

// inHome runs f in a bubble that begins at 12:00 in the time zone of the test.
func inHome(t *testing.T, f func(h *home)) {
	synctest.Test(t, func(t *testing.T) {
		h := &home{t: t, store: storetest.New(t), recorder: &notifytest.Recorder{Status: map[notify.Channel]notify.Status{}}}
		h.sender = h.recorder
		h.until("12:00")
		h.start()
		defer func() { h.stop() }()
		f(h)
	})
}

// start begins a process on the store.
func (h *home) start() {
	h.t.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + h.t.TempDir(), "TAPESHELF_BASE_URL=https://tapes.example.org"})
	if err == nil {
		h.settings, err = settings.Open(h.t.Context(), cfg, h.store)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	h.bus = events.New()
	several := func(what string) func(int, []string) string {
		return func(n int, apart []string) string {
			return strings.TrimSpace(fmt.Sprint(n, " ", what, " ", strings.Join(apart, " ")))
		}
	}
	w := Watcher{
		Log: slog.New(slog.DiscardHandler), Store: h.store, Bus: h.bus, Sender: h.sender, Settings: h.settings.Get,
		Ready: func(context.Context) (bool, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return !h.notReady, nil
		},
		Events: []Event{
			{
				Name: config.EventProblem, Priority: notify.High, Urgent: true, EveryMorning: true, Several: several("problems"), Page: "/problems",
				Find: func(context.Context, Moment) ([]Notice, error) {
					h.mu.Lock()
					defer h.mu.Unlock()
					return slices.Clone(h.problems), h.fails
				},
			},
			{
				Name: config.EventTapeNeeded, OnceADay: h.onceADay, Several: several("tapes"), Page: "/jobs",
				Find: func(context.Context, Moment) ([]Notice, error) {
					h.mu.Lock()
					defer h.mu.Unlock()
					return slices.Clone(h.others), nil
				},
			},
		},
	}
	ctx, cancel := context.WithCancel(h.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx)
	}()
	h.stop = func() {
		cancel()
		<-done
	}
	h.pass(5 * time.Second)
}

func (h *home) restart() {
	h.t.Helper()
	h.stop()
	h.start()
}

// set changes what is so, and publishes that something has changed.
func (h *home) set(which *[]Notice, all ...Notice) {
	h.mu.Lock()
	*which = all
	h.mu.Unlock()
	h.bus.Publish(events.JobUpdated{})
	h.pass(5 * time.Second)
}

// answer sets what comes of a message in a channel.
func (h *home) answer(c notify.Channel, s notify.Status) {
	h.recorder.Change(func() { h.recorder.Status[c] = s })
}

func (h *home) locked(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
}

func (h *home) change(values settings.Changes) {
	h.t.Helper()
	current, err := h.settings.Get(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err = h.settings.Update(h.t.Context(), current.Version, values, nil); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// until sleeps until the clock on the wall shows a time the next time, and 5 seconds more.
func (h *home) until(clock string) {
	h.t.Helper()
	at, err := time.Parse("15:04", clock)
	if err != nil {
		h.t.Fatal(err)
	}
	now := time.Now()
	h.pass(schedule.Daily{Hour: at.Hour(), Minute: at.Minute()}.Due(now, now).Sub(now) + 5*time.Second)
}

// want compares the messages since the last call with "title > channels".
func (h *home) want(when string, want ...string) {
	h.t.Helper()
	var got []string
	for _, m := range h.recorder.Take() {
		got = append(got, fmt.Sprint(m.Title, " > ", m.To))
	}
	if !slices.Equal(got, want) {
		h.t.Errorf("%s: the messages are %q, want %q", when, got, want)
	}
}

func one(key string) Notice {
	return Notice{Key: key, Page: "/" + key, Message: Text("about "+key, "text of "+key)}
}

const (
	everywhere = " > [ntfy email extra]" // the rule for problems
	phone      = " > [ntfy extra]"       // the rule for tapes
)

func TestANoticeIsToldOnce(t *testing.T) {
	inHome(t, func(h *home) {
		h.set(&h.others, one("a"))
		got := h.recorder.Take()
		want := []notifytest.Message{{
			Message: notify.Message{Title: "about a", Text: "text of a", Link: "https://tapes.example.org/a"},
			To:      []notify.Channel{notify.Ntfy, notify.Extra},
		}}
		if !reflect.DeepEqual(got, want) {
			h.t.Errorf("%+v, want %+v", got, want)
		}
		h.pass(24 * time.Hour)
		h.restart()
		h.want("after a day and a restart")
		h.set(&h.others, one("a"), one("b"))
		h.want("another one", "about b"+phone)
		h.set(&h.others)
		h.pass(time.Hour)
		h.set(&h.others, one("a"))
		h.want("a key that never means something else")

		back := one("c")
		back.Returns = true
		h.set(&h.others, back)
		h.set(&h.others)
		h.pass(5 * time.Minute)
		h.set(&h.others, back)
		h.want("gone for five minutes", "about c"+phone)
		h.set(&h.others)
		h.pass(time.Hour)
		h.set(&h.others, back)
		h.want("gone for an hour", "about c"+phone)
	})
}

func TestQuietHours(t *testing.T) {
	inHome(t, func(h *home) {
		h.until("23:30")
		h.set(&h.problems, one("p"))
		h.set(&h.others, one("a"), one("b"), one("over in the night"))
		h.want("in the quiet hours", "about p"+everywhere)
		h.until("03:00") // after midnight
		h.set(&h.others, one("a"), one("b"))
		h.restart()
		h.until("06:59")
		h.want("in the night")
		h.pass(time.Minute)
		h.want("in the morning", "about p"+everywhere, "2 tapes"+phone)
		h.set(&h.problems)

		h.change(settings.Changes{"notify.quiet_from": "23:00", "notify.quiet_to": "23:00"})
		h.until("23:30")
		h.set(&h.others, one("without quiet hours"))
		h.want("the same time twice", "about without quiet hours"+phone)

		h.change(settings.Changes{"notify.quiet_from": "13:00", "notify.quiet_to": "15:00"})
		h.until("14:00")
		h.set(&h.others, one("nap"))
		h.want("in the afternoon")
		h.until("15:00")
		h.want("after it", "about nap"+phone)
	})
}

func TestOneMessageForSeveral(t *testing.T) {
	inHome(t, func(h *home) {
		var all []Notice
		for n := range 12 {
			all = append(all, one(fmt.Sprint("p", n)))
		}
		h.set(&h.problems, all...)
		got := h.recorder.Take()
		if len(got) != 1 || got[0].Title != "12 problems" || got[0].Link != "https://tapes.example.org/problems" || got[0].Priority != notify.High ||
			!strings.HasPrefix(got[0].Text, "about p0\ntext of p0\n\nabout p1\n") || !strings.HasSuffix(got[0].Text, "text of p9\n\nAnd 2 more.") {
			h.t.Errorf("%+v", got)
		}
	})
}

// A notice apart is not counted with the others, but named in the title.
func TestANoticeApart(t *testing.T) {
	inHome(t, func(h *home) {
		away := one("away")
		away.Apart = "and switch on pc"
		h.set(&h.others, one("a"), away, one("b"))
		h.want("at once", "2 tapes and switch on pc"+phone)
	})
}

func TestAProblemIsRepeatedEveryMorning(t *testing.T) {
	inHome(t, func(h *home) {
		once := one("failed")
		once.Once = true
		h.set(&h.problems, one("p"), once)
		h.want("at once", "2 problems"+everywhere)
		h.until("06:30")
		h.want("in the night")
		h.until("07:00")
		h.want("the first morning", "about p"+everywhere)
		h.until("06:30")
		h.set(&h.problems, one("p"), one("early"))
		h.want("just before the morning", "about early"+everywhere)
		h.until("07:00")
		h.want("the second morning", "about p"+everywhere)
		h.until("07:00")
		h.want("the third morning", "2 problems"+everywhere)
		h.set(&h.problems)
		h.pass(72 * time.Hour)
		h.want("after the end")
	})
}

// Only what has failed is tried again, and not for ever.
func TestAChannelThatFails(t *testing.T) {
	inHome(t, func(h *home) {
		h.answer(notify.Email, notify.Failed)
		h.answer(notify.Extra, notify.PartlySent)
		h.until("08:00")
		h.set(&h.problems, one("p"))
		h.want("the first try", "about p"+everywhere)
		h.pass(50 * time.Second)
		h.want("too early")
		h.pass(20 * time.Second)
		h.want("after a minute", "about p > [email]")
		h.restart()
		h.want("after a restart")
		h.until("06:00")
		h.want("until it is given up", slices.Repeat([]string{"about p > [email]"}, len(pauses)-1)...)
		h.until("07:00")
		h.want("in the morning", "about p"+everywhere)
		h.answer(notify.Email, notify.Sent)
		h.pass(2 * time.Minute)
		h.want("it works again", "about p > [email]")
		h.pass(6 * time.Hour)
		h.want("all channels have it")

		h.answer(notify.Ntfy, notify.Failed)
		h.answer(notify.Extra, notify.NotConfigured)
		h.set(&h.others, one("a"))
		h.want("a tape", "about a"+phone)
		h.set(&h.others)
		h.pass(6 * time.Hour)
		h.want("the tape was changed before the next try")
	})
}

// Nothing was sent if the settings cannot be read.
func TestSendingIsNotPossible(t *testing.T) {
	inHome(t, func(h *home) {
		h.recorder.Change(func() { h.recorder.Err = errors.New("disk") })
		h.set(&h.others, one("a"))
		h.recorder.Change(func() { h.recorder.Err = nil })
		h.want("with an error")
		h.pass(2 * time.Minute)
		h.want("after a minute", "about a"+phone)
	})
}

// crash copies the database while a message is on its way.
type crash struct {
	notify.Sender
	t          *testing.T
	from, copy *store.Store
}

func (c *crash) Send(ctx context.Context, m notify.Message, to ...notify.Channel) ([]notify.Result, error) {
	c.copy = storetest.AfterCrash(c.t, c.from)
	return c.Sender.Send(ctx, m, to...)
}

func TestACrashBeforeTheResultIsStored(t *testing.T) {
	inHome(t, func(h *home) {
		h.stop()
		c := &crash{Sender: h.recorder, t: h.t, from: h.store}
		h.sender = c
		h.start()
		h.set(&h.problems, one("p"))
		h.want("before the crash", "about p"+everywhere)
		h.stop()
		h.store, h.sender = c.copy, h.recorder
		h.start()
		h.pass(12 * time.Hour)
		h.want("the message may have arrived")
		h.until("07:00")
		h.want("in the morning", "about p"+everywhere)
	})
}

func TestOffForAWeek(t *testing.T) {
	inHome(t, func(h *home) {
		h.set(&h.problems, one("p"), one("q"))
		h.set(&h.others, one("a"))
		h.want("before", "2 problems"+everywhere, "about a"+phone)
		h.stop()
		h.pass(7 * 24 * time.Hour)
		h.until("02:00")
		h.problems = append(h.problems, one("new"))
		h.start()
		h.want("switched on in the night", "about new"+everywhere)
		h.until("07:00")
		h.want("in the morning", "3 problems"+everywhere)
	})
}

func TestReminder(t *testing.T) {
	inHome(t, func(h *home) {
		h.until("22:00")
		h.set(&h.others, one("a"))
		h.want("at first", "about a"+phone)
		n := one("a")
		n.SnoozedUntil = new(time.Now().Add(2 * time.Hour))
		h.set(&h.others, n)
		h.pass(time.Hour)
		h.stop()
		h.others = []Notice{one("a")} // the engine forgets the time when it has come
		h.start()
		h.want("too early")
		h.pass(70 * time.Minute)
		h.want("at the time that the user has chosen", "about a"+phone)
		h.pass(24 * time.Hour)
		h.want("only once")

		p := one("p")
		h.set(&h.problems, p)
		p.SnoozedUntil = new(time.Now().Add(48 * time.Hour))
		h.set(&h.problems, p)
		h.want("a problem", "about p"+everywhere)
		h.pass(40 * time.Hour)
		h.want("no repetition while it is snoozed")
	})
}

func TestWhatIsNotTold(t *testing.T) {
	inHome(t, func(h *home) {
		late, short, unsure := one("late"), one("short"), one("unsure")
		late.Grace, short.Untold, unsure.Unsure = 5*time.Minute, true, true
		h.set(&h.others, late, short, unsure)
		h.want("at first")
		h.pass(5 * time.Minute)
		h.want("after the grace", "about late"+phone)
		h.set(&h.others, late, one("short"))
		h.want("the rule was changed")

		// Nobody knows for an hour whether it is still so.
		folder := one("folder")
		folder.Returns = true
		h.set(&h.others, folder)
		h.want("a folder", "about folder"+phone)
		h.set(&h.others, Notice{Key: "folder", Unsure: true})
		h.pass(time.Hour)
		h.set(&h.others, folder)
		h.want("it is the same one")

		h.change(settings.Changes{"notify.rules": []config.NotifyRule{{Event: config.EventTapeNeeded}}})
		h.set(&h.others, folder, one("switched off"))
		h.change(settings.Changes{"notify.rules": []config.NotifyRule{{Event: config.EventTapeNeeded, Email: true}}})
		h.set(&h.others, folder, one("switched off"), one("new"))
		h.want("old ones do not follow", "about new > [email extra]")

		h.locked(func() { h.notReady = true })
		h.set(&h.others, one("during the setup"))
		h.want("before the end of the setup")
	})
}

// Before its time, only a reminder that somebody has asked for is sent.
func TestNotBefore(t *testing.T) {
	inHome(t, func(h *home) {
		at := func(key string, in time.Duration) Notice {
			n := one(key)
			n.NotBefore = time.Now().Add(in)
			return n
		}
		later, reminded, wrong := at("later", 5*time.Hour), at("reminded", 5*time.Hour), at("wrong clock", 48*time.Hour)
		reminded.SnoozedUntil = new(time.Now().Add(time.Hour))
		h.set(&h.others, later, reminded, wrong, at("past", -time.Hour))
		h.want("at first", "2 tapes"+phone)
		h.pass(time.Hour)
		h.want("the reminder", "about reminded"+phone)
		h.pass(3 * time.Hour)
		h.want("too early")
		h.pass(time.Hour)
		h.want("its time", "about later"+phone)
	})
}

func TestOnceADay(t *testing.T) {
	inHome(t, func(h *home) {
		h.stop()
		h.onceADay = true
		h.start()
		h.set(&h.others, one("a"))
		h.want("the first", "about a"+phone)
		h.set(&h.others, one("a"), one("b"))
		h.set(&h.others, one("a"), one("b"), one("c"))
		h.until("06:50")
		h.want("the same day")
		h.until("07:00")
		h.want("in the morning", "2 tapes"+phone)
	})
}

func TestAnErrorHoldsUpNothingElse(t *testing.T) {
	inHome(t, func(h *home) {
		h.set(&h.problems, one("p"))
		h.want("before", "about p"+everywhere)
		h.locked(func() { h.fails = errors.New("disk") })
		h.set(&h.others, one("a"))
		h.want("with an error", "about a"+phone)
		h.locked(func() { h.fails = nil })
		h.pass(2 * time.Minute)
		h.want("it is still the same problem")
	})
}

// The clock on the wall decides, also on the two days on which it changes.
func TestClock(t *testing.T) {
	warsaw, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		from, to, at string
		quiet        bool
		morning      string // the next one
	}{
		{"23:00", "07:00", "2026-12-18 22:59", false, "2026-12-19 07:00"},
		{"23:00", "07:00", "2026-12-18 23:00", true, "2026-12-19 07:00"},
		{"23:00", "07:00", "2026-12-19 06:59", true, "2026-12-19 07:00"},
		{"23:00", "07:00", "2026-12-19 07:00", false, "2026-12-20 07:00"},
		{"00:00", "08:30", "2026-12-19 00:00", true, "2026-12-19 08:30"},
		{"08:00", "16:00", "2026-12-19 12:00", true, "2026-12-19 16:00"}, // somebody who works at night
		{"09:00", "09:00", "2026-12-19 09:00", false, "2026-12-20 07:00"},
		{"00:00", "00:00", "2026-12-19 03:00", false, "2026-12-19 07:00"},
		{"23:00", "07:00", "2026-03-29 06:30", true, "2026-03-29 07:00"}, // the night has 7 hours
		{"23:00", "07:00", "2026-10-25 06:30", true, "2026-10-25 07:00"}, // and 9 hours
		{"23:00", "02:30", "2026-03-29 03:10", false, "2026-03-29 03:30"},
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", tt.at, warsaw)
		if err != nil {
			t.Fatal(err)
		}
		s := config.NotificationSettings{QuietFrom: config.Setting[string]{Value: tt.from}, QuietTo: config.Setting[string]{Value: tt.to}}
		if got := Quiet(s, now); got != tt.quiet {
			t.Errorf("%s to %s, %s: quiet is %t", tt.from, tt.to, tt.at, got)
		}
		if got := Morning(s).Due(now, now).Format("2006-01-02 15:04"); got != tt.morning {
			t.Errorf("%s to %s, %s: the next morning is %s, want %s", tt.from, tt.to, tt.at, got, tt.morning)
		}
	}
}

func TestChannels(t *testing.T) {
	s := config.NotificationSettings{Rules: []config.NotifyRule{{Event: config.EventWeeklySummary, Email: true}, {Event: config.EventProblem}}}
	if got := Channels(RuleOf(s, config.EventWeeklySummary)); got != nil {
		t.Errorf("the summary is switched off and goes to %s", got)
	}
	s.WeeklySummary.Value = true
	if got, want := Channels(RuleOf(s, config.EventWeeklySummary)), []notify.Channel{notify.Email, notify.Extra}; !slices.Equal(got, want) {
		t.Errorf("the summary goes to %s, want %s", got, want)
	}
	if got := Channels(RuleOf(s, config.EventProblem)); got != nil {
		t.Errorf("a rule without a tick goes to %s", got)
	}
}

// What became of the last message is there after a restart, for each channel by itself.
func TestTheLastMessageOfAChannel(t *testing.T) {
	inHome(t, func(h *home) {
		last := func(when string, want ...string) {
			t.Helper()
			all, err := LastOf(h.t.Context(), h.store)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, l := range all {
				got = append(got, fmt.Sprintf("%s %s %s: %s, again %t", l.At.Format("15:04"), l.Channel, l.Status, l.Title, l.Retries))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: %q, want %q", when, got, want)
			}
		}
		last("before the first message")
		h.answer(notify.Email, notify.Failed)
		h.answer(notify.Extra, notify.NotConfigured)
		h.set(&h.problems, one("p"))
		h.restart()
		last("a channel fails", "12:00 email failed: about p, again true", "12:00 ntfy sent: about p, again false")
		h.set(&h.problems)
		last("nobody needs the message any more", "12:00 email failed: about p, again false", "12:00 ntfy sent: about p, again false")
		h.pass(time.Hour)
		if err := Remember(h.t.Context(), h.store, notify.TestTitle, []notify.Result{{Channel: notify.Email, Status: notify.Sent}}); err != nil {
			t.Fatal(err)
		}
		last("a test", "13:00 email sent: Test from tapeshelf, again false", "12:00 ntfy sent: about p, again false")
		h.pass(40 * 24 * time.Hour)
		last("after the notices are forgotten", "13:00 email sent: Test from tapeshelf, again false", "12:00 ntfy sent: about p, again false")
	})
}
