package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/spool"
)

// computer is another one in the house, with a tape drive and tapeshelf drive-agent; see
// docs/drive-agent.md. Its drive is on the shelf of the scenario, so a tape can go from one drive to
// the other, but it is not in s.drives: the NAS does not have it, and a power cut of the NAS does
// not switch it off.
type computer struct {
	s     *scenario
	drive *drive
	token api.NewToken
	spool string // the folder on its disk
	// starts counts how often it was switched on, which the agent says to the main program.
	starts int
	// real makes its drive say that it is no simulated one, as on a real computer. The registry
	// lists a simulated drive only while it is connected.
	real bool
	// power is the folder for a request to switch the computer off, or "" if that is not allowed.
	power string

	mu     sync.Mutex
	run    *agentRun // nil while the agent does not run
	status error     // of the last try, see remote.Reach
}

// agentRun is one run of the agent, from its start to its end.
type agentRun struct {
	agent  *remote.Agent
	cancel context.CancelFunc
	ran    chan struct{}
	dead   atomic.Bool // see silence
}

// computerWith connects a computer with a drive of the generation of the scenario. Its token is
// made in the API, as a person does it in Settings › Access & API.
func (s *scenario) computerWith(serial string) *computer {
	s.t.Helper()
	return s.newComputer(serial, false)
}

// realComputerWith is computerWith with a drive that is still listed while the computer is off.
func (s *scenario) realComputerWith(serial string) *computer {
	s.t.Helper()
	return s.newComputer(serial, true)
}

func (s *scenario) newComputer(serial string, real bool) *computer {
	s.t.Helper()
	c := &computer{s: s, spool: s.t.TempDir(), token: s.driveToken(serial), real: real}
	c.drive = &drive{s: s, id: serial}
	var err error
	c.drive.Drive, err = s.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: s.generation, Speed: 100})
	s.must(err)
	c.start()
	s.t.Cleanup(c.stop)
	// It connects, and the registry finds the drive.
	s.pass(10 * time.Second)
	return c
}

// driveToken makes a token with the scope drive.
func (s *scenario) driveToken(name string) api.NewToken {
	s.t.Helper()
	return send[api.NewToken](s, http.MethodPost, "/api/v1/tokens", object{"name": name, "scopes": []access.Scope{access.Drive}})
}

// start runs the agent as tapeshelf drive-agent does, with its drive in a spool.
func (c *computer) start() {
	c.s.t.Helper()
	log := slog.New(slog.NewTextHandler(agentLog{c.s, c.drive.id}, &slog.HandlerOptions{ReplaceAttr: onlyTheTime}))
	found := func(context.Context) ([]tape.Drive, error) {
		if c.real {
			return []tape.Drive{realDrive{c.drive.Drive}}, nil
		}
		return []tape.Drive{c.drive.Drive}, nil
	}
	var power remote.PowerSwitch
	if c.power != "" {
		power = remote.PowerFolder(c.power)
	}
	agent := remote.NewAgent(remote.AgentOptions{
		Power:    power,
		Computer: remote.Computer{Name: strings.ToLower(c.drive.id), Version: "e2e", LTFS: "simulated", Start: fmt.Sprint("start ", c.starts)},
		// The disk of a scenario is that of the test, so the size does not depend on what is free there.
		Drives: spool.Around(found, spool.Options{Dir: c.spool, Size: 4 * tapeSize, Least: 1, Reserve: 1, Log: log}),
		Log:    log,
	})
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.s.t.Context()))
	run := &agentRun{agent: agent, cancel: cancel, ran: make(chan struct{})}
	server, err := url.Parse(address)
	c.s.must(err)
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := c.s.dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return cable{conn, &run.dead}, nil
	}
	reach := remote.Reach{Server: server, Token: c.token.Secret, Program: "tapeshelf/e2e", Dial: dial, Status: c.note}
	go func() {
		defer close(run.ran)
		agent.Run(ctx, reach)
	}()
	c.mu.Lock()
	c.run = run
	c.mu.Unlock()
}

func (c *computer) note(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = err
}

