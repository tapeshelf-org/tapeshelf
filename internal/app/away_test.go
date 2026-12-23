package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notices"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
)

// A job waits for another computer only if every drive that may run it is gone, and one of them is
// on another computer. test/e2e has the whole way, with the message.
func TestAwayFor(t *testing.T) {
	t.Parallel()
	drive := func(serial, computer string, s drives.State) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Serial: serial, Computer: computer}, State: s}
	}
	off := []drives.Drive{drive("HU1", "workshop", drives.StateGone), drive("HU2", "garage", drives.StateGone), drive("HU3", "", drives.StateGone), drive("HU4", "", drives.StateIdle)}
	for _, c := range []struct {
		name string
		j    job.Job
		want []string
	}{
		{"queued for one", job.Job{State: job.Queued, Drives: []string{"HU1"}}, []string{"workshop"}},
		{"for two computers", job.Job{State: job.Queued, Drives: []string{"HU1", "HU2"}}, []string{"workshop", "garage"}},
		{"also for a drive here that is gone", job.Job{State: job.Queued, Drives: []string{"HU1", "HU3"}}, []string{"workshop"}},
		{"only for a drive here that is gone", job.Job{State: job.Queued, Drives: []string{"HU3"}}, nil},
		{"also for a drive that is there", job.Job{State: job.Queued, Drives: []string{"HU1", "HU4"}}, nil},
		{"for no drive, because of the roles", job.Job{State: job.Queued, Drives: []string{}}, nil},
		{"keeps its drive", job.Job{State: job.Waiting, HoldsDrive: true, Drive: "HU1", Drives: []string{"HU4"}, Wait: &job.Wait{Reason: job.ReasonDrive}}, []string{"workshop"}},
		// Nobody can insert a tape while the computer is off.
		{"waits for a tape there", job.Job{State: job.Waiting, HoldsDrive: true, Drive: "HU1", Wait: &job.Wait{Reason: job.ReasonTape}}, []string{"workshop"}},
		{"a drive that nobody knows", job.Job{State: job.Queued, Drives: []string{"HU9"}}, nil},
	} {
		got, ok := awayFor(c.j, off)
		if !slices.Equal(got, c.want) || ok != (c.want != nil) {
			t.Errorf("%s: %v %v, want %v", c.name, got, ok, c.want)
		}
	}
}

// The message that asks to switch on a computer is one of the event tape_needed, because nobody can
// insert a tape before. Among the tapes, the title of several messages does not count it as one.
func TestSwitchOnIsNoTape(t *testing.T) {
	t.Parallel()
	i := slices.IndexFunc((&App{}).Notices(), func(e notices.Event) bool { return e.Name == config.EventTapeNeeded })
	several := (&App{}).Notices()[i].Several
	away := awayNotices(Away{Jobs: []job.Job{{ID: 58}, {ID: 59}}, Computers: []string{"workshop", "garage"}}, time.Time{})
	if len(away) != 1 || away[0].Apart != "workshop and garage" {
		t.Fatalf("%+v", away)
	}
	title, _, err := away[0].Message(context.Background())
	if err != nil || title != "Switch on workshop and garage" {
		t.Errorf("the message alone is %q, %v", title, err)
	}
	for _, c := range []struct {
		tapes int
		apart []string
		want  string
	}{
		{2, nil, "2 tapes to insert"},
		{1, []string{away[0].Apart}, "1 tape to insert, and switch on workshop and garage"},
		{3, []string{"workshop"}, "3 tapes to insert, and switch on workshop"},
		{0, []string{"workshop", "garage"}, "Switch on workshop and garage"}, // after a change of the computers that are off
	} {
		if got := several(c.tapes, c.apart); got != c.want {
			t.Errorf("%d and %v: %q, want %q", c.tapes, c.apart, got, c.want)
		}
	}
}

// Whether tapeshelf has switched the computers off itself, and since when they are away.
func TestAwaySince(t *testing.T) {
	t.Parallel()
	at := func(hour int) time.Time { return time.Date(2026, 12, 18, hour, 0, 0, 0, time.UTC) }
	ended := &remote.Event{Computer: "garage", At: at(23)}
	for name, c := range map[string]struct {
		computers []string
		hub       remote.HubState
		since     time.Time
		off       bool
	}{
		"nobody knows":           {[]string{"workshop"}, remote.HubState{Ended: ended}, time.Time{}, false},
		"it has gone by itself":  {[]string{"garage"}, remote.HubState{Ended: ended}, at(23), false},
		"tapeshelf has done it":  {[]string{"workshop"}, remote.HubState{Ended: ended, Off: map[string]time.Time{"workshop": at(21)}}, at(21), true},
		"both, the last one":     {[]string{"workshop", "garage"}, remote.HubState{Ended: ended, Off: map[string]time.Time{"workshop": at(21), "garage": at(22)}}, at(22), true},
		"only one of the two":    {[]string{"workshop", "garage"}, remote.HubState{Ended: ended, Off: map[string]time.Time{"workshop": at(21)}}, at(23), false},
		"another one is off now": {[]string{"garage"}, remote.HubState{Ended: ended, Off: map[string]time.Time{"workshop": at(21)}}, at(23), false},
	} {
		away := Away{Jobs: []job.Job{{ID: 58}}, Computers: c.computers}
		away.see(c.hub)
		if !away.Since.Equal(c.since) || away.Off != c.off {
			t.Errorf("%s: %v %v, want %v %v", name, away.Since, away.Off, c.since, c.off)
		}
		_, text, err := awayNotices(away, at(23))[0].Message(t.Context())
		if err != nil || strings.Contains(text, "switched off by tapeshelf at 2") != c.off || !strings.Contains(text, "Switch on the computer") {
			t.Errorf("%s: the message is %q, %v", name, text, err)
		}
	}
	// It has gone off as somebody wanted, and nothing waits, so nobody is told.
	if told := awayNotices(Away{Off: true, Since: at(21)}, at(23)); told != nil {
		t.Errorf("a message about nothing: %+v", told)
	}
}
