package app

import (
	"context"
	"net"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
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
// Settings › Drives.
func (a *App) DriveRefused(ctx context.Context, from string, err error) {
	if a.agents == nil {
		return
	}
	caller, _ := access.From(ctx)
	a.agents.Refuse(caller.Name, from, err)
}
