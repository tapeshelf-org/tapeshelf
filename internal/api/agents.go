package api

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

// DriveAgents is remote.HubState in JSON: the computers with tape drives of docs/drive-agent.md.
type DriveAgents struct {
	Computers []DriveComputer `json:"computers"`
	// Refused is the last computer that was refused, and Ended the last connection that has ended,
	// since tapeshelf has started. They are null if there was none.
	Refused *AgentEvent `json:"refused"`
	Ended   *AgentEvent `json:"ended"`
}

// DriveComputer is a computer that is connected.
type DriveComputer struct {
	// Name is what the computer says, and Token the name of its token.
	Name        string    `json:"name"`
	Token       string    `json:"token"`
	Address     string    `json:"address"`
	Program     string    `json:"program"`
	ConnectedAt time.Time `json:"connected_at"`
	Connecting  bool      `json:"connecting"`
	Version     string    `json:"version"`
	LTFS        string    `json:"ltfs"`
	// Scheme is that of the address through which it reaches tapeshelf, or "" if it does not say.
	Scheme      string       `json:"scheme"`
	SentBytes   int64        `json:"sent_bytes"`
	SentSeconds float64      `json:"sent_seconds"`
	Drives      []AgentDrive `json:"drives"`
}

// AgentDrive is a drive of such a computer, and its spool.
type AgentDrive struct {
	ID           string `json:"id"`
	Vendor       string `json:"vendor"`
	Model        string `json:"model"`
	Generation   string `json:"generation"`
	Device       string `json:"device"`
	SpoolBytes   int64  `json:"spool_bytes"`
	WithoutSpool string `json:"without_spool"`
	DiskAlone    int64  `json:"disk_alone_bytes_per_second"`
	DiskBoth     int64  `json:"disk_both_bytes_per_second"`
	Work         string `json:"work"`
	Refusal      string `json:"refusal"`
}

// AgentEvent is a refusal or the end of a connection.
type AgentEvent struct {
	At       time.Time  `json:"at"`
	Token    string     `json:"token"`
	Address  string     `json:"address"`
	Computer string     `json:"computer"`
	Code     fault.Code `json:"code"`
	Reason   string     `json:"reason"`
}

func (a *API) listDriveAgents(*http.Request) (*response, error) {
	s := a.app.DriveAgents()
	return ok(DriveAgents{Computers: each(s.Agents, toDriveComputer), Refused: toAgentEvent(s.Refused), Ended: toAgentEvent(s.Ended)})
}

func toDriveComputer(c remote.AgentState) DriveComputer {
	return DriveComputer{
		Name: c.Computer.Name, Token: c.Name, Address: c.From, Program: c.Program, ConnectedAt: c.Since.UTC(), Connecting: c.Connecting,
		Version: c.Computer.Version, LTFS: c.Computer.LTFS, Scheme: c.Computer.Scheme, SentBytes: c.Sent, SentSeconds: c.Took.Seconds(),
		Drives: each(c.Drives, func(o remote.OfferState) AgentDrive {
			d := AgentDrive{
				ID: o.Info.Serial, Vendor: o.Info.Vendor, Model: o.Info.Model, Generation: generation(o.Info.Generation), Device: o.Info.Device,
				SpoolBytes: o.Spool, WithoutSpool: o.Without, Work: string(o.Work), Refusal: o.Left,
			}
			if o.Disk != nil {
				d.DiskAlone, d.DiskBoth = o.Disk.Alone, o.Disk.Both
			}
			return d
		}),
	}
}

func toAgentEvent(e *remote.Event) *AgentEvent {
	if e == nil {
		return nil
	}
	return &AgentEvent{At: e.At.UTC(), Token: e.Name, Address: e.From, Computer: e.Computer, Code: e.Code, Reason: e.Reason}
}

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