// lastTry returns what the agent knows of its connection.
func (c *computer) lastTry() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// dial connects to the process that runs now.
func (s *scenario) dial(ctx context.Context, network, address string) (net.Conn, error) {
	return s.listener.Load().dial(ctx, network, address)
}

// end stops the agent. With a context that has ended, it is cancelled at once.
func (c *computer) end(ctx context.Context) {
	c.mu.Lock()
	run := c.run
	c.run = nil
	c.mu.Unlock()
	if run == nil {
		return
	}
	run.cancel()
	run.agent.Shutdown(ctx)
	<-run.ran
}

// stop is docker stop.
func (c *computer) stop() { c.end(context.Background()) }

// silence is the moment at which the agent dies. It cannot be killed as a process, so it goes on for a
// moment, but nothing that it says from now on leaves the computer. Without this, the main program
// hears from a dead agent that its volume fails, which no real one can say.
func (c *computer) silence() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run != nil {
		c.run.dead.Store(true)
	}
}

// cable is the network of one run of the agent.
type cable struct {
	net.Conn
	dead *atomic.Bool
}

func (c cable) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// kill ends the agent as SIGKILL does: LTFS goes without an unmount, and the spool keeps on its disk
// what it has. Docker starts it again.
func (c *computer) kill() {
	c.s.t.Helper()
	c.silence()
	c.drive.CrashApp()
	// What is left of the agent has time to notice that, and to say it. Nobody may hear it.
	jobtest.Settle()
	c.end(ended())
	c.start()
}

// cutPower switches the computer off for a minute, with its drive. The main program goes on.
func (c *computer) cutPower() {
	c.s.t.Helper()
	c.goesDark()
	c.s.pass(time.Minute)
	c.comesBack()
}

// goesDark is the beginning of a power cut, and comesBack its end.
func (c *computer) goesDark() {
	c.silence()
	c.drive.PowerOff()
	c.end(ended())
}

func (c *computer) comesBack() {
	c.s.t.Helper()
	c.drive.CrashApp()
	c.drive.PowerOn()
	c.starts++
	c.start()
}

// ended is a context that has ended already.
func ended() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// realDrive is a drive of the shelf that says that it is no simulated one.
type realDrive struct{ tape.Drive }

func (d realDrive) Info() tape.DriveInfo {
	i := d.Drive.Info()
	i.Simulated = false
	return i
}

// agentLog puts the lines of an agent into the log of the scenario.
type agentLog struct {
	s    *scenario
	name string
}

func (l agentLog) Write(line []byte) (int, error) {
	l.s.log.add(l.name + ": " + string(line))
	return len(line), nil
}

// onlyThere lets only the drive of a computer begin volumes, so a job goes there.
func (s *scenario) onlyThere(c *computer) {
	s.t.Helper()
	c.drive.adopt()
	s.drive.setRole(drives.RoleReadOnly)
}

// One drive in the NAS and one in another computer work at once, and a tape is written and then
// checked over the connection.
func TestADriveInAnotherComputer(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		garage := s.computerWith("GARAGE")
		s.wantDrives("when it has connected", "DRIVE1 idle all", "GARAGE new")
		garage.drive.adopt()

		var jobs []int64
		for _, d := range []*drive{s.drive, garage.drive} {
			d.insert(s.blank())
			jobs = append(jobs, d.test())
		}
		s.wait(jobs[0], "write")
		if s.wait(jobs[1], "write"); s.job(jobs[0]).State != job.Running {
			t.Error("the second job has waited for the first one")
		}
		for i, id := range jobs {
			s.ranOn(fmt.Sprint("the test ", i+1), id, []*drive{s.drive, garage.drive}[i])
		}

		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		s.drive.setRole(drives.RoleReadOnly)
		written := s.blank()
		garage.drive.eject()
		s.must(garage.drive.TakeOut())
		garage.drive.insert(written)
		s.ranOn("the write job", s.archive(games), garage.drive)
		s.wantArchived(games)

		// The agent compares the tape with the sums that the NAS sends.
		check := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/check", nil).ID
		s.ranOn("the check", check, garage.drive)
		if tp := get[api.Tape](s, "/api/v1/tapes/T001"); tp.LastCheckAt == nil || tp.Suspect || len(s.problems()) > 0 {
			t.Errorf("after the check, the tape is %+v", tp)
		}
	})
}

