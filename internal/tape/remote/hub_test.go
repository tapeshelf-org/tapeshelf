package remote

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// hubRig is the main program with its Hub, and a shelf for the drives of the computers.
type hubRig struct {
	*testing.T
	hub   *Hub
	shelf *fake.Shelf

	mu      sync.Mutex
	revoked map[string]error
}

func newHubRig(t *testing.T) *hubRig {
	h := &hubRig{T: t, revoked: map[string]error{}}
	h.hub = NewHub(HubOptions{Log: quiet, Valid: func(_ context.Context, token string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.revoked[token]
	}})
	t.Cleanup(h.hub.Close)
	var err error
	h.shelf, err = fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// fake connects a simulated drive.
func (h *hubRig) fake(serial string) *fake.Drive {
	h.Helper()
	d, err := h.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5, Speed: fake.Instant})
	if err != nil {
		h.Fatal(err)
	}
	return d
}

// visit is a computer with drives.
type visit struct {
	agent *Agent
	line  *line
	ends  chan error // of Agent.Serve, if it was connected
}

// arrive lets a computer connect with a token.
func (h *hubRig) arrive(token string, drives ...tape.Drive) (*visit, error) {
	h.Helper()
	return h.come(token, nil, drives)
}

// arriveWith is arrive for a computer that allows to be switched off.
func (h *hubRig) arriveWith(token string, power PowerSwitch, drives ...tape.Drive) *visit {
	h.Helper()
	v, err := h.come(token, power, drives)
	if err != nil {
		h.Fatal(err)
	}
	return v
}

func (h *hubRig) come(token string, power PowerSwitch, drives []tape.Drive) (*visit, error) {
	h.Helper()
	v := &visit{line: newLine(), ends: make(chan error, 1)}
	v.agent = NewAgent(AgentOptions{Log: quiet, Computer: Computer{Name: "pc " + token, Start: "one"}, Power: power,
		Drives: func(context.Context) ([]tape.Drive, error) { return drives, nil }})
	h.Cleanup(func() { v.agent.Shutdown(context.Background()) })
	err := h.hub.Accept(h.Context(), Arrival{Token: token, Name: "name " + token, From: "from " + token, Upgrade: Upgrade, Program: "tapeshelf/test"},
		func() (net.Conn, error) {
			agent, main := v.line.way(h.T)
			go func() { v.ends <- v.agent.Serve(agent) }()
			return main, nil
		})
	synctest.Wait()
	return v, err
}

// serials returns those of the drives that a source has.
func serials(t *testing.T, source func(context.Context) ([]tape.Drive, error)) []string {
	t.Helper()
	found, err := source(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, d := range found {
		all = append(all, d.Info().Serial)
	}
	return all
}

func wantCode(t *testing.T, err error, code fault.Code, says string) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, says) {
		t.Errorf("%v, want %s with %q", err, code, says)
	}
}

func TestTheHubRefusesWhatItDoesNotSpeak(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		upgraded := false
		for upgrade, says := range map[string]string{
			"":                    "If it comes through a reverse proxy",
			"websocket":           "If it comes through a reverse proxy",
			"tapeshelf-drive/2":   "The older one is this tapeshelf",
			"Tapeshelf-Drive/0":   "The older one is the computer with the drive",
			"tapeshelf-drive/one": "version one of the protocol",
		} {
			err := h.hub.Accept(t.Context(), Arrival{Token: "t", Upgrade: upgrade, From: "pc"}, func() (net.Conn, error) {
				upgraded = true
				return nil, errors.New("never")
			})
			wantCode(t, err, fault.UpgradeRequired, says)
			if r := h.hub.State().Refused; r == nil || r.Code != fault.UpgradeRequired || r.From != "pc" || !strings.Contains(r.Reason, says) {
				t.Errorf("the refusal is %+v", r)
			}
		}
		if upgraded {
			t.Error("a refused request was upgraded")
		}
		// Others may come after it.
		if _, err := h.arrive("t", h.fake("HU1")); err != nil || len(h.hub.State().Agents) != 1 {
			t.Errorf("%v, %+v", err, h.hub.State())
		}
	})
}

// One computer for a token: a second one waits until the first does not answer any more.
func TestOneConnectionForAToken(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		first, err := h.arrive("t", h.fake("HU1"))
		h.ok(err)
		_, err = h.arrive("t", h.fake("HU2"))
		wantCode(t, err, fault.Conflict, "from from t since")
		if got := serials(t, h.hub.Drives); !slices.Equal(got, []string{"HU1"}) {
			t.Errorf("the drives are %v", got)
		}

		first.line.hold(true) // its computer sleeps
		start := time.Now()
		third, err := h.arrive("t", h.fake("HU3"))
		h.ok(err)
		if took := time.Since(start); took < h.hub.answer || took > h.hub.answer+time.Second {
			t.Errorf("it took %v", took)
		}
		s := h.hub.State()
		if got := serials(t, h.hub.Drives); len(s.Agents) != 1 || !slices.Equal(got, []string{"HU3"}) || s.Ended == nil || !strings.Contains(s.Ended.Reason, "did not answer") {
			t.Errorf("the drives are %v, and the state is %+v", got, s)
		}
		first.line.hold(false)
		third.agent.Shutdown(t.Context())
	})
}

