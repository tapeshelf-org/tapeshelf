package fixture

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// compose is what the household has set in compose.yml. The values are locked on the
// pages of the settings.
var compose = []string{
	"TAPESHELF_NTFY_URL=https://ntfy.sh/ts-7f3a",
	"TAPESHELF_TRUSTED_PROXY=172.20.0.5",
	"TAPESHELF_USER_HEADER=Remote-User",
	"TAPESHELF_PROXY_ONLY=true",
	"TAPESHELF_BASE_URL=" + address,
}

// changed is what somebody has set on these pages, in JSON by the name of the setting.
var changed = map[string]string{
	"notify.mail_to":  `"you@example.org"`,
	"notify.smtp_url": `"smtps://tapeshelf%40example.org@smtp.example.org:465"`,
}

// Settings returns the settings with the defaults of the real application. Right after
// the setup, nobody has changed anything on the pages.
func (a *App) Settings(context.Context) (config.Settings, error) {
	// The root directory is always there, and Load does nothing but look whether it is.
	cfg, err := config.Load(append([]string{"TAPESHELF_DATA_DIR=/"}, compose...))
	if err != nil {
		return config.Settings{}, fmt.Errorf("the sample settings: %w", err)
	}
	stored := changed
	if a.scenario == FreshInstall {
		stored = nil
	}
	s, err := cfg.WithUI(stored)
	s.Version = 1 + int64(len(stored))
	return s, err
}

// ChangeSettings is refused, as every other action.
func (a *App) ChangeSettings(context.Context, int64, map[string]json.RawMessage) (config.Settings, error) {
	return config.Settings{}, Refused()
}

// TestNotification is refused, so demo mode never sends anything.
func (a *App) TestNotification(context.Context, notify.Channel) (notify.Result, error) {
	return notify.Result{}, Refused()
}

// DriveDevice returns config.AnyDrive, as the compose file of docs/install.md has it.
func (*App) DriveDevice() string { return config.AnyDrive }

// ManyDrives is true, because the sample data shows what is planned.
func (*App) ManyDrives() bool { return true }

// DriveHistories has an entry for every drive. The drive that was there from the start
// has written all tapes. One that nobody has accepted yet has done nothing.
func (a *App) DriveHistories(context.Context) ([]app.DriveHistory, error) {
	var all []app.DriveHistory
	for _, d := range a.home.drives {
		one := app.DriveHistory{Serial: d.Serial}
		if d.State != drives.StateNew {
			one.TapesWritten = len(a.home.tapes)
			if one.TapesWritten > 0 {
				one.Reads = &drives.Reads{Since: d.AddedAt, Uses: 1, Corrected: new(int64)}
			}
		}
		all = append(all, one)
	}
	return all, nil
}
