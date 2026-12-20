package api

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

// driveAgent answers GET /api/v1/drive-agent: a computer with tape drives asks for the connection
// that docs/drive-agent.md describes. The answer is 101, and from then on the connection belongs to
// remote.Hub.
func (a *API) driveAgent(w http.ResponseWriter, r *http.Request) {
	// 426 needs it too.
	w.Header().Set("Upgrade", remote.Upgrade)
	arrival := remote.Arrival{From: r.RemoteAddr, Upgrade: upgradeOf(r), Program: r.Header.Get("User-Agent")}
	if err := a.app.ConnectDrive(r.Context(), arrival, func() (net.Conn, error) { return switchProtocols(w) }); err != nil {
		write(w, a.fail(r, err))
	}
}

// driveAgentRefused is told when the token of such a request is wrong.
func (a *API) driveAgentRefused(r *http.Request, err error) {
	a.app.DriveRefused(r.Context(), r.RemoteAddr, err)
}

// upgradeOf returns the header Upgrade, if the request is one for an upgrade. A proxy that does not
// pass on Connection: Upgrade makes it another one.
func upgradeOf(r *http.Request) string {
	if r.ProtoMajor != 1 {
		return ""
	}
	for _, value := range r.Header.Values("Connection") {
		for word := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(word), "upgrade") {
				return strings.Join(r.Header.Values("Upgrade"), ", ")
			}
		}
	}
	return ""
}

// switchProtocols answers with 101 and takes the connection from net/http.
func switchProtocols(w http.ResponseWriter) (net.Conn, error) {
	w.Header().Set("Connection", "Upgrade")
	w.WriteHeader(http.StatusSwitchingProtocols)
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	// The limits of the server for a request would end the connection, which lasts for hours.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	// net/http can have read more than the request already.
	if rw.Reader.Buffered() > 0 {
		return readAhead{conn, rw.Reader}, nil
	}
	return conn, nil
}

// readAhead is a connection of which a part was read already.
type readAhead struct {
	net.Conn
	in *bufio.Reader
}

func (r readAhead) Read(p []byte) (int, error) {
	if r.in.Buffered() > 0 {
		return r.in.Read(p)
	}
	return r.Conn.Read(p)
}
