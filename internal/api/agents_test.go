package api

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
)

const (
	agentURL  = "/api/v1/drive-agent"
	agentsURL = "/api/v1/drive-agents"
)

// The test of the whole way, with a real server and the registry, is in test/e2e.
func TestADriveAgentConnects(t *testing.T) {
	t.Parallel()
	synctest.Test(t, connects)
}

func connects(t *testing.T) {
	c := newClient(t, app.Versions{})
	hub := remote.NewHub(remote.HubOptions{Log: slog.New(slog.DiscardHandler), Valid: func(context.Context, string) error { return nil }})
	defer hub.Close()
	c.api.app.UseDriveAgents(hub)
	agent := access.Caller{Name: "garage", Via: access.ViaToken, Scope: access.Drive, Token: "tok_garage"}
	c.want(http.StatusOK, `{"computers":[],"refused":null,"ended":null,"knocking":[]}`, "GET", agentsURL, "")

	// Without a token for a drive, and the refusal is kept for Settings › Drives.
	c.wantError(http.StatusForbidden, "forbidden_scope", "GET", agentURL, "", "Connection", "Upgrade", "Upgrade", remote.Upgrade)
	if r := hub.State().Refused; r == nil || r.Code != fault.ForbiddenScope {
		t.Errorf("the refusal = %+v", r)
	}

	c.caller = agent
	// A proxy that does not pass the upgrade on.
	details := c.wantError(http.StatusUpgradeRequired, "upgrade_required", "GET", agentURL, "")
	if details["protocol"] != float64(remote.Protocol) {
		t.Errorf("details = %v", details)
	}
	c.wantError(http.StatusUpgradeRequired, "upgrade_required", "GET", agentURL, "", "Connection", "keep-alive, Upgrade", "Upgrade", "tapeshelf-drive/2")
	if r := hub.State().Refused; r == nil || r.Name != "garage" || !strings.Contains(r.Reason, "version 2 of the protocol") {
		t.Errorf("the refusal = %+v", r)
	}

	// With both, the connection belongs to the Hub.
	end, there := net.Pipe()
	served := make(chan error, 1)
	go func() {
		a := remote.NewAgent(remote.AgentOptions{Log: slog.New(slog.DiscardHandler),
			Drives: func(context.Context) ([]tape.Drive, error) { return nil, nil }, Computer: remote.Computer{Name: "garage"}})
		served <- a.Serve(there)
	}()
	rec := upgrade(t, c, end)
	if rec.Code != http.StatusSwitchingProtocols || rec.Header().Get("Upgrade") != remote.Upgrade {
		t.Fatalf("the answer = %d %v", rec.Code, rec.Header())
	}
	synctest.Wait()
	if s := hub.State().Agents[0]; s.Name != "garage" || s.Computer.Name != "garage" {
		t.Errorf("the state = %+v", s)
	}
	// Settings › Drives has the same.
	c.caller = accesstest.Owner
	var agents DriveAgents
	if err := json.Unmarshal(c.call("GET", agentsURL, "").Body.Bytes(), &agents); err != nil {
		t.Fatal(err)
	}
	if len(agents.Computers) != 1 || agents.Computers[0].Name != "garage" || agents.Computers[0].Token != "garage" || agents.Refused == nil ||
		agents.Refused.Code != fault.UpgradeRequired || agents.Ended != nil {
		t.Errorf("GET /drive-agents = %+v", agents)
	}
	hub.Close()
	if err := <-served; err == nil {
		t.Error("the connection did not end")
	}
}

