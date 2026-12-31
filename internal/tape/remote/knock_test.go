package remote

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

// knock lets a computer ask with a token that nobody knows. Each letter is another token.
func (h *hubRig) knock(token, name, from string) error {
	h.Helper()
	return h.hub.Knock(Arrival{From: from + ":50112", Sender: from, Computer: name, Program: "tapeshelf/test"}, Stranger{Hash: access.HashOf(token)})
}

// knocks returns the computers that the pages show.
func (h *hubRig) knocks() string {
	var all []string
	for _, k := range h.hub.State().Knocks {
		all = append(all, k.Name)
	}
	return strings.Join(all, " ")
}

func TestAComputerKnocks(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		told := 0
		h.hub.Tell(func() { told++ })
		first := time.Now()
		err := h.knock("a", "work\x1bshop\n", "192.0.2.40")
		code := access.HashOf("a").Code()
		wantCode(t, err, fault.Unauthorized, code)
		time.Sleep(time.Minute)
		if again := h.knock("a", "workshop", "192.0.2.40"); again.Error() != err.Error() {
			t.Errorf("the second answer differs, so the agent logs it again: %v", again)
		}
		s := h.hub.State()
		if len(s.Knocks) != 1 || told != 2 {
			t.Fatalf("the list is %+v, and the pages were told %d times", s.Knocks, told)
		}
		k := s.Knocks[0]
		if k.Name != "workshop" || k.From != "192.0.2.40" || k.Program != "tapeshelf/test" || k.Code != code || !k.First.Equal(first) || k.Last.Sub(first) != time.Minute || k.Before != "" {
			t.Errorf("the computer is %+v", k)
		}
		if s.Refused == nil || s.Refused.TokenCode != code {
			t.Errorf("the refusal is %+v", s.Refused)
		}

		// The page shows this one. Then the same token comes from somewhere else.
		if _, _, err := h.hub.Knocking(k.ID); err != nil {
			t.Error(err)
		}
		_ = h.knock("a", "workshop", "192.0.2.66")
		_, _, err = h.hub.Knocking(k.ID)
		wantCode(t, err, fault.NotFound, "Nothing was accepted")
		now := h.hub.State().Knocks
		if len(now) != 1 || now[0].ID == k.ID || now[0].Before != "192.0.2.40" || now[0].From != "192.0.2.66" || !now[0].First.Equal(first) {
			t.Errorf("after another address, the list is %+v", now)
		}
		_ = h.knock("a", "nas", "192.0.2.66")
		if again := h.hub.State().Knocks[0]; again.ID == now[0].ID || again.Before != "192.0.2.40" {
			t.Errorf("after another name, it is %+v", again)
		}

		// It is gone five minutes after its last try, also from an open page.
		id := h.hub.State().Knocks[0].ID
		told = 0
		time.Sleep(knockLife - time.Second)
		synctest.Wait()
		if told > 0 || h.knocks() != "nas" {
			t.Errorf("too early: %q", h.knocks())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if told != 1 || h.knocks() != "" {
			t.Errorf("the pages were told %d times, and have %q", told, h.knocks())
		}
		_, _, err = h.hub.Knocking(id)
		wantCode(t, err, fault.NotFound, "does not try to connect any more")
	})
}

// However many come, nobody loses a line, and neither the log nor the pages are busy with them.
func TestAFloodOfKnocks(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		told := 0
		h.hub.Tell(func() { told++ })
		_ = h.knock("mine", "workshop", "192.0.2.40")
		mine := h.hub.State().Knocks[0].ID
		var last error
		for i := range 500 {
			last = h.knock(fmt.Sprint("one address ", i), fmt.Sprint("a", i), "203.0.113.1")
		}
		if got := h.knocks(); got != "workshop a0 a1 a2" {
			t.Errorf("from one address: %s", got)
		}
		wantCode(t, last, fault.Unauthorized, "shows no more computers")
		// A home has more than one address with IPv6.
		for i := range 500 {
			_ = h.knock(fmt.Sprint("one network ", i), fmt.Sprint("b", i), fmt.Sprintf("2001:db8:0:1::%x", i+1))
		}
		for i := range 500 {
			_ = h.knock(fmt.Sprint("many ", i), fmt.Sprint("c", i), fmt.Sprintf("198.51.100.%d", i%250))
		}
		if got := h.knocks(); got != "workshop a0 a1 a2 b0 b1 b2 c0" {
			t.Errorf("from many addresses: %s", got)
		}
		if told != mostKnocks+1 {
			t.Errorf("the pages were told %d times", told)
		}
		time.Sleep(4 * time.Minute)
		_ = h.knock("mine", "workshop", "192.0.2.40")
		if h.hub.State().Knocks[0].ID != mine {
			t.Error("the computer that goes on has another line now")
		}
		time.Sleep(time.Minute)
		if got := h.knocks(); got != "workshop" {
			t.Errorf("after five minutes: %s", got)
		}
	})
}

