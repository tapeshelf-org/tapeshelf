package remote

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
)

// Reach is how an Agent finds the main program.
type Reach struct {
	// Server is the address of tapeshelf, http or https, as a person opens it.
	Server *url.URL
	// Token is the secret of a token with the scope drive.
	Token string
	// Program is the name and version of this program, for the header User-Agent.
	Program string
	// Computer is the name of this computer, for a person who has to recognise it before there is a
	// connection. Run sets it.
	Computer string
	// Dial opens a connection. nil is a net.Dialer. With https, TLS goes over it.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// TLS is the configuration for https. nil checks the certificate with the certificates of the
	// system, which SSL_CERT_DIR can name.
	TLS *tls.Config
	// Status is told nil when the Agent has a connection, and why not after each try that failed and
	// at the end of a connection. It may be nil.
	Status func(error)
}

// Refused is the answer of the main program when it does not want a connection.
type Refused struct {
	Status  int
	Code    string
	Message string
}

func (r *Refused) Error() string {
	return fmt.Sprintf("tapeshelf has refused the connection with %d %s: %s", r.Status, r.Code, r.Message)
}

// The waits between two tries.
const (
	firstWait = 5 * time.Second
	longWait  = time.Minute
)

// Run connects to the main program again and again, until ctx ends or Shutdown is called. A refusal
// is logged once, and again only when it is another one. Call Shutdown after the end of ctx: a
// connection that runs goes on until then.
func (a *Agent) Run(ctx context.Context, r Reach) {
	a.mu.Lock()
	r.Computer = a.o.Computer.Name
	a.o.Computer.Scheme = r.Server.Scheme // for Settings › Drives, which warns about http
	a.mu.Unlock()
	if r.Server.Scheme == "http" {
		a.o.Log.Warn("the connection to tapeshelf is not encrypted: everybody in the network can read the token and the files", "server", r.Server.String())
	}
	if access.IsSecret(r.Token) {
		a.o.Log.Info("the token of this computer has a code: tapeshelf shows the same one if somebody has to accept this computer there", "code", access.HashOf(r.Token).Code())
	}
	status := func(err error) {
		if r.Status != nil {
			r.Status(err)
		}
	}
	// Shutdown ends a try too.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(a.limit, cancel)()
	wait := firstWait
	var said string // the last refusal or failure that was logged
	for ctx.Err() == nil {
		conn, err := r.open(ctx)
		if err == nil {
			a.o.Log.Info("connected to tapeshelf", "server", r.Server.String())
			status(nil)
			err = a.Serve(conn)
			status(err)
			if errors.Is(err, ErrStopping) {
				return
			}
			a.o.Log.Warn("the connection to tapeshelf has ended", "err", err)
			said, wait = "", firstWait
		} else if status(err); err.Error() != said && ctx.Err() == nil {
			said = err.Error()
			if refused, ok := errors.AsType[*Refused](err); ok {
				a.o.Log.Error("tapeshelf does not take this computer, and it tries again", "status", refused.Status, "code", refused.Code, "reason", refused.Message)
			} else {
				a.o.Log.Warn("cannot connect to tapeshelf, and tries again", "server", r.Server.String(), "err", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, longWait)
	}
}

// open opens a connection and asks for the upgrade.
func (r Reach) open(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	host, port := r.Server.Hostname(), r.Server.Port()
	if port == "" {
		port = "80"
		if r.Server.Scheme == "https" {
			port = "443"
		}
	}
	dial := r.Dial
	if dial == nil {
		dial = (&net.Dialer{KeepAlive: 15 * time.Second}).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	conn, err = r.upgrade(ctx, conn, host)
	if !stop() && err == nil {
		conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (r Reach) upgrade(ctx context.Context, conn net.Conn, host string) (net.Conn, error) {
	if r.Server.Scheme == "https" {
		c := &tls.Config{}
		if r.TLS != nil {
			c = r.TLS.Clone()
		}
		c.ServerName, c.NextProtos = host, []string{"http/1.1"}
		secure := tls.Client(conn, c)
		if err := secure.HandshakeContext(ctx); err != nil {
			return conn, err
		}
		conn = secure
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.Server.JoinPath("/api/v1/drive-agent").String(), nil)
	if err != nil {
		return conn, err
	}
	req.Header.Set("Authorization", "Bearer "+r.Token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", Upgrade)
	req.Header.Set("User-Agent", r.Program)
	if name := claim(r.Computer); name != "" {
		req.Header.Set(ComputerHeader, name)
	}
	if err := req.Write(conn); err != nil {
		return conn, err
	}
	in := bufio.NewReader(conn)
	res, err := http.ReadResponse(in, req)
	if err != nil {
		return conn, err
	}
	if res.StatusCode == http.StatusSwitchingProtocols {
		return readFirst(conn, in), nil
	}
	defer res.Body.Close()
	refused := &Refused{Status: res.StatusCode, Message: res.Status}
	var body struct {
		Error struct{ Code, Message string }
	}
	if text, err := io.ReadAll(io.LimitReader(res.Body, 64<<10)); err == nil && json.Unmarshal(text, &body) == nil && body.Error.Message != "" {
		refused.Code, refused.Message = body.Error.Code, fit(body.Error.Message, longestError)
	}
	return conn, refused
}

// buffered is a connection of which a part was read already.
type buffered struct {
	net.Conn
	in *bufio.Reader
}

// readFirst returns a connection that first gives what in has read from conn already.
func readFirst(conn net.Conn, in *bufio.Reader) net.Conn {
	if in == nil || in.Buffered() == 0 {
		return conn
	}
	return buffered{conn, in}
}

func (b buffered) Read(p []byte) (int, error) {
	if b.in.Buffered() > 0 {
		return b.in.Read(p)
	}
	return b.Conn.Read(p)
}
