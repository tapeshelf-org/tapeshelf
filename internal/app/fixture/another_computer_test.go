package fixture

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notices"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Only the two scenarios of design/screens/DrivesAgent.html and JobsAgent.html have a drive on
// another computer. In one it is connected and job 57 writes through its spool, in the other it
// is off and the jobs wait for it.
func TestDriveOnAnotherComputer(t *testing.T) {
	t.Parallel()
	for _, s := range []Scenario{Everyday, FreshInstall, Migration} {
		a := Open(s)
		away, err := a.Away(t.Context())
		if hub := a.DriveAgents(); err != nil || len(away.Jobs) != 0 || hub.Agents == nil || len(hub.Agents) != 0 || hub.Ended != nil {
			t.Errorf("%s: %+v, %+v, %v", s, hub, away, err)
		}
	}

	on := Open(AnotherComputer)
	hub, list := on.DriveAgents(), on.Drives()
	if len(hub.Agents) != 1 || hub.Agents[0].Drives[0].Info != list[0].DriveInfo || list[0].Computer != workshop || list[0].State != drives.StateBusy {
		t.Errorf("connected: %+v, %+v", hub, list)
	}
	if hub.Agents[0].Computer.Version != on.Versions().Tapeshelf {
		t.Errorf("workshop has tapeshelf %s", hub.Agents[0].Computer.Version)
	}
	if j, err := on.Job(t.Context(), 57); err != nil || j.State != job.Running || j.Spool == nil || j.TapeIndex != 1 {
		t.Errorf("job 57: %+v, %v", j, err)
	}
	if j, _ := on.Job(t.Context(), 57); j.Buffer.Rate != j.Spool.Speed.Source || j.Buffer.Arrived != hub.Agents[0].Sent || j.Progress.Remaining.Round(time.Minute) != 4*time.Minute {
		t.Errorf("job 57 takes another %s, with %+v, and the network brings %d", j.Progress.Remaining, j.Buffer, j.Spool.Speed.Source)
	}
	if away, err := on.Away(t.Context()); err != nil || len(away.Jobs) != 0 {
		t.Errorf("connected: %+v, %v", away, err)
	}

	// While files are collected, the tape has nothing, and everybody knows about when it starts.
	j, _ := Open(LongChain).Job(t.Context(), 57)
	if in, ok := j.Buffer.StartsIn(); j.Progress.Done.Bytes != 0 || j.Buffer.Runs || !ok || in.Round(time.Minute) != 9*time.Minute {
		t.Errorf("job 57 of the long chain starts in %s with %+v", in, j.Buffer)
	}

	off := Open(ComputerOff)
	away, err := off.Away(t.Context())
	ids := []int64{}
	for _, j := range away.Jobs {
		ids = append(ids, j.ID)
	}
	if err != nil || !slices.Equal(ids, []int64{57, 58, 59, 60}) || !slices.Equal(away.Computers, []string{workshop}) || away.Time == 0 || !away.Since.Equal(off.DriveAgents().Ended.At) {
		t.Errorf("off: %+v, %v", away, err)
	}
	if hub, d := off.DriveAgents(), off.Drives()[0]; len(hub.Agents) != 0 || d.State != drives.StateGone || d.Job != 0 {
		t.Errorf("off: %+v, %+v", hub, d)
	}
}

// The token of the computer is among the tokens, and only where there is such a computer.
func TestTokenOfAnotherComputer(t *testing.T) {
	t.Parallel()
	for _, s := range Scenarios {
		a := Open(s)
		var names []string
		var since time.Time
		hub := a.DriveAgents()
		for _, agent := range hub.Agents {
			names, since = append(names, agent.Name), agent.Since
		}
		if hub.Ended != nil {
			names = append(names, hub.Ended.Name)
		}
		all, err := a.Tokens(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, token := range all {
			if token.Scope != access.Drive {
				continue
			}
			found = append(found, token.Name)
			if token.LastUsedAt == nil || token.LastUsedAt.Before(since) {
				t.Errorf("%s: the token %s was last used at %v, and its computer is connected since %s", s, token.Name, token.LastUsedAt, since)
			}
		}
		if !slices.Equal(found, names) {
			t.Errorf("%s: the tokens for a drive are %q, and the computers have %q", s, found, names)
		}
	}
}

// Job 57 asks for its tape before it writes, so what it has sent must fit into the time since
// that message. The message went to the server of the address in the settings.
func TestJob57HadTheTimeForWhatItHasSent(t *testing.T) {
	t.Parallel()
	for _, s := range []Scenario{Everyday, Migration, AnotherComputer, ComputerOff} {
		a := Open(s)
		j, err := a.Job(t.Context(), 57)
		if err != nil {
			t.Fatal(err)
		}
		sent, rate, until := j.Progress.Done.Bytes, j.Progress.Rate, Now
		if j.Spool != nil {
			sent += j.Spool.Waiting
		}
		if ended := a.DriveAgents().Ended; ended != nil {
			rate, until = workshopNetwork, ended.At
		}
		messages, err := a.LastMessages(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(messages, func(m notices.Last) bool { return m.Channel == notify.Ntfy })
		asked := messages[i].At
		if took := time.Duration(sent/rate) * time.Second; asked.Before(*j.StartedAt) || until.Sub(asked) < took {
			t.Errorf("%s: job 57 began at %s, asked for its tape at %s, and needs %s for %d GB until %s", s, j.StartedAt, asked, took, sent/gb, until)
		}
		settings, err := a.Settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		address, err := url.Parse(settings.Notify.NtfyURL.Value)
		if err != nil || address.Host == "" || !strings.HasPrefix(messages[i].Detail, address.Host+" ") {
			t.Errorf("%s: %q, and the address is %s, %v", s, messages[i].Detail, address, err)
		}
	}
}
