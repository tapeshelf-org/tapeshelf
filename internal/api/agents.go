package api

import (
	"bufio"
	"cmp"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
)

// DriveAgents is remote.HubState in JSON: the computers with tape drives of docs/drive-agent.md.
type DriveAgents struct {
	Computers []DriveComputer `json:"computers"`
	// Refused is the last computer that was refused, and Ended the last connection that has ended,
	// since tapeshelf has started. They are null if there was none.
	Refused *AgentEvent `json:"refused"`
	Ended   *AgentEvent `json:"ended"`
	// Knocking are the computers whose token is not valid here. Somebody can accept them.
	Knocking []KnockingComputer `json:"knocking"`
}

// KnockingComputer is a remote.Knock.
type KnockingComputer struct {
	ID string `json:"id"`
	// Name and Program are what the computer says about itself.
	Name    string `json:"name"`
	Program string `json:"program"`
	// Address is "" if only the proxy is known, and Proxy is "" if the request came past it.
	Address string `json:"address"`
	Proxy   string `json:"proxy"`
	// AddressBefore is another address from which the same token has come, or "".
	AddressBefore string    `json:"address_before"`
	Code          string    `json:"code"`
	FirstAt       time.Time `json:"first_at"`
	LastAt        time.Time `json:"last_at"`
	// RevokedAt and AcceptedAt are null, except for a token that was revoked here, and for a computer that
	// was accepted and has not connected yet. Token is the name of the token then.
	RevokedAt  *time.Time `json:"revoked_at"`
	AcceptedAt *time.Time `json:"accepted_at"`
	Token      string     `json:"token"`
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
	// PowerOff is null if the settings of the computer do not let tapeshelf switch it off.
	PowerOff *PowerOff `json:"power_off"`
}

// PowerOff is what becomes of a computer that tapeshelf may switch off.
type PowerOff struct {
	// Switching means that it was asked to, and begins nothing new.
	Switching bool `json:"switching"`
	// At is when it is switched off by itself if nothing needs it until then, or null.
	At *time.Time `json:"at"`
	// Job is an unfinished job that keeps it on, if it would be switched off by itself, or null.
	Job *int64 `json:"job"`
	// Problem is why it cannot be switched off, or why it is still on although it should be off, or "".
	Problem string `json:"problem"`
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
	s := a.app.DriveComputers()
	return ok(DriveAgents{Computers: each(s.Agents, func(c remote.AgentState) DriveComputer {
		return toDriveComputer(c, s.Status[c.Name])
	}), Refused: toAgentEvent(s.Refused), Ended: toAgentEvent(s.Ended), Knocking: each(s.Knocks, toKnocking)})
}

func toKnocking(k remote.Knock) KnockingComputer {
	c := KnockingComputer{
		ID: k.ID, Name: k.Name, Program: k.Program, Address: k.From, Proxy: k.Proxy, AddressBefore: k.Before, Code: k.Code,
		FirstAt: k.First.UTC(), LastAt: k.Last.UTC(), Token: k.Token,
	}
	if !k.Revoked.IsZero() {
		c.RevokedAt = new(k.Revoked.UTC())
	}
	if !k.Accepted.IsZero() {
		c.AcceptedAt = new(k.Accepted.UTC())
	}
	return c
}

// acceptComputer answers POST /api/v1/drive-agents/knocking/{id}/accept.
func (a *API) acceptComputer(r *http.Request) (*response, error) {
	t, err := a.app.AcceptComputer(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return created(toToken(t))
}

// powerOffComputer answers POST /api/v1/drive-agents/{token}/poweroff.
func (a *API) powerOffComputer(r *http.Request) (*response, error) {
	if err := a.app.PowerOffComputer(r.Context(), r.PathValue("token")); err != nil {
		return nil, err
	}
	return done()
}

func toPowerOff(p *remote.PowerState, status switchoff.Status) *PowerOff {
	if p == nil {
		return nil
	}
	result := &PowerOff{Switching: p.Off, Problem: cmp.Or(p.Broken, p.Failed, status.Refused)}
	if !status.At.IsZero() {
		result.At = new(status.At.UTC())
	}
	if status.Job != 0 {
		result.Job = new(status.Job)
	}
	return result
}

func toDriveComputer(c remote.AgentState, status switchoff.Status) DriveComputer {
	return DriveComputer{
		PowerOff: toPowerOff(c.Computer.Power, status),
		Name:     c.Computer.Name, Token: c.Name, Address: c.From, Program: c.Program, ConnectedAt: c.Since.UTC(), Connecting: c.Connecting,
		Version: c.Computer.Version, LTFS: c.Computer.LTFS, Scheme: c.Computer.Scheme, SentBytes: c.Sent, SentSeconds: c.Took.Seconds(),
		Drives: each(c.Drives, func(o remote.OfferState) AgentDrive {
			d := AgentDrive{
				ID: o.Info.Serial, Vendor: o.Info.Vendor, Model: o.Info.Model, Generation: generation(o.Info.Generation), Device: o.Info.Device,
				SpoolBytes: o.Spool, WithoutSpool: o.Without, Work: string(o.Work), Refusal: o.Left,
			}
			if o.Work == remote.PoweringOff {
				d.Work = "" // the document of version 1 has a closed list; Refusal says it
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
	if err := a.app.ConnectDrive(r.Context(), arrivalOf(r), func() (net.Conn, error) { return switchProtocols(w) }); err != nil {
		write(w, a.fail(r, err))
	}
}

func arrivalOf(r *http.Request) remote.Arrival {
	return remote.Arrival{From: r.RemoteAddr, Upgrade: upgradeOf(r), Program: r.Header.Get("User-Agent"), Computer: r.Header.Get(remote.ComputerHeader)}
}

// driveAgentRefused is told when the token of such a request is wrong, and a computer with a token that nobody
// knows can be accepted then. No proxy says who is signed in
// here, so a request without a token gets a text about the token.
func (a *API) driveAgentRefused(r *http.Request, err error) error {
	if errors.Is(err, access.ErrNobody) {
		f := fault.New(fault.Unauthorized, "The token of the computer with the drive is missing or wrong. It begins with ts_, and Settings › Access & API makes one that can \"Connect a tape drive\".")
		f.Cause = err
		err = f
	}
	return a.app.DriveRefused(r.Context(), arrivalOf(r), err)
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