func (h *hubRig) ok(err error) {
	h.Helper()
	if err != nil {
		h.Fatal(err)
	}
}

func TestARevokedTokenEndsTheConnection(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		v, err := h.arrive("t", h.fake("HU1"))
		h.ok(err)
		// The catalog cannot say, which is no reason to end it.
		h.mu.Lock()
		h.revoked["t"] = errors.New("the database is locked")
		h.mu.Unlock()
		time.Sleep(time.Minute)
		if len(h.hub.State().Agents) != 1 {
			t.Fatal("the connection has ended")
		}
		h.mu.Lock()
		h.revoked["t"] = fault.New(fault.Unauthorized, "revoked")
		h.mu.Unlock()
		select {
		case err := <-v.ends:
			if err == nil {
				t.Error("the connection has ended without an error")
			}
		case <-time.After(h.hub.look + time.Second):
			t.Fatal("the connection goes on")
		}
		synctest.Wait()
		if s := h.hub.State(); len(s.Agents) != 0 || s.Ended == nil || s.Ended.Reason != "its token was revoked" || s.Ended.Name != "name t" || s.Ended.Silent {
			t.Errorf("the state is %+v", s)
		}
	})
}

// A computer that sleeps ends its connection with a reason that Settings › Drives can explain.
func TestAComputerThatSleeps(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		v, err := h.arrive("t", h.fake("HU1"))
		h.ok(err)
		v.line.hold(true)
		time.Sleep(time.Minute)
		synctest.Wait()
		if s := h.hub.State(); len(s.Agents) != 0 || s.Ended == nil || !s.Ended.Silent || s.Ended.Reason != errSilent.Error() || s.Ended.Computer != "pc t" {
			t.Errorf("the state is %+v", s.Ended)
		}
		v.line.hold(false)
	})
}

// Each drive comes once: the NAS keeps its own, and the first computer to offer one keeps it.
func TestEachDriveOnce(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		local, other := h.fake("NAS1"), h.fake("HU2")
		source := func(context.Context) ([]tape.Drive, error) { return []tape.Drive{local}, nil }
		all := func(ctx context.Context) ([]tape.Drive, error) {
			found, err := h.hub.Beside(source)(ctx)
			if err != nil {
				return nil, err
			}
			there, err := h.hub.Drives(ctx)
			return append(found, there...), err
		}
		_, err := h.arrive("one", local, other)
		h.ok(err)
		_, err = h.arrive("two", other, h.fake("HU3"))
		h.ok(err)
		if got := serials(t, all); !slices.Equal(got, []string{"NAS1", "HU2", "HU3"}) {
			t.Errorf("the drives are %v", got)
		}
		left := map[string]string{}
		for _, a := range h.hub.State().Agents {
			if a.Connecting || a.Computer.Start != "one" || a.Program != "tapeshelf/test" {
				t.Errorf("%+v", a)
			}
			for _, d := range a.Drives {
				left[a.Name+" "+d.Info.Serial] = d.Left
			}
		}
		if !strings.Contains(left["name one NAS1"], "This computer has a drive with the same serial number") ||
			!strings.Contains(left["name two HU2"], "is connected since earlier: from one") ||
			left["name one HU2"] != "" || left["name two HU3"] != "" {
			t.Errorf("left out: %q", left)
		}
		// The same Drive each time, as the registry needs it.
		first, err := h.hub.Drives(t.Context())
		h.ok(err)
		second, err := h.hub.Drives(t.Context())
		h.ok(err)
		if !slices.Equal(first, second) {
			t.Error("the drives are others each time")
		}
	})
}

// A drive that still finishes what an earlier connection has begun is left out until then.
func TestABusyDriveComesLater(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		real := h.fake("HU1")
		tp, err := h.shelf.AddTape(fake.TapeOptions{Generation: 5})
		h.ok(err)
		h.ok(real.Insert(tp))
		slow := &slowErase{Drive: real, begun: make(chan struct{}), release: make(chan struct{})}
		v, err := h.arrive("t", slow)
		h.ok(err)
		found, err := h.hub.Drives(t.Context())
		h.ok(err)
		status, err := real.Status(t.Context())
		h.ok(err)
		erased := make(chan error, 1)
		go func() { erased <- found[0].Erase(t.Context(), status.Tape.Cartridge) }()
		<-slow.begun
		v.line.cut()
		if err := <-erased; !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("Erase = %v", err)
		}
		<-v.ends
		synctest.Wait()

		// The same computer connects again.
		again := &visit{line: newLine(), ends: make(chan error, 1)}
		h.ok(h.hub.Accept(t.Context(), Arrival{Token: "t", Upgrade: Upgrade}, func() (net.Conn, error) {
			agent, main := again.line.way(t)
			go func() { again.ends <- v.agent.Serve(agent) }()
			return main, nil
		}))
		synctest.Wait()
		if got := serials(t, h.hub.Drives); len(got) != 0 {
			t.Errorf("the drives are %v", got)
		}
		if d := h.hub.State().Agents[0].Drives; len(d) != 1 || d[0].Work != Erasing || !strings.Contains(d[0].Left, "still finishes") {
			t.Errorf("the drive is %+v", d)
		}
		// Settings › Drives hears at once that it is not busy any more.
		var told atomic.Int32
		h.hub.Tell(func() { told.Add(1) })
		close(slow.release)
		synctest.Wait()
		if d := h.hub.State().Agents[0].Drives; told.Load() == 0 || len(d) != 1 || d[0].Work != "" || d[0].Left != "" {
			t.Errorf("told %d times, and the drive is %+v", told.Load(), d)
		}
		if got := serials(t, h.hub.Drives); !slices.Equal(got, []string{"HU1"}) {
			t.Errorf("the drives are %v after the erase", got)
		}
	})
}