// TestADriveAgentWithoutAToken asks through a proxy that lets the request pass without a sign-in, as it
// has to, and past it. Nobody signs in there, so the answer is about the token. Every other address
// says what is wrong with the proxy.
func TestADriveAgentWithoutAToken(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	hub := remote.NewHub(remote.HubOptions{Log: slog.New(slog.DiscardHandler), Valid: func(context.Context, string) error { return nil }})
	defer hub.Close()
	c.api.app.UseDriveAgents(hub)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_TRUSTED_PROXY=192.0.2.5"})
	if err != nil {
		t.Fatal(err)
	}
	gate := access.NewGate(func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) },
		func(context.Context, string) (access.Caller, error) {
			return access.Caller{}, fault.New(fault.Unauthorized, "The API token is wrong or was revoked.")
		}, "")
	const missing = "The token of the computer with the drive is missing or wrong."
	for _, tt := range []struct{ from, url, authorization, want string }{
		{"192.0.2.5", agentURL, "", missing},
		{"192.0.2.5", agentURL, "Bearer something", missing}, // no token of tapeshelf, so it can be one of the proxy
		{"192.0.2.9", agentURL, "", missing},
		{"192.0.2.5", agentURL, "Bearer ts_old", "The API token is wrong or was revoked."},
		{"192.0.2.5", "/api/v1/jobs", "", "The reverse proxy did not say who is signed in."},
		{"192.0.2.9", "/api/v1/jobs", "", "Sign in through the reverse proxy, or send an API token."},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", tt.url, nil)
		r.RemoteAddr = tt.from + ":50112"
		if tt.authorization != "" {
			r.Header.Set("Authorization", tt.authorization)
		}
		rec := httptest.NewRecorder()
		requestid.Middleware(gate.Middleware(c.api)).ServeHTTP(rec, r)
		var got struct {
			Error struct{ Code, Message string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%v: %s", err, rec.Body)
		}
		if rec.Code != http.StatusUnauthorized || got.Error.Code != "unauthorized" || !strings.HasPrefix(got.Error.Message, tt.want) {
			t.Errorf("%+v: %d %+v", tt, rec.Code, got.Error)
		}
		if refused := hub.State().Refused; tt.url == agentURL && (refused == nil || refused.Reason != got.Error.Message) {
			t.Errorf("%+v: Settings › Drives has %+v", tt, refused)
		}
	}
	// The owner still reads in the log what the proxy did.
	if log := c.log.String(); !strings.Contains(log, "must send the header Remote-User once with a user") {
		t.Errorf("the log = %s", log)
	}
}

// upgrade sends the request for a connection, whose answer gets conn.
func upgrade(t *testing.T, c *client, conn net.Conn) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), "GET", agentURL, nil)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", remote.Upgrade)
	rec := hijackable{httptest.NewRecorder(), conn}
	requestid.Middleware(accesstest.As(c.caller, c.api)).ServeHTTP(rec, r)
	_, pattern := c.api.mux.Handler(r)
	if err := c.spec.check(pattern, r, "", rec.ResponseRecorder); err != nil {
		t.Error(err)
	}
	return rec.ResponseRecorder
}

// hijackable is a recorder whose connection can be taken.
type hijackable struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (h hijackable) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

// A computer with a drive and its spool, in JSON.
func TestDriveAgentsInJSON(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 18, 19, 2, 0, 0, time.UTC)
	s := remote.HubState{
		Agents: []remote.AgentState{{
			Name: "Workshop drive", From: "192.0.2.40:50112", Program: "tapeshelf/0.9.0", Since: at,
			Computer: remote.Computer{Name: "workshop", Version: "0.9.0", LTFS: "2.4.8.1", Scheme: "http", Power: &remote.PowerState{Failed: "It is still on."}}, Sent: 1_210e9, Took: 19516 * time.Second,
			Drives: []remote.OfferState{{
				Info:  tape.DriveInfo{Serial: "HU10427XJK", Vendor: "HP", Model: "Ultrium 3000", Device: "/dev/nst0", Generation: 5, Computer: "workshop"},
				Spool: 200e9, Disk: &remote.DiskSpeed{Alone: 231e6, Both: 182e6}, Work: remote.Writing,
			}},
		}},
		Ended: &remote.Event{At: at.Add(-time.Hour), Name: "Workshop drive", From: "192.0.2.40:50100", Computer: "workshop", Reason: "the other side does not answer"},
		Knocks: []remote.Knock{
			{ID: "knock_1", Name: "garage", Program: "tapeshelf/0.9.0", From: "192.0.2.41", Proxy: "192.0.2.5", Before: "192.0.2.42", Code: "K7QF-3MXA-P2TD", First: at, Last: at.Add(time.Minute)},
			{ID: "knock_2", From: "192.0.2.43", Code: "A7QF-3MXA-P2TD", First: at, Last: at, Revoked: at.Add(-time.Hour), Token: "old"},
		},
	}
	status := switchoff.Status{At: at.Add(time.Hour), Job: 57}
	got, err := json.Marshal(DriveAgents{Computers: each(s.Agents, func(c remote.AgentState) DriveComputer { return toDriveComputer(c, status) }), Refused: toAgentEvent(s.Refused), Ended: toAgentEvent(s.Ended), Knocking: each(s.Knocks, toKnocking)})
	want := `{"computers":[{"name":"workshop","token":"Workshop drive","address":"192.0.2.40:50112","program":"tapeshelf/0.9.0","connected_at":"2026-12-18T19:02:00Z",` +
		`"connecting":false,"version":"0.9.0","ltfs":"2.4.8.1","scheme":"http","sent_bytes":1210000000000,"sent_seconds":19516,"drives":[{"id":"HU10427XJK","vendor":"HP",` +
		`"model":"Ultrium 3000","generation":"lto5","device":"/dev/nst0","spool_bytes":200000000000,"without_spool":"","disk_alone_bytes_per_second":231000000,` +
		`"disk_both_bytes_per_second":182000000,"work":"write","refusal":""}],` +
		`"power_off":{"switching":false,"at":"2026-12-18T20:02:00Z","job":57,"problem":"It is still on."}}],"refused":null,"ended":{"at":"2026-12-18T18:02:00Z","token":"Workshop drive",` +
		`"address":"192.0.2.40:50100","computer":"workshop","code":"","reason":"the other side does not answer"},` +
		`"knocking":[{"id":"knock_1","name":"garage","program":"tapeshelf/0.9.0","address":"192.0.2.41","proxy":"192.0.2.5","address_before":"192.0.2.42","code":"K7QF-3MXA-P2TD",` +
		`"first_at":"2026-12-18T19:02:00Z","last_at":"2026-12-18T19:03:00Z","revoked_at":null,"accepted_at":null,"token":""},` +
		`{"id":"knock_2","name":"","program":"","address":"192.0.2.43","proxy":"","address_before":"","code":"A7QF-3MXA-P2TD",` +
		`"first_at":"2026-12-18T19:02:00Z","last_at":"2026-12-18T19:02:00Z","revoked_at":"2026-12-18T18:02:00Z","accepted_at":null,"token":"old"}]}`
	if err != nil || string(got) != want {
		t.Errorf("%v\n%s, want\n%s", err, got, want)
	}
	if err := newClient(t, app.Versions{}).spec.checkSchema("DriveAgents", want); err != nil {
		t.Error(err)
	}
}