// A kill of either side, or a power cut of either computer, at some moment of a write job. The job
// ends, and nothing is lost or written twice. The tier scale has more moments.
func TestAKillOnEitherSide(t *testing.T) {
	t.Parallel()
	victims := []string{"tapeshelf", "agent", "power of the NAS", "power of the computer"}
	moments := []float64{0.3}
	if thorough {
		moments = []float64{0.05, 0.2, 0.4, 0.6, 0.8, 0.95}
	}
	for _, victim := range victims {
		for _, at := range moments {
			t.Run(fmt.Sprintf("%s at %.0f %%", victim, at*100), func(t *testing.T) {
				play(t, setup{}, func(t *testing.T, s *scenario) { killDuringWrite(t, s, victim, at) })
			})
		}
	}
}

func killDuringWrite(t *testing.T, s *scenario, victim string, at float64) {
	garage := s.computerWith("GARAGE")
	s.onlyThere(garage)
	s.nas.games("games", 4)
	games := s.collectSmall("PS5", collection.Archive, "games")
	s.scan()
	garage.drive.insert(s.blank())
	id := s.archive(games)
	s.waitUntil(id, fmt.Sprintf("%.0f %%", at*100), func(j api.Job) bool {
		return j.Progress != nil && j.Progress.TotalBytes > 0 && float64(j.Progress.DoneBytes) >= at*float64(j.Progress.TotalBytes)
	})
	switch victim {
	case "tapeshelf":
		// As the power cut of the NAS, except that the drives keep the power.
		s.restartAbruptly()
	case "agent":
		garage.kill()
	case "power of the NAS":
		s.cutPower()
	case "power of the computer":
		garage.cutPower()
	}
	asked := 0
	for {
		j, err := s.follow(id, func(j api.Job) bool { return j.State == job.Stopped || j.State == job.Done })
		if err != nil {
			t.Fatalf("the job does not end: %v\n%s", err, describeJob(j))
		}
		if j.State == job.Done {
			break
		}
		asked++
		s.answer(s.problem(id, problem.PowerCut), problem.Continue)
	}
	// The job asks only when the computer with the drive was off while the tape was mounted for
	// writing: the start of the NAS does not count for that drive. In the middle of the files it is
	// mounted; at the end, the files may all be on the tape already.
	switch {
	case victim != "power of the computer" && asked > 0,
		victim == "power of the computer" && (asked > 1 || asked == 0 && at < 0.5):
		t.Errorf("after %s at %.0f %%, the job has asked %d times", victim, at*100, asked)
	}
	if open := s.problems(); len(open) > 0 {
		t.Errorf("the open problems are %+v", open)
	}
	s.wantArchived(games)
}

