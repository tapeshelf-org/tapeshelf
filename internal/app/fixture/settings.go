package fixture

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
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

// LastMessages has what the household was told on this evening and in the morning.
func (a *App) LastMessages(context.Context) ([]notices.Last, error) {
	if a.scenario == FreshInstall {
		return nil, nil
	}
	return []notices.Last{
		{Result: notify.Result{Channel: notify.Ntfy, Status: notify.Sent, Detail: "ntfy.sh has accepted the message."}, At: on(21, 14), Title: "Insert T008"},
		{Result: notify.Result{Channel: notify.Email, Status: notify.Sent, Detail: "smtp.example.org has accepted the message."}, At: at(2026, 12, 14, 7, 0), Title: "Your tape archive this week"},
	}, nil
}

// Messages returns what the channels get that the settings have.
func (a *App) Messages(ctx context.Context) ([]app.Messages, error) {
	s, err := a.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return app.MessagesOf(s, func(c notify.Channel) bool {
		return c == notify.Ntfy && s.Notify.NtfyURL.Value != "" || c == notify.Email && s.Notify.SMTPURL.Value != "" && s.Notify.MailTo.Value != ""
	}), nil
}

// DriveDevice returns config.AnyDrive, as the compose file of docs/install.md has it.
func (*App) DriveDevice() string { return config.AnyDrive }

// DirectCopies is true, because the sample data shows what is planned.
func (*App) DirectCopies() bool { return true }

// DriveWork is about the jobs of the household. The drives that get jobs have all roles, so each job can run
// in any of them.
func (a *App) DriveWork(context.Context) (app.DriveWork, error) {
	var queued []job.Job
	for _, j := range a.home.jobs {
		if j.State == job.Queued {
			for _, d := range drives.ChosenOf(a.home.drives) {
				j.Drives = append(j.Drives, d.Serial)
			}
			queued = append(queued, j)
		}
	}
	return app.WorkOf(a.home.drives, a.home.tapes, queued), nil
}

// CheckDrive is refused.
func (a *App) CheckDrive(context.Context, string, []string) (*job.Job, error) { return nil, Refused() }

// TryAdoptDrive compares the drive with the tapes of the household. No job is in the way.
func (a *App) TryAdoptDrive(_ context.Context, serial string, mode app.AdoptMode) (app.DriveChange, error) {
	i := slices.IndexFunc(a.home.drives, func(d drives.Drive) bool { return d.Serial == serial })
	if i < 0 {
		return app.DriveChange{}, fault.New(fault.NotFound, "There is no drive %s.", serial)
	}
	c := app.DriveChange{Change: drives.Change{To: a.home.drives[i]}}
	for _, d := range drives.ChosenOf(a.home.drives) {
		if d.Serial != serial {
			c.From = append(c.From, d)
			c.CountBlank = !c.To.Generation.Writes(d.Generation)
		}
	}
	for _, t := range a.home.tapes {
		switch g := c.To.Generation; {
		case g.Writes(t.Generation):
			c.Tapes.Writes = append(c.Tapes.Writes, t.ID)
		case g.Reads(t.Generation):
			c.Tapes.ReadsOnly = append(c.Tapes.ReadsOnly, t.ID)
			if !t.Full && t.Copy == 1 {
				c.Tapes.Closes = append(c.Tapes.Closes, t.ID)
			}
		default:
			c.Tapes.Unreadable = append(c.Tapes.Unreadable, t.ID)
		}
	}
	if mode == app.AdoptAdd {
		c.Roles = drives.RolesTogether(c.To, c.From)
		c.From, c.Tapes.Closes = nil, nil // the other drive goes on with them
	}
	return c, nil
}

// SetDriveRole is refused.
func (a *App) SetDriveRole(context.Context, string, int64, drives.Role) (drives.Drive, error) {
	return drives.Drive{}, Refused()
}

// DismissDrive is refused.
func (a *App) DismissDrive(context.Context, string) (drives.Drive, error) {
	return drives.Drive{}, Refused()
}

// AdoptDrive is refused.
func (a *App) AdoptDrive(context.Context, string, app.AdoptMode) (drives.Drive, error) {
	return drives.Drive{}, Refused()
}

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