// TestAcceptAComputer lets a computer knock through the gate, with a token that nobody knows here, and
// accepts it. test/e2e has the whole way.
func TestAcceptAComputer(t *testing.T) {
	t.Parallel()
	c := newClient(t, app.Versions{})
	log := &strings.Builder{}
	hub := remote.NewHub(remote.HubOptions{Log: slog.New(slog.NewTextHandler(log, nil)), Valid: func(context.Context, string) error { return nil }})
	defer hub.Close()
	c.api.app.UseDriveAgents(hub)
	tokens := token.New(slog.New(slog.NewTextHandler(log, nil)), c.store)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_TRUSTED_PROXY=192.0.2.5"})
	if err != nil {
		t.Fatal(err)
	}
	gate := access.NewGate(func(context.Context) (config.Settings, error) { return cfg.WithUI(nil) }, tokens.Caller, "")
	secret := access.NewSecret()
	knock := func() string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "GET", agentURL, nil)
		r.RemoteAddr = "192.0.2.5:50112"
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("X-Forwarded-For", "192.0.2.99, 192.0.2.41") // the first one is of the other side
		r.Header.Set("User-Agent", "tapeshelf/test")
		r.Header.Set(remote.ComputerHeader, "garage")
		rec := httptest.NewRecorder()
		requestid.Middleware(gate.Middleware(c.api)).ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusUpgradeRequired {
			t.Errorf("a knock answers %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	list := func() []KnockingComputer {
		t.Helper()
		var agents DriveAgents
		if err := json.Unmarshal(c.call("GET", agentsURL, "").Body.Bytes(), &agents); err != nil {
			t.Fatal(err)
		}
		return agents.Knocking
	}
	code := access.HashOf(secret).Code()
	if body := knock(); !strings.Contains(body, code) || !strings.Contains(body, "Settings › Drives") {
		t.Errorf("the computer is told %s", body)
	}
	all := list()
	if len(all) != 1 || all[0].Name != "garage" || all[0].Address != "192.0.2.41" || all[0].Proxy != "192.0.2.5" || all[0].Code != code || all[0].Program != "tapeshelf/test" {
		t.Fatalf("the list is %+v", all)
	}
	accept := agentsURL + "/knocking/" + all[0].ID + "/accept"
	c.caller = access.Caller{Name: "script", Via: access.ViaToken, Scope: access.Manage, Token: "tok_script"}
	c.wantError(http.StatusForbidden, "forbidden_scope", "POST", accept, "")
	c.caller = accesstest.Owner
	c.wantError(http.StatusNotFound, "not_found", "POST", agentsURL+"/knocking/knock_other/accept", "")

	rec := c.call("POST", accept, "")
	var accepted Token
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || rec.Code != http.StatusCreated || accepted.Name != "garage, accepted" || len(accepted.Scopes) != 1 || accepted.Scopes[0] != access.Drive {
		t.Fatalf("the answer is %d %s, %v", rec.Code, rec.Body, err)
	}
	c.wantError(http.StatusConflict, "conflict", "POST", accept, "")
	if all := list(); len(all) != 1 || all[0].AcceptedAt == nil || all[0].Token != accepted.Name {
		t.Errorf("after that, the list is %+v", all)
	}
	// Now the token counts: what is wrong with the request is only the upgrade.
	if body := knock(); !strings.Contains(body, "upgrade_required") {
		t.Errorf("the accepted computer is told %s", body)
	}

	c.call("DELETE", "/api/v1/tokens/"+accepted.ID, "")
	if body := knock(); !strings.Contains(body, "was revoked in tapeshelf on ") {
		t.Errorf("after it was revoked, the computer is told %s", body)
	}
	all = list()
	if len(all) != 1 || all[0].RevokedAt == nil || all[0].Token != accepted.Name {
		t.Fatalf("a revoked one is %+v", all)
	}
	c.wantError(http.StatusConflict, "conflict", "POST", agentsURL+"/knocking/"+all[0].ID+"/accept", "")
	hash := access.HashOf(secret)
	for _, text := range []string{log.String(), c.log.String()} {
		if strings.Contains(text, secret) || strings.Contains(text, hex.EncodeToString(hash[:4])) {
			t.Errorf("the log has the token or its hash:\n%s", text)
		}
	}
}