func TestAnAcceptedKnock(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		_ = h.knock("a", "workshop", "192.0.2.40")
		k, hash, err := h.hub.Knocking(h.hub.State().Knocks[0].ID)
		if err != nil || hash != access.HashOf("a") {
			t.Fatalf("%+v, %v", k, err)
		}
		h.hub.Accepted(hash, "name a")
		_, _, err = h.hub.Knocking(k.ID)
		wantCode(t, err, fault.Conflict, "accepted already")
		// A request from a moment before does not make it a stranger again.
		_ = h.knock("a", "workshop", "192.0.2.40")
		if got := h.hub.State().Knocks[0]; got.Accepted.IsZero() || got.Token != "name a" {
			t.Errorf("it is %+v", got)
		}
		if _, err := h.arrive("a"); err != nil {
			t.Fatal(err)
		}
		if s := h.hub.State(); len(s.Knocks) != 0 || len(s.Agents) != 1 {
			t.Errorf("after it has connected: %+v", s)
		}
	})
}

func TestARevokedKnock(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		at := time.Now().Add(-time.Hour)
		err := h.hub.Knock(Arrival{From: "192.0.2.40:50112"}, Stranger{Hash: access.HashOf("a"), Revoked: at, Token: "old"})
		wantCode(t, err, fault.Unauthorized, "was revoked in tapeshelf on ")
		k := h.hub.State().Knocks[0]
		if !k.Revoked.Equal(at) || k.Token != "old" || k.From != "192.0.2.40" {
			t.Errorf("it is %+v", k)
		}
		_, hash, err := h.hub.Knocking(k.ID)
		wantCode(t, err, fault.Conflict, "was revoked")
		if hash != (access.TokenHash{}) {
			t.Error("the hash of a revoked token is there")
		}
	})
}

// Everybody can ask without a token. That fills neither the log nor the pages.
func TestAFloodWithoutAToken(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		var log bytes.Buffer
		h.hub.o.Log = slog.New(slog.NewTextHandler(&log, nil))
		told := 0
		h.hub.Tell(func() { told++ })
		for i := range 4 * 60 {
			h.hub.Refuse("", fmt.Sprint("192.0.2.", i), fault.New(fault.Unauthorized, "No token."))
			time.Sleep(time.Second)
		}
		if lines := strings.Count(log.String(), "was refused"); told != 4 || lines != 4 {
			t.Errorf("in four minutes, the pages were told %d times, and the log has %d lines", told, lines)
		}
		if r := h.hub.State().Refused; r == nil || r.From != "192.0.2.239" || time.Since(r.At) != time.Second {
			t.Errorf("the last one is not there: %+v", r)
		}
		// Whoever has a token is told each time.
		h.hub.Refuse("pc", "192.0.2.1", fault.New(fault.Conflict, "Another scope."))
		h.hub.Refuse("pc", "192.0.2.1", fault.New(fault.Conflict, "Another scope."))
		if told != 6 {
			t.Errorf("with a token, the pages were told %d times", told-4)
		}
	})
}

// A computer that has a line already can fill neither the log nor the pages either, whatever it says about
// itself and also with a token that was revoked.
func TestAFloodWithOneToken(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		var log bytes.Buffer
		h.hub.o.Log = slog.New(slog.NewTextHandler(&log, nil))
		told := 0
		h.hub.Tell(func() { told++ })
		flood := func(minutes int) {
			for i := range minutes * 60 {
				_ = h.knock("unknown", fmt.Sprint("a", i), fmt.Sprintf("192.0.2.%d", i%4))
				_ = h.hub.Knock(Arrival{From: "198.51.100.7:50112"}, Stranger{Hash: access.HashOf("revoked"), Revoked: time.Now().Add(-time.Hour), Token: "old"})
				time.Sleep(time.Second)
			}
		}
		flood(1)
		if lines := strings.Count(log.String(), "was refused"); told != 2 || lines != 2 {
			t.Errorf("in the first minute, the pages were told %d times, and the log has %d lines", told, lines)
		}
		if k := h.hub.State().Knocks; len(k) != 2 || k[0].Name != "a59" || k[0].From != "192.0.2.3" || time.Since(k[0].Last) != time.Second {
			t.Errorf("the list does not have the last try: %+v", k)
		}
		flood(3)
		if lines := strings.Count(log.String(), "was refused"); told != 8 || lines != 8 {
			t.Errorf("after four minutes, the pages were told %d times, and the log has %d lines", told, lines)
		}
	})
}
