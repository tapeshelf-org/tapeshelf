package fixture

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

// No household of the mockups has a drive on another computer: its drive is in the NAS. The pages
// show such a drive in their golden tests, and design/screens/DrivesAgent.html and JobsAgent.html.

// Away returns that no job waits for another computer.
func (a *App) Away(context.Context) (app.Away, error) { return app.Away{}, nil }

// DriveAgents returns that no computer with a drive is connected.
func (a *App) DriveAgents() remote.HubState { return remote.HubState{Agents: []remote.AgentState{}} }