// powerSwitch is that of a computer in a test.
type powerSwitch struct{ pressed int }

func (*powerSwitch) Usable() error          { return nil }
func (p *powerSwitch) Press() error         { p.pressed++; return nil }
func (*powerSwitch) Release() (bool, error) { return true, nil }

// The button for a computer with drives. test/e2e has the whole way.
func TestPowerOffComputer(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		hub := remote.NewHub(remote.HubOptions{Log: slog.New(slog.DiscardHandler), Valid: func(context.Context, string) error { return nil }})
		defer hub.Close()
		w.app.UseDriveAgents(hub)
		connect := func(name string, power remote.PowerSwitch) {
			// It has the drive of the workshop, so a job there is a job of this computer.
			agent := remote.NewAgent(remote.AgentOptions{Log: slog.New(slog.DiscardHandler), Computer: remote.Computer{Name: name}, Power: power, Drives: w.sim.Find})
			main, end := net.Pipe()
			go func() { _ = agent.Serve(end) }()
			t.Cleanup(func() { agent.Shutdown(context.Background()) })
			w.must(hub.Accept(t.Context(), remote.Arrival{Token: name, Name: name, Upgrade: remote.Upgrade}, func() (net.Conn, error) { return main, nil }))
			jobtest.Settle()
		}
		button := &powerSwitch{}
		connect("no thanks", nil)
		connect("my workshop", button)

		w.wantError(404, "not_found", "POST", agentsURL+"/nobody/poweroff", "")
		w.wantError(409, "conflict", "POST", agentsURL+"/no%20thanks/poweroff", "")
		if body := w.call("POST", agentsURL+"/no%20thanks/poweroff", "").Body.String(); !strings.Contains(body, "docs/install.md") {
			t.Errorf("a computer that does not allow it answers %s", body)
		}
		id := w.job("POST", jobsURL, writeJob).ID
		if details := w.wantError(409, "drive_busy", "POST", agentsURL+"/my%20workshop/poweroff", ""); details["job"] != float64(id) {
			t.Errorf("details = %v, want the job %d", details, id)
		}
		w.job("POST", jobURL(id, "/cancel"), "")
		if button.pressed != 0 {
			t.Error("it was switched off all the same")
		}
		w.want(204, "", "POST", agentsURL+"/my%20workshop/poweroff", "")
		if button.pressed != 1 {
			t.Errorf("it was asked %d times", button.pressed)
		}
		jobtest.Settle()
		var agents DriveAgents
		w.must(json.Unmarshal(w.call("GET", agentsURL, "").Body.Bytes(), &agents))
		if c := agents.Computers; c[0].PowerOff != nil || c[1].PowerOff == nil || !c[1].PowerOff.Switching || c[1].Drives[0].Work != "" || c[1].Drives[0].Refusal == "" {
			t.Errorf("GET /drive-agents = %+v", agents)
		}
	})
}