// slowErase takes until release.
type slowErase struct {
	tape.Drive
	begun, release chan struct{}
}

func (d *slowErase) Erase(ctx context.Context, cartridge string) error {
	close(d.begun)
	<-d.release
	return d.Drive.Erase(context.WithoutCancel(ctx), cartridge)
}

func TestCloseEndsEverything(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		var all []*visit
		for _, token := range []string{"one", "two"} {
			v, err := h.arrive(token)
			h.ok(err)
			all = append(all, v)
		}
		h.hub.Close()
		for _, v := range all {
			if err := <-v.ends; err == nil {
				t.Error("a connection goes on")
			}
		}
		_, err := h.arrive("three")
		wantCode(t, err, fault.Conflict, "tapeshelf stops")
	})
}

// A computer that tapeshelf has switched off is told apart from one that has gone.
func TestTheHubSwitchesOff(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		goes func(h *hubRig, v *visit) // after it has agreed
		off  bool
	}{
		"the agent ends in good order": {func(h *hubRig, v *visit) { v.agent.Shutdown(h.Context()) }, true},
		"the line just goes silent":    {func(_ *hubRig, v *visit) { v.line.hold(true); time.Sleep(usual.patience / 2) }, true},
		// It says that it is still on, and its connection ends later for another reason.
		"it stays on": {func(h *hubRig, v *visit) {
			time.Sleep(usual.patience + time.Second)
			if p := h.hub.State().Agents[0].Computer.Power; p.Failed == "" || p.Off {
				h.Errorf("the computer says %+v", p)
			}
			v.agent.Shutdown(h.Context())
		}, false},
	} {
		in(t, func(t *testing.T) {
			h := newHubRig(t)
			var told atomic.Int32
			h.hub.Tell(func() { told.Add(1) })
			b := &button{}
			v := h.arriveWith("t", b, h.fake("HU1"))
			before := told.Load()
			h.ok(h.hub.PowerOff(t.Context(), "name t"))
			synctest.Wait()
			if pressed, _ := b.times(); pressed != 1 || told.Load() == before {
				t.Errorf("%s: pressed %d times, told %d times", name, pressed, told.Load()-before)
			}
			s := h.hub.State()
			if d := s.Agents[0].Drives[0]; d.Work != PoweringOff || !strings.Contains(d.Left, "switches the computer off") || len(serials(t, h.hub.Drives)) != 0 {
				t.Errorf("%s: the drive is %+v", name, d)
			}
			if len(s.Off) != 0 {
				t.Errorf("%s: it is off before its connection has ended: %v", name, s.Off)
			}
			c.goes(h, v)
			synctest.Wait()
			s = h.hub.State()
			at, off := s.Off["pc t"]
			if len(s.Agents) != 0 || off != c.off || s.Ended == nil || (s.Ended.Reason == switchedOff) != c.off || off && (s.Ended.Silent || !at.Equal(s.Ended.At)) {
				t.Errorf("%s: %+v, %+v", name, s, s.Ended)
			}
			// It is on again.
			h.arriveWith("t", b, h.fake("HU2"))
			if s := h.hub.State(); len(s.Off) != 0 || len(s.Agents) != 1 {
				t.Errorf("%s: after it has come back: %+v", name, s)
			}
		})
	}
}

// Nobody is switched off who is not meant, or does not agree.
func TestTheHubDoesNotSwitchOff(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		h := newHubRig(t)
		b := &button{}
		h.arriveWith("one", b, h.fake("HU1"))
		_, err := h.arrive("two", h.fake("HU2"))
		h.ok(err)
		wantCode(t, h.hub.PowerOff(t.Context(), "nobody"), fault.NotFound, "No computer")
		if err := h.hub.PowerOff(t.Context(), "name two"); !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("a computer that does not allow it: %v", err)
		}
		b.mu.Lock()
		b.broken = errors.New("the folder is missing")
		b.mu.Unlock()
		if err := h.hub.PowerOff(t.Context(), "name one"); err == nil || !strings.Contains(err.Error(), "the folder is missing") {
			t.Errorf("a computer that cannot: %v", err)
		}
		if s := h.hub.State(); len(s.Agents) != 2 || len(s.Off) != 0 {
			t.Errorf("%+v", s)
		}
	})
}
