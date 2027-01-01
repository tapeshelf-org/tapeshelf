// Package e2e runs the whole application on simulated drives and the fake clock: a
// scenario does what a user, a script or a power cut does, and looks at what is on
// the tapes and in the catalog afterwards. "Scenarios" in AGENTS.md explains how to
// write one.
//
// Everything in this package is for tests. This file has what a scenario says,
// process_test.go starts and stops the application, nas_test.go makes files on the
// NAS, tapes_test.go compares the tapes with the catalog, and report_test.go says
// what there was when a scenario failed.
package e2e

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	_ "time/tzdata"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/summary/summarytest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// The household lives in Warsaw, wherever the tests run: the year of TestAYear has two nights in
// which the clocks change.
func init() {
	zone, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		panic(err)
	}
	time.Local = zone
	// As many as on a small NAS. Each one costs time when the application starts, and a computer
	// with many cores would open more.
	store.Readers = 4
}

const (
	// tapeSize is what a blank tape holds. Writing it takes three hours on a real
	// drive, as for every simulated tape, and two minutes at the usual speed here.
	tapeSize = 10_000_000
	// patience is how long something may take on the fake clock before a scenario
	// gives up. Waiting costs real time too: the application looks at its queue and
	// its drives every few seconds.
	patience = 30 * time.Minute
)

// setup is what a scenario begins with. The zero value is one drive and an instance
// with the default settings, whose owner has gone through the wizard.
type setup struct {
	fresh  bool    // the wizard is still open, as in a new installation
	drives int     // how many drives there are, at least 1
	speed  float64 // how many times as fast as real ones they are. The default is 100
	// generation is that of the drives and of new tapes. The default is LTO-5.
	generation tape.Generation
	// silent makes drives that cannot say whether a tape has its end of data.
	silent bool
	env    []string // more variables, such as "TAPESHELF_SCAN_AT=off"
	// maker makes the previews. The default is that the programs for them are missing.
	maker preview.Maker
	// picture makes those of entries. The default is that there are none.
	picture func(context.Context, *os.File) ([]byte, string, error)
	// told gets the notifications. Without it, they go nowhere, because no channel is set up.
	told *notifytest.Recorder
	// share makes the NAS slow, with its speed in bytes per second.
	share float64
	// begins is the date of the scenario. The default is that of the fake clock, 2000-01-01.
	begins time.Time
	// reading is called when a write job begins to read a file of the NAS, with its path below
	// the NAS. It runs on a goroutine of the application, and must not end the test.
	reading func(s *scenario, name string)
	// backupsOnNAS puts the backups of the catalog into backup/tapeshelf on the NAS, as the
	// default of TAPESHELF_BACKUP_DIR does in the container.
	backupsOnNAS bool
	// keep is a directory in which the scenario leaves everything, in place of keepVariable.
	keep string
}

// scenario is a home with a NAS, tape drives and a shelf of tapes, in which
// tapeshelf runs. Its methods end the test when something does not work, so a
// scenario has no errors to check.
type scenario struct {
	t     *testing.T
	env   []string
	maker preview.Maker
	// picture is that of setup, which needs a maker too.
	picture func(context.Context, *os.File) ([]byte, string, error)
	told    *notifytest.Recorder
	share   float64
	reading func(s *scenario, name string)
	// backupDir is the backup folder on the NAS, or "".
	backupDir string
	// kept is the directory of the scenario if it stays after the test, or "".
	kept  string
	shelf *fake.Shelf
	// generation is that of the drives and of new tapes.
	generation tape.Generation
	// drive is the first of drives.
	drive *drive
	// drives changes only in connect, and plugging belongs to it while the application runs.
	drives   []*drive
	plugging sync.Mutex
	nas      *nas
	// exporter answers at every address, if it is set. Real connections are for real ones.
	exporter *summarytest.Exporter
	// process is the application that runs now, and cuts how often the power was gone.
	process *process
	cuts    int
	// dark is what somebody does in the house while the power is off, or nil.
	dark func()
	log  logBuffer
	// listener is that of the process that runs now, for the computers with drives, which dial
	// while the test changes process.
	listener atomic.Pointer[memoryListener]
}

