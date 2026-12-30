package app

import (
	"cmp"
	"context"
	"errors"
	"net"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// UseDriveAgents sets what takes the connections of the computers with tape drives. It lives longer
// than the App, see remote.Hub.
func (a *App) UseDriveAgents(h *remote.Hub) { a.agents = h }

// ConnectDrive takes the request of a computer with tape drives for a connection; see remote.Hub.Accept.
// The caller is the token, which has the scope drive. upgrade answers with 101 and returns the
// connection.
func (a *App) ConnectDrive(ctx context.Context, arrival remote.Arrival, upgrade func() (net.Conn, error)) error {
	caller, err := access.From(ctx)
	if err != nil {
		return err
	}
	if a.agents == nil {
		return fault.New(fault.NotFound, "This tapeshelf takes no computers with tape drives.")
	}
	arrival.Token, arrival.Name = caller.Token, caller.Name
	return a.agents.Accept(ctx, arrival, upgrade)
}

// DriveRefused notes that a computer with tape drives was refused because of its token, for
// Settings › Drives, and returns what the computer is told. One whose token nobody knows can be accepted:
// see AcceptComputer.
func (a *App) DriveRefused(ctx context.Context, arrival remote.Arrival, err error) error {
	if a.agents == nil {
		return err
	}
	if unknown, ok := errors.AsType[*token.Unknown](err); ok {
		arrival.Sender, arrival.Proxy = access.Sender(ctx)
		return a.agents.Knock(arrival, remote.Stranger{Hash: unknown.Hash, Revoked: unknown.Revoked, Token: unknown.Name})
	}
	caller, _ := access.From(ctx)
	a.agents.Refuse(caller.Name, arrival.From, err)
	return err
}

// AcceptComputer makes the token valid that a computer with tape drives has already, because a person has
// recognised it: only for connecting drives. id is that of the remote.Knock which the person has seen, so
// nothing else is ever accepted. The computer connects by itself at its next try.
func (a *App) AcceptComputer(ctx context.Context, id string) (token.Token, error) {
	if a.agents == nil {
		return token.Token{}, fault.New(fault.NotFound, "This tapeshelf takes no computers with tape drives.")
	}
	k, hash, err := a.agents.Knocking(id)
	if err != nil {
		return token.Token{}, err
	}
	accepted, err := a.tokens.Accept(ctx, copy.ComputerAccepted(k.Name, cmp.Or(k.From, k.Proxy)), hash)
	if err != nil {
		return token.Token{}, err
	}
	a.agents.Accepted(hash, accepted.Name)
	a.publish(events.TokensChanged{})
	return accepted, nil
}

// UseSwitcher sets what switches off a computer with tape drives that nothing needs. Call it before
// anything else.
func (a *App) UseSwitcher(s *switchoff.Switcher) { a.switcher = s }

// ComputerStatus says what becomes of the computer that is connected with a token of this name, if
// nobody does anything.
func (a *App) ComputerStatus(token string) switchoff.Status {
	if a.switcher == nil {
		return switchoff.Status{}
	}
	return a.switcher.Status(token)
}

// DriveComputers is DriveAgents with what becomes of each computer, by the name of its token.
type DriveComputers struct {
	remote.HubState
	Status map[string]switchoff.Status
}

// DriveComputers returns the computers with drives that are connected, with ComputerStatus of each.
func (a *App) DriveComputers() DriveComputers {
	c := DriveComputers{a.DriveAgents(), map[string]switchoff.Status{}}
	for _, one := range c.Agents {
		c.Status[one.Name] = a.ComputerStatus(one.Name)
	}
	return c
}

// DrivesUsed says that a person has used a drive or has opened its page, so no computer with drives is
// switched off by itself for some time.
func (a *App) DrivesUsed() {
	if a.switcher != nil {
		a.switcher.Used()
	}
}

// PowerOffComputer switches off the computer that is connected with a token of this name, because a
// person wants that. Jobs that only wait do not prevent it: they go on when the computer is back. It
// is refused while a job works in one of its drives, if the settings of the computer do not
// allow it, and if its drive agent finds that something is not finished there.
func (a *App) PowerOffComputer(ctx context.Context, token string) error {
	hub := a.DriveAgents()
	i := slices.IndexFunc(hub.Agents, func(c remote.AgentState) bool { return c.Name == token })
	if i < 0 {
		return fault.New(fault.NotFound, "No computer with tape drives is connected with a token of the name %s.", token)
	}
	page, err := a.jobs.List(ctx, []job.State{job.Running, job.Pausing}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return err
	}
	for _, o := range hub.Agents[i].Drives {
		for _, j := range page.Items {
			if j.Holds(o.Info.Serial) || j.Drive == o.Info.Serial {
				f := fault.New(fault.DriveBusy, "Job #%d works in a drive of this computer. Wait until it is done, or pause or cancel it first.", j.ID)
				f.Details = map[string]any{"job": j.ID}
				return f
			}
		}
	}
	switch err := a.agents.PowerOff(ctx, token); {
	case errors.Is(err, errors.ErrUnsupported):
		return fault.New(fault.Conflict, "The settings of this computer do not let tapeshelf switch it off. docs/install.md, \"A drive in another computer\", says how to allow it.")
	case errors.Is(err, tape.ErrBusy): // with a sentence for the user
		return &fault.Error{Code: fault.DriveBusy, Message: err.Error(), Cause: err}
	case errors.Is(err, tape.ErrDriveGone):
		return &fault.Error{Code: fault.NoDrive, Message: "The computer does not answer any more.", Cause: err}
	case err != nil && ctx.Err() == nil:
		if _, ok := errors.AsType[*fault.Error](err); !ok {
			return &fault.Error{Code: fault.Conflict, Message: "The computer cannot be switched off: " + err.Error() + ".", Cause: err}
		}
		return err
	default:
		return err
	}
}