// The same for the jobs that read a tape, and for those that write what they have read: each goes on by
// itself and does all of its work.
func TestAKillDuringOtherJobs(t *testing.T) {
	t.Parallel()
	for _, victim := range []string{"tapeshelf", "agent"} {
		t.Run(victim, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				garage := s.computerWith("GARAGE")
				s.onlyThere(garage)
				s.drive.breaks() // or a copy would read in it
				original := s.full(garage.drive)

				// interrupt kills the victim in the middle of a step.
				interrupt := func(id int64, step string) {
					t.Helper()
					s.waitUntil(id, "the middle of "+step, func(j api.Job) bool {
						return j.Progress != nil && j.Progress.DoneBytes > 0 && slices.ContainsFunc(j.Steps, func(at api.JobStep) bool {
							return at.Name == step && at.State == job.StepRunning
						})
					})
					if victim == "tapeshelf" {
						s.restartAbruptly()
						return
					}
					garage.kill()
					jobtest.Settle()
					if j := s.job(id); j.State != job.Waiting || j.Wait.Reason != job.ReasonDrive {
						t.Errorf("after the kill, the job does not wait for the drive:\n%s", describeJob(j))
					}
				}
				swap := func(tp *fake.Tape) {
					t.Helper()
					s.must(garage.drive.PullOut())
					garage.drive.insert(tp)
				}

				check := s.check()
				interrupt(check, "verify")
				s.wait(check, "done")
				if tp := get[api.Tape](s, "/api/v1/tapes/T001"); tp.LastCheckAt == nil || tp.Suspect {
					t.Errorf("after the check, the tape is %+v", tp)
				}

				restore := s.queue("restore", object{"folders": []object{{"collection": "ps5", "path": s.nas.path("games")}}, "to": s.nas.path("back")})
				interrupt(restore, "read")
				s.wait(restore, "done")
				before, after := s.nas.content("games"), s.nas.content("back/games")
				for name, content := range before {
					if after["back/"+name] != content {
						t.Errorf("%s has not come back as it was", name)
					}
				}
				if len(after) != len(before) {
					t.Errorf("%d files are back, want %d", len(after), len(before))
				}

				copying := s.queue("copy", object{"tape": "T001", "copy": 2})
				interrupt(copying, "read")
				s.waitFor(copying, "blank_tape", "T101")
				swap(s.blank())
				interrupt(copying, "write")
				s.wait(copying, "done")

				// A rebuild needs a tape that fails its check.
				damaged := s.written(original)[1] // disc.iso, which the NAS still has
				s.must(original.MakeUnreadable(damaged, 0))
				swap(original)
				s.wait(s.check(), "done")
				rebuild := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil).ID
				interrupt(rebuild, "read")
				s.waitFor(rebuild, "blank_tape", "T002")
				made := s.blank()
				swap(made)
				interrupt(rebuild, "write")
				s.wait(rebuild, "done")
				if !slices.Contains(s.written(made), damaged) {
					t.Errorf("%s is not on the new tape", damaged)
				}
				if len(s.problems()) > 0 {
					t.Errorf("the open problems are %+v", s.problems())
				}
				s.wantDifferences(regexp.QuoteMeta(`T001: "` + damaged + `" cannot be read`))
			})
		})
	}
}

// restartAbruptly kills the application, without a power cut: it loses everything that was not
// committed, and the drives and the other computer go on.
func (s *scenario) restartAbruptly() {
	s.t.Helper()
	old := s.process
	if !old.cutting.CompareAndSwap(false, true) {
		s.t.Fatal("the power is off already")
	}
	s.must(old.store.WriteTx(context.WithoutCancel(old.power), func(*gen.Queries) error { return copyFiles(old.dir, old.next()) }))
	old.dark()
	old.stop()
	for _, d := range s.drives {
		d.CrashApp()
	}
	s.process = newProcess(s, old.next())
	s.process.start()
}

// The main program refuses an agent that it cannot trust or understand, and the agent says why.
func TestAnAgentIsRefused(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		garage := s.computerWith("GARAGE")

		// Another computer with the same token, while the first one is there.
		twin := &computer{s: s, spool: t.TempDir(), token: garage.token, drive: &drive{s: s, id: "TWIN"}}
		var err error
		twin.drive.Drive, err = s.shelf.AddDrive(fake.DriveOptions{Serial: "TWIN", Generation: s.generation, Speed: 100})
		s.must(err)
		twin.start()
		s.pass(10 * time.Second)
		wantRefused(t, "the twin", twin.lastTry(), http.StatusConflict, "another computer is connected with this token")
		// The page Drives says why, in plain words.
		s.wantPage("/drives", "A computer was refused", "with the token GARAGE:", "Another computer is connected with this token")
		twin.stop()

		// A drive that is there already, with its own token.
		copied := &computer{s: s, spool: t.TempDir(), token: s.driveToken("copy"), drive: garage.drive}
		copied.start()
		s.pass(10 * time.Second)
		if err := copied.lastTry(); err != nil {
			t.Errorf("the second computer: %v", err)
		}
		s.wantDrives("with a drive in two computers", "DRIVE1 idle all", "GARAGE new")
		copied.stop()

		// A token without the scope, and one that is not.
		garage.stop()
		garage.token.Secret = s.driveToken("stolen").Secret + "x"
		garage.start()
		s.pass(10 * time.Second)
		wantRefused(t, "a wrong token", garage.lastTry(), http.StatusUnauthorized, "")
		readOnly := send[api.NewToken](s, http.MethodPost, "/api/v1/tokens", object{"name": "reader", "scopes": []string{"read"}})
		garage.stop()
		garage.token = readOnly
		garage.start()
		s.pass(10 * time.Second)
		wantRefused(t, "a token for scripts", garage.lastTry(), http.StatusForbidden, "drive")
		s.wantDrives("without a connection", "DRIVE1 idle all")

		// Another protocol, and the request of a proxy that has dropped the upgrade.
		for upgrade, says := range map[string]string{"tapeshelf-drive/2": "version 2 of the protocol", "": "the proxy has to pass on"} {
			r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address+"/api/v1/drive-agent", nil)
			s.must(err)
			r.Header.Set("Authorization", "Bearer "+s.driveToken("v2 "+upgrade).Secret)
			if upgrade != "" {
				r.Header.Set("Connection", "Upgrade")
				r.Header.Set("Upgrade", upgrade)
			}
			res, err := s.process.client.Do(r)
			s.must(err)
			answer, err := io.ReadAll(res.Body)
			s.must(errors.Join(err, res.Body.Close()))
			if res.StatusCode != http.StatusUpgradeRequired || !strings.Contains(string(answer), says) {
				t.Errorf("with %q: %s %s", upgrade, res.Status, answer)
			}
			s.wantPage("/drives", "A computer was refused", says)
		}
	})
}

