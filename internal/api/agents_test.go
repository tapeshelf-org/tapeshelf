package api

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

const agentURL = "/api/v1/drive-agent"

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
	hub.Close()
	if err := <-served; err == nil {
		t.Error("the connection did not end")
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