// drive is a tape drive with what a person does to it. The methods of fake.Drive
// cause faults.
type drive struct {
	*fake.Drive
	s  *scenario
	id string
}

// play runs a scenario in parallel with the others. When it fails, the log has the
// state of everything at that moment. f must use its own t: the one outside belongs
// to another clock.
func play(t *testing.T, with setup, f func(t *testing.T, s *scenario)) {
	t.Helper()
	t.Parallel()
	playNow(t, with, f)
}

// playNow is play for a test that is parallel already.
func playNow(t *testing.T, with setup, f func(t *testing.T, s *scenario)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s := open(t, with)
		defer s.close()
		f(t, s)
	})
}

// onTwoGenerations runs a scenario with LTO-5 and with LTO-8, which stand for all of them:
// almost everything is a share of the capacity or of the speed. LTO-8 needs its files faster
// than a network of one gigabit brings them.
func onTwoGenerations(t *testing.T, f func(t *testing.T, s *scenario)) {
	for _, g := range []tape.Generation{5, 8} {
		t.Run(g.Printed(), func(t *testing.T) { play(t, setup{generation: g}, f) })
	}
}

func open(t *testing.T, with setup) *scenario {
	t.Helper()
	time.Sleep(time.Until(with.begins)) // before anything runs, so that it costs nothing
	dir, kept := scenarioDir(t, with.keep)
	root := t.TempDir()
	if kept {
		root = filepath.Join(dir, "nas")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := &scenario{t: t, env: with.env, maker: with.maker, picture: with.picture, told: with.told, share: with.share, reading: with.reading, nas: &nas{t, root}, generation: cmp.Or(with.generation, 5)}
	if kept {
		s.kept = dir
	}
	if with.backupsOnNAS {
		s.backupDir = s.nas.path("backup/tapeshelf")
		s.must(os.MkdirAll(s.backupDir, 0o755))
	}
	var err error
	s.shelf, err = fake.Open(filepath.Join(dir, "shelf"))
	s.must(err)
	if with.speed == 0 {
		with.speed = 100
	}
	for n := range max(with.drives, 1) {
		d := &drive{s: s, id: fmt.Sprintf("DRIVE%d", n+1)}
		if kept && n == 0 {
			// The serial number of the simulated drive, so that the program with TAPESHELF_DEV=1 finds
			// this drive with its tape on the kept shelf, and not a new one.
			d.id = simulator.Serial
		}
		d.Drive, err = s.shelf.AddDrive(fake.DriveOptions{Serial: d.id, Generation: s.generation, Speed: with.speed, EndUnknown: with.silent})
		s.must(err)
		d.OnPowerOff(func() { s.process.losePower() })
		s.drives = append(s.drives, d)
	}
	s.drive = s.drives[0]
	first := newProcess(s, filepath.Join(dir, "run1"))
	first.acceptDrive()
	if !with.fresh {
		first.endSetup()
	}
	s.process = first
	first.start()
	// The registry finds the drives, and the first scan of the empty NAS is done.
	s.pass(3 * time.Second)
	for _, d := range s.drives[1:] {
		d.adopt()
	}
	for _, d := range get[[]api.Drive](s, "/api/v1/drives") {
		if d.State != drives.StateIdle {
			t.Fatalf("the drive %s is %s at the beginning", d.ID, d.State)
		}
	}
	return s
}

// connect plugs in one more drive, which nobody has chosen yet.
func (s *scenario) connect(id string, g tape.Generation) *drive {
	s.t.Helper()
	d := &drive{s: s, id: id}
	var err error
	d.Drive, err = s.shelf.AddDrive(fake.DriveOptions{Serial: id, Generation: g, Speed: 100})
	s.must(err)
	d.OnPowerOff(func() { s.process.losePower() })
	s.plugging.Lock()
	s.drives = append(s.drives, d)
	s.plugging.Unlock()
	s.pass(6 * time.Second)
	return d
}

// connected is what the application finds. It takes a moment, as with real drives, so a scenario
// that does not wait for it after a start fails on every computer.
func (s *scenario) connected(context.Context) (found []tape.Drive, err error) {
	time.Sleep(time.Millisecond)
	s.plugging.Lock()
	defer s.plugging.Unlock()
	for _, d := range s.drives {
		found = append(found, d.Drive)
	}
	return found, nil
}

// breaks switches off only this drive, and the computer goes on.
func (d *drive) breaks() {
	d.OnPowerOff(nil)
	d.PowerOff()
}

// close also runs after a failure, which ends f early.
func (s *scenario) close() {
	if s.t.Failed() {
		s.t.Log(s.report())
	}
	if err := s.process.stop(); err != nil {
		s.t.Errorf("the server did not stop properly: %v", err)
	}
	s.keep()
}

func (s *scenario) must(err error) {
	if err != nil {
		s.t.Helper()
		s.t.Fatal(err)
	}
}

// pass lets time pass, and everything happen that is due.
func (s *scenario) pass(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// blank puts a new tape with tapeSize on the shelf.
func (s *scenario) blank() *fake.Tape {
	s.t.Helper()
	return s.tape(fake.TapeOptions{})
}

// tape puts another kind of tape on the shelf. It is of the generation of the drives if
// options do not say what it is.
func (s *scenario) tape(options fake.TapeOptions) *fake.Tape {
	s.t.Helper()
	if options.Generation == 0 {
		options.Generation = s.generation
	}
	if options.Capacity == 0 {
		options.Capacity = tapeSize
	}
	t, err := s.shelf.AddTape(options)
	s.must(err)
	return t
}

// insert puts a tape into the first drive.
func (s *scenario) insert(t *fake.Tape) {
	s.t.Helper()
	s.drive.insert(t)
}

// insert puts a tape into the drive, in place of one that was ejected.
func (d *drive) insert(t *fake.Tape) {
	d.s.t.Helper()
	d.s.must(d.Insert(t))
}

// eject presses the button of the user interface, not the one of the drive.
func (d *drive) eject() {
	d.s.t.Helper()
	send[struct{}](d.s, http.MethodPost, "/api/v1/drives/"+d.id+"/eject", nil)
}

// test starts the test of the drive.
func (d *drive) test() int64 {
	d.s.t.Helper()
	return send[api.Job](d.s, http.MethodPost, "/api/v1/drives/"+d.id+"/test", nil).ID
}

// object is a JSON object in a request.
type object map[string]any

// queue adds a job of a kind with its parameters and returns its number.
func (s *scenario) queue(kind string, params object) int64 {
	s.t.Helper()
	body := object{"kind": kind}
	for name, value := range params {
		body[name] = value
	}
	return send[api.Job](s, http.MethodPost, "/api/v1/jobs", body).ID
}

// tell asks for a change of a job: pause, resume, cancel, skip or run-now.
func (s *scenario) tell(job int64, verb string) {
	s.t.Helper()
	send[api.Job](s, http.MethodPost, fmt.Sprintf("/api/v1/jobs/%d/%s", job, verb), nil)
}

func (s *scenario) job(id int64) api.Job {
	s.t.Helper()
	return get[api.Job](s, jobPath(id))
}

func jobPath(id int64) string { return fmt.Sprintf("/api/v1/jobs/%d", id) }

// wait returns when a job has reached a state, such as "done", or has begun a step,
// such as "write". It ends the test when the job cannot get there any more by
// itself.
func (s *scenario) wait(id int64, what string) api.Job {
	s.t.Helper()
	return s.waitUntil(id, what, func(j api.Job) bool {
		for _, step := range j.Steps {
			if step.Name == what && step.State != job.StepPending {
				return true
			}
		}
		return string(j.State) == what
	})
}

// waitUntil is wait for anything else, such as the second tape of a job. what
// describes it for the message of a failure. reached gets the job now and after each
// change of it, also of its progress.
func (s *scenario) waitUntil(id int64, what string, reached func(api.Job) bool) api.Job {
	s.t.Helper()
	j, err := s.follow(id, reached)
	if err != nil {
		s.t.Fatalf("job %d does not reach %q: %v\n%s", id, what, err, describeJob(j))
	}
	return j
}

func (s *scenario) follow(id int64, reached func(api.Job) bool) (last api.Job, err error) {
	s.t.Helper()
	found := false
	err = s.watch(jobPath(id), []string{"job.updated", "job.progress"}, func(content []byte) (bool, error) {
		j, err := decode[api.Job](content)
		if err != nil || j.ID != id {
			return false, err
		}
		last, found = j, reached(j)
		if w := j.Wait; j.State == job.Waiting && w.Reason == job.ReasonTape && w.Tape != "" && j.TapeIndex > 0 && (j.TapeIndex > len(j.Tapes) || j.Tapes[j.TapeIndex-1] != w.Tape) {
			s.t.Errorf("job %d asks for %s and says that it is at tape %d of %v", id, w.Tape, j.TapeIndex, j.Tapes)
		}
		switch {
		case found:
			return true, nil
		case j.State == job.Paused, j.State == job.Stopped, j.State.Finished():
			return false, fmt.Errorf("it is %s", j.State)
		}
		return false, nil
	})
	if err == nil {
		// Whatever else the engine does at this moment is over too.
		jobtest.Settle()
	}
	return last, err
}

// collect creates a collection of folders on the NAS and returns its id.
func (s *scenario) collect(name string, kind collection.Kind, folders ...string) string {
	s.t.Helper()
	list := []object{}
	for _, f := range folders {
		list = append(list, object{"path": s.nas.path(f)})
	}
	return send[api.Collection](s, http.MethodPost, "/api/v1/collections", object{"name": name, "kind": kind, "folders": list}).ID
}

func (s *scenario) collection(id string) api.Collection {
	s.t.Helper()
	return get[api.Collection](s, "/api/v1/collections/"+id)
}

// scan compares the NAS with the catalog and returns when that is done and every
// new file has its hash.
func (s *scenario) scan() api.ScanStatus {
	s.t.Helper()
	send[api.ScanStatus](s, http.MethodPost, "/api/v1/scan", object{})
	var status api.ScanStatus
	err := s.watch("/api/v1/scan", []string{"scan.done", "scan.progress"}, func(content []byte) (done bool, err error) {
		status, err = decode[api.ScanStatus](content)
		return status.State == "idle" && status.Result != nil, err
	})
	if err != nil {
		s.t.Fatalf("the scan does not end: %v\n%+v", err, status)
	}
	jobtest.Settle()
	return status
}

// restart stops the application as "docker stop" does and starts it again on the
// same data. The drives stay on.
func (s *scenario) restart() {
	s.t.Helper()
	if err := s.process.stop(); err != nil {
		s.t.Fatalf("the server did not stop properly: %v", err)
	}
	s.process = newProcess(s, s.process.dir)
	s.process.start()
}

// cutPower turns off the whole house for a minute, wherever the application is at
// this moment. Then the drives and the application start again, with what was
// committed or synced.
func (s *scenario) cutPower() {
	s.t.Helper()
	s.process.losePower()
	s.awaitPowerCut()
}

// awaitPowerCut does the same at the moment for which a drive was prepared, with
// PowerOffAfter or PowerOffAtSync. It waits until then.
func (s *scenario) awaitPowerCut() {
	s.t.Helper()
	old := s.process
	select {
	case <-old.power.Done():
	case <-time.After(patience):
		s.t.Fatal("no power cut; prepare a drive or backup before the operation gets there")
	}
	old.stop() // it has lost everything, so what it says does not matter
	s.must(old.afterCut)
	s.pass(time.Minute)
	for _, d := range s.drives {
		d.CrashApp()
		d.PowerOn()
	}
	if s.dark != nil {
		s.dark()
		s.dark = nil
	}
	s.cuts++ // so the computer was started anew
	s.process = newProcess(s, old.next())
	s.process.start()
}