func wantRefused(t *testing.T, who string, err error, status int, says string) {
	t.Helper()
	refused, ok := errors.AsType[*remote.Refused](err)
	if !ok || refused.Status != status || !strings.Contains(strings.ToLower(refused.Message), says) {
		t.Errorf("%s: %v, want %d with %q", who, err, status, says)
	}
}

// The connection ends when its token is revoked, also while a job waits for the drive.
func TestRevokingTheTokenOfAnAgent(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		garage := s.computerWith("GARAGE")
		send[struct{}](s, http.MethodDelete, "/api/v1/tokens/"+garage.token.ID, nil)
		s.pass(time.Minute)
		wantRefused(t, "after the revocation", garage.lastTry(), http.StatusUnauthorized, "")
		s.wantDrives("after the revocation", "DRIVE1 idle all")
		if !slices.ContainsFunc(strings.Split(s.log.String(), "\n"), func(line string) bool {
			return strings.Contains(line, "its token was revoked")
		}) {
			t.Errorf("the log does not say why:\n%s", s.log.String())
		}
	})
}

// A new installation finds a drive in another computer before the setup has ended, and keeps it
// when it starts again.
func TestAnAgentDuringTheSetup(t *testing.T) {
	play(t, setup{fresh: true}, func(t *testing.T, s *scenario) {
		garage := s.computerWith("GARAGE")
		s.wantDrives("during the setup", "DRIVE1 idle all", "GARAGE new")
		garage.drive.adopt()
		garage.drive.insert(s.blank())
		s.ranOn("the test of the drive", garage.drive.test(), garage.drive)
		s.restart()
		s.pass(30 * time.Second)
		s.wantDrives("after a restart", "DRIVE1 idle all", "GARAGE idle all")
	})
}

// The connection stays while the catalog is read back from a tape and everything starts again with
// it, because the token is carried over.
func TestAnAgentDuringTheRecovery(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.blank()
		s.insert(tp)
		s.wait(s.archive(games), "done")

		s.loseData()
		garage := s.computerWith("GARAGE")
		s.wantDrives("during the recovery", "DRIVE1 idle all", "GARAGE new")
		s.readCatalog(tp)
		s.pass(time.Minute) // the token is looked at meanwhile
		if !strings.Contains(s.log.String(), "everything starts again, with another catalog") {
			t.Fatalf("the catalog was not replaced:\n%s", s.log.String())
		}
		s.wantDrives("with the catalog from the tape", "DRIVE1 idle all", "GARAGE new")
		connected := strings.Count(s.log.String(), "a computer with tape drives has connected")
		if err := garage.lastTry(); err != nil || connected != 1 {
			t.Errorf("the agent says %v, and the log has %d connections:\n%s", err, connected, s.log.String())
		}
	})
}

// The catalog is lost, and with it the token of the computer that has the only drive. The computer goes on
// to knock with it. One click accepts it, and then the tape in its drive brings the catalog back. The
// computer stays connected.
func TestAcceptAComputerAndRecover(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		garage := s.realComputerWith("GARAGE") // the first one that is no simulated one gets the jobs by itself
		s.onlyThere(garage)
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.blank()
		garage.drive.insert(tp)
		s.wait(s.archive(games), "done")
		s.must(garage.drive.PullOut())

		s.loseData()
		s.drive.breaks() // as a NAS without a drive
		garage.drive.insert(tp)
		s.pass(time.Minute + 10*time.Second)
		wantRefused(t, "after the catalog was lost", garage.lastTry(), http.StatusUnauthorized, "somebody can accept the computer")
		code := access.HashOf(garage.token.Secret).Code()
		const accept = "Accept this computer"
		for _, url := range []string{"/setup", "/drives", "/recovery"} {
			s.wantPage(url, "garage", accept, code)
		}
		if page := s.htmlOf("/drives"); strings.Contains(page, "A computer was refused") {
			t.Error("the page says the same twice")
		}
		knocking := get[api.DriveAgents](s, "/api/v1/drive-agents").Knocking
		if len(knocking) != 1 || knocking[0].Code != code {
			t.Fatalf("the computers that knock are %+v", knocking)
		}
		s.press(http.MethodPost, "/drive-agents/knocking/knock_other/accept", "elsewhere-knocks", nil, http.StatusNotFound, "Nothing was accepted.")
		s.press(http.MethodPost, "/drive-agents/knocking/"+knocking[0].ID+"/accept", "elsewhere-knocks", nil, http.StatusOK, "It connects by itself at its next try.")
		s.wantPage("/setup", "It connects by itself at its next try.")
		s.pass(time.Minute + 30*time.Second)
		if err := garage.lastTry(); err != nil {
			t.Fatalf("the accepted computer: %v", err)
		}
		if left := get[api.DriveAgents](s, "/api/v1/drive-agents"); len(left.Knocking) != 0 || len(left.Computers) != 1 || left.Computers[0].Token != "garage, accepted" {
			t.Errorf("after it has connected: %+v", left)
		}
		s.wantPage("/settings/access", "garage, accepted")
		if page := s.htmlOf("/setup"); strings.Contains(page, accept) || !strings.Contains(page, `href="/recovery"`) {
			t.Errorf("the setup does not offer the recovery:\n%s", words(page))
		}

		send[api.Job](s, http.MethodPost, recoveryURL+"/read-tape", nil)
		s.pass(2 * time.Minute)
		if !strings.Contains(s.log.String(), "everything starts again, with another catalog") {
			t.Fatalf("the catalog was not replaced:\n%s", s.log.String())
		}
		s.wantRecovery(true, "T001 source")
		tokens := get[[]api.Token](s, "/api/v1/tokens")
		if len(tokens) != 1 || tokens[0].Name != "garage, accepted" || !slices.Equal(tokens[0].Scopes, []access.Scope{access.Drive}) {
			t.Errorf("with the catalog from the tape, the tokens are %+v", tokens)
		}
		if err := garage.lastTry(); err != nil {
			t.Errorf("after the recovery: %v", err)
		}
		if strings.Contains(s.log.String(), garage.token.Secret) {
			t.Error("the log has the token")
		}
	})
}

// A computer whose token was revoked here says so on the page, and nobody can accept it.
func TestARevokedComputerKnocks(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		garage := s.computerWith("GARAGE")
		send[struct{}](s, http.MethodDelete, "/api/v1/tokens/"+garage.token.ID, nil)
		s.pass(2 * time.Minute)
		wantRefused(t, "after the revocation", garage.lastTry(), http.StatusUnauthorized, "was revoked in tapeshelf on")
		s.wantPage("/drives", "Token revoked", "Its token is the one with the name “GARAGE”, which was revoked here on", "Make a new token")
		if strings.Contains(s.htmlOf("/drives"), "Accept this computer") {
			t.Error("a revoked computer can be accepted")
		}
	})
}
