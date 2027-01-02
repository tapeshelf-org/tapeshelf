//go:build vtl

// Package vm runs the production image on virtual tape drives: with the real LTFS, the
// real SCSI layer of Linux and the settings of compose.yml, in the VM of vm.sh. The drives
// are from mhvtl, so this says nothing about speed, wear or the firmware of a real drive;
// docs/hardware-runs.md has what only a real one can answer.
//
// A VM that runs already is used and stays on, which makes it quicker to try something:
// start it with `test/vm/vm.sh up`.
package vm

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const root = "../.."

// The drives of guest.sh.
const (
	hp    = "11" // /dev/sg0
	ibm9  = "12" // /dev/sg1
	ibm10 = "13" // /dev/sg2
)

var devices = map[string]string{hp: "/dev/sg0", ibm9: "/dev/sg1", ibm10: "/dev/sg2"}

// media is how the names of the tapes for a drive end, as a barcode does.
var media = map[string]string{hp: "L5", ibm9: "L9", ibm10: "LA"}

func TestVirtualDrives(t *testing.T) {
	m := start(t)
	m.install()

	t.Run("recognised", func(t *testing.T) { m.with(t).recognised() })
	t.Run("another program has the drive", func(t *testing.T) { m.with(t).inUse() })
	t.Run("ltfs package", func(t *testing.T) {
		// HP comes first, because it resembles the drive that tapeshelf is made for.
		for _, drive := range []string{hp, ibm9, ibm10} {
			t.Run(devices[drive][len("/dev/"):], func(t *testing.T) { m.with(t).conformance(drive) })
		}
	})
	t.Run("reading the drive while LTFS writes", func(t *testing.T) { m.with(t).readWhileWriting() })
	t.Run("killed in the middle of a write", func(t *testing.T) { m.with(t).killed() })
	t.Run("restarted in the middle of a write", func(t *testing.T) { m.with(t).restarted() })
	t.Run("power cut in the middle of a write", func(t *testing.T) { m.with(t).powerCut() })
	t.Run("killed in the middle of an unmount", func(t *testing.T) { m.with(t).cutUnmount() })
	t.Run("summary that is replaced", func(t *testing.T) { m.with(t).summaries() })
	t.Run("read without LTFS", func(t *testing.T) {
		for _, drive := range []string{hp, ibm9} {
			t.Run(media[drive], func(t *testing.T) { m.with(t).direct(drive) })
		}
	})
	t.Run("snapshots on three tapes", func(t *testing.T) { m.with(t).chain() })
	t.Run("full tape", func(t *testing.T) { m.with(t).full() })
}

// machine is the VM.
type machine struct {
	t *testing.T
	// compose is the start of every command line of Docker Compose.
	compose string
}

func (m machine) with(t *testing.T) machine {
	m.t = t
	return m
}

func start(t *testing.T) machine {
	m := machine{t: t, compose: "cd /srv/repo && docker-compose -f compose.yml -f compose.vtl.yml "}
	if exec.Command("./vm.sh", "ssh", "true").Run() != nil {
		t.Cleanup(func() {
			if out, err := exec.Command("./vm.sh", "down").CombinedOutput(); err != nil {
				t.Errorf("vm.sh down: %v\n%s", err, out)
			}
		})
	}
	began := time.Now()
	if out, err := exec.Command("./vm.sh", "up").CombinedOutput(); err != nil {
		t.Fatalf("the VM for the virtual drives cannot run on this computer, so nothing was tested:\n%s", out)
	}
	t.Logf("the VM was ready after %s", time.Since(began).Round(time.Second))
	return m
}

// try runs a script in the VM as root.
func (m machine) try(script, stdin string) (string, error) {
	cmd := exec.CommandContext(m.t.Context(), "./vm.sh", "ssh", "set -eu\n"+script)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (m machine) run(script string) string {
	m.t.Helper()
	out, err := m.try(script, "")
	if err != nil {
		m.t.Fatalf("in the VM: %v\n%s\n%s", err, script, out)
	}
	return out
}

// contain runs a command in a new container of tapeshelf.
func (m machine) contain(options, command string) (string, error) {
	m.t.Helper()
	out, err := m.try(m.compose+"run --rm -T "+options+" tapeshelf "+command+" 2>&1", "")
	m.noDeepRecovery(out)
	return out, err
}

// noDeepRecovery looks for the repair that can ruin a tape without an end of data. ltfsck prints its whole
// command line (16088I), and then what it does (17139I, 17141I).
func (m machine) noDeepRecovery(log string) {
	m.t.Helper()
	for line := range strings.Lines(log) {
		if strings.Contains(line, "Launched by") && strings.Contains(line, "deep-recovery") || strings.Contains(line, "deep recovery operation") {
			m.t.Errorf("ltfsck was started with a deep recovery: %s", line)
		}
	}
}

// install builds the production image of this checkout and prepares the folders that
// compose.yml names. Nothing is left of the run before. The image has a name of its own, and
// Docker may not pull it: with that of compose.yml, the published one could run instead.
func (m machine) install() {
	began := time.Now()
	host := func(script string) {
		cmd := exec.CommandContext(m.t.Context(), "sh", "-euc", script)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			m.t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
	m.run(`
		if [ -d /srv/repo ]; then cd /srv/repo && docker-compose down --timeout 60 > /dev/null 2>&1; fi
		rm -rf /srv/repo /srv/tapeshelf /srv/bin /mnt/nas
		mkdir -p /srv/repo /srv/bin /srv/tapeshelf/data /srv/tapeshelf/staging
		mkdir -p /mnt/nas/photos /mnt/nas/projects /mnt/nas/backup/tapeshelf /mnt/nas/restore
		# With the daemons, the tapes leave the drives. As in guest.sh, one after the other, because
		# the first that appears gets the first name.
		systemctl stop vtltape@11 vtltape@12 vtltape@13
		for n in 0 1 2; do
			systemctl start vtltape@1$((n + 1))
			for _ in $(seq 300); do [ -e /dev/nst$n ] && [ -e /dev/sg$n ] && continue 2; sleep 0.2; done
			echo "the virtual drive $((n + 1)) does not appear" >&2
			exit 1
		done
		rm -rf /var/lib/mhvtl/*L5 /var/lib/mhvtl/*L9 /var/lib/mhvtl/*[LP]A`)
	host(`COPYFILE_DISABLE=1 tar cz Dockerfile .dockerignore Makefile compose.yml go.mod go.sum LICENSE cmd internal tools/licences test/exporters |
		test/vm/vm.sh ssh tar xz -C /srv/repo`)

	binary := filepath.Join(m.t.TempDir(), "ltfs.test")
	build := exec.CommandContext(m.t.Context(), "go", "test", "-c", "-tags", "hw", "-o", binary, "./internal/tape/ltfs")
	build.Dir = root
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+m.run("dpkg --print-architecture"), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		m.t.Fatalf("go test -c: %v\n%s", err, out)
	}
	host("test/vm/vm.sh ssh 'cat > /srv/bin/ltfs.test && chmod +x /srv/bin/ltfs.test' < '" + binary + "'")

	m.run(`
		cat > /srv/repo/compose.vtl.yml <<- END
		services:
		  tapeshelf:
		    image: tapeshelf/tapeshelf
		    pull_policy: never
		    environment:
		      TAPESHELF_DRIVE_DEVICE: auto
		END
		docker build --quiet --tag tapeshelf/tapeshelf --build-arg VERSION=vtl /srv/repo
		# The images of earlier runs would fill the disk.
		docker image prune --force
		docker builder prune --force --keep-storage 3GB`)
	m.t.Logf("the image was ready after %s", time.Since(began).Round(time.Second))
}

// blank makes a new tape with 1.5 GB, half of it for each partition. LTFS calls it a tape of
// 393 MB.
func (m machine) blank(name string) {
	m.t.Helper()
	density := map[string]string{"L5": "LTO5", "L9": "LTO9", "LA": "LTO10", "PA": "LTO10P"}[name[len(name)-2:]]
	m.run("mktape -l 10 -m " + name + " -s 1500 -t data -d " + density)
}

// insert and eject are the hand of the user.
func (m machine) insert(drive, name string) {
	m.t.Helper()
	m.run("vtlcmd " + drive + " load " + name)
}

func (m machine) eject(drive, name string) {
	m.t.Helper()
	if out := m.run("vtlcmd " + drive + " unload " + name); !strings.Contains(out, "Unloaded OK") {
		m.t.Fatalf("eject %s: %s", name, out)
	}
}

var cartridge = regexp.MustCompile(`cartridge serial +(\S+)`)

// serial is the number in the chip of the tape in a drive.
func (m machine) serial(drive string) string {
	m.t.Helper()
	out, err := m.contain("", "tapeshelf lab probe --drive "+devices[drive])
	found := cartridge.FindStringSubmatch(out)
	if err != nil || found == nil {
		m.t.Fatalf("lab probe: %v\n%s", err, out)
	}
	return found[1]
}

// recognised reads what a drive and the chip of a tape say, through SG_IO.
func (m machine) recognised() {
	for name, tt := range map[string]struct{ drive, is, tape string }{
		"P00001L5": {hp, "HP Ultrium 5-SCSI, firmware Z64D, serial number VTLDRIVE01", "LTO-5 data"},
		"P00002L9": {ibm9, "IBM ULT3580-TD9, firmware Q3F5, serial number VTLDRIVE02", "LTO-9 data"},
		"P00003LA": {ibm10, "IBM ULT3580-TDA, firmware T3F0, serial number VTLDRIVE03", "LTO-10 data"},
		"P00004PA": {ibm10, "IBM ULT3580-TDA, firmware T3F0, serial number VTLDRIVE03", "LTO-10 P data"},
	} {
		drive := tt.drive
		m.blank(name)
		m.insert(drive, name)
		out, err := m.contain("", "tapeshelf lab probe --drive "+devices[drive])
		for _, want := range []string{tt.is, name + "_", tt.tape, "tape ready: ok", "beginning of the tape: nothing, because the tape is blank"} {
			if err != nil || !strings.Contains(out, want) {
				m.t.Errorf("lab probe does not say %q: %v\n%s", want, err, out)
			}
		}
		m.eject(drive, name)
	}
}

// inUse keeps a drive from tapeshelf and from LTFS, as a second program does that looks at a
// new tape. Linux and the real mkltfs have to say so in the words that tapeshelf expects.
func (m machine) inUse() {
	const name = "P00005L5"
	m.blank(name)
	m.insert(hp, name)
	defer m.eject(hp, name)
	lab := "tapeshelf lab throughput --drive " + devices[hp] + " --rates 20 --buffers 4MB --case-size 20MB --erase " + m.serial(hp)
	occupy := func(seconds string) {
		m.run("nohup sh -c 'exec 3<> " + devices[hp] + "; sleep " + seconds + "' > /dev/null 2>&1 &")
	}

	occupy("60")
	out, err := m.contain("", "mkltfs -d "+devices[hp])
	if want := "failed to open " + devices[hp] + " (16)"; err == nil || !strings.Contains(out, want) {
		m.t.Errorf("mkltfs = %v, want %q:\n%s", err, want, out)
	}
	out, err = m.contain("", lab)
	if err == nil || !strings.Contains(out, "Another program uses the drive") || !strings.Contains(out, "the device is in use") || strings.Contains(out, "gone") {
		m.t.Errorf("lab throughput = %v, want that the drive is in use:\n%s", err, out)
	}
	time.Sleep(time.Minute)

	occupy("10")
	if out, err = m.contain("", lab); err != nil || !strings.Contains(out, "Another program uses the drive") {
		m.t.Errorf("lab throughput after a wait = %v:\n%s", err, out)
	}
}

// conformance runs the tests that a real drive has to pass, too. They fill the tape, and
// they kill LTFS in the middle of a write.
func (m machine) conformance(drive string) {
	name := "S000" + drive + media[drive]
	m.blank(name)
	m.insert(drive, name)
	out, err := m.contain(fmt.Sprintf("-v /srv/bin:/srv/bin:ro -e TAPESHELF_HW_FILL=1 -e TAPESHELF_HW_ERASE=T00007 -e TAPESHELF_HW_DEVICE=%s -e TAPESHELF_HW_CARTRIDGE=%s", devices[drive], m.serial(drive)),
		"/srv/bin/ltfs.test -test.v -test.run '^(TestRealPrograms|TestRealDrive)$'")
	if err != nil {
		m.t.Errorf("the tests have failed: %v\n%s", err, out)
	}
	// Without its settings, a test is skipped and says nothing about it.
	for _, name := range []string{"TestRealPrograms", "TestRealDrive", "TestRealDrive/suite/full_tape", "TestRealDrive/suite/power_cut",
		"TestRealDrive/asked_about_itself_while_mounted", "TestRealDrive/asked_during_an_unmount"} {
		if err == nil && !strings.Contains(out, "--- PASS: "+name+" ") {
			m.t.Errorf("%s did not run:\n%s", name, out)
		}
	}
	m.eject(drive, name)
}

// readWhileWriting shows that LTFS keeps /dev/sg* for itself, and that reading the drive
// by another way does not harm what is written.
func (m machine) readWhileWriting() {
	name := "R00001L5"
	m.blank(name)
	m.insert(hp, name)
	// With the rights that lab probe asks for.
	m.run(m.compose + `run --rm -T tapeshelf tapeshelf lab probe --drive /dev/sg0 | sed -n '/^services:/,/^$/p' > compose.lab.yml`)
	out, err := m.contain("", "true")
	if err != nil {
		m.t.Fatalf("%v\n%s", err, out)
	}
	m.compose += "-f compose.lab.yml "
	out, err = m.contain("", "tapeshelf lab sgio --drive /dev/sg0 --erase "+m.serial(hp)+" --phase 3s --interval 250ms --rate 10 --file-size 5MB --buffer 16MB")
	for _, want := range []string{
		`mounted, writing  attributes .* works`,
		`mounted, writing  sg +cannot be opened: .* the device is in use`,
		`mounted, writing  bsg .* 0 LTFS problems  works`,
		`mounted, writing  nst .* 0 LTFS problems  works`,
		`[1-9]\d* files that were written meanwhile were read back, 0 of them damaged`,
	} {
		if err != nil || !regexp.MustCompile(want).MatchString(out) {
			m.t.Errorf("lab sgio does not say %q: %v\n%s", want, err, out)
		}
	}
	m.eject(hp, name)
}

// killed ends the whole container with SIGKILL while the real program writes a tape.
// Docker starts it again, and the job has to go on by itself and lose nothing.
func (m machine) killed() {
	// Files of 20 MB, and small ones for the packs.
	m.run(`
		cd /mnt/nas/photos
		mkdir 'Zażółć gęślą'
		for i in $(seq 15); do head -c $((20000000 + i * 777)) /dev/urandom > "Zażółć gęślą/$i.raw"; done
		for i in $(seq 200); do head -c $((i * 91)) /dev/urandom > "note $i.txt"; done
		chown 1234:2345 'note 7.txt'
		chmod 640 'note 7.txt'`)
	m.begin()
	m.blank("K00001L5")
	m.insert(hp, "K00001L5")
	m.await("the blank tape", func() bool { return m.loaded().Blank })
	m.collect("photos")
	m.when("K00001L5", 100_000_000, "kill -9 $pid")
	id := m.write("photos")
	m.finished(id)
	if log := m.log(id); !strings.Contains(log, "tapeshelf was stopped while this job ran.") {
		m.t.Errorf("the job was not interrupted:\n%s", log)
	}
	if m.repairs() == 0 {
		m.t.Errorf("the tape was not left open, so the kill did not hit the write:\n%s", tail(m.run(m.compose+"logs --no-color 2>&1")))
	}
	m.photosAre("K00001L5")
}

// restarted restarts the container while the real program writes a tape, with the photos of killed. A
// virtual drive needs almost no time for an unmount. So it stands still for 20 seconds, as a real one
// takes to write both indexes. LTFS has to finish nevertheless, and the job goes on with a clean tape.
func (m machine) restarted() {
	m.begin()
	m.blank("R00002L5")
	m.insert(hp, "R00002L5")
	m.await("the blank tape", func() bool { return m.loaded().Blank })
	m.collect("photos")
	m.when("R00002L5", 100_000_000, "pkill -STOP -x vtltape; (sleep 20; pkill -CONT -x vtltape) & "+m.compose+"restart")
	id := m.write("photos")
	m.finished(id)
	if log := m.log(id); !strings.Contains(log, "tapeshelf was stopped while this job ran.") {
		m.t.Errorf("the job was not interrupted:\n%s", log)
	}
	log := m.run(m.compose + "logs --no-color 2>&1")
	if !strings.Contains(log, "waiting until LTFS has finished with the tape") || !strings.Contains(log, "msg=stopped") || strings.Contains(log, "continues from its last checkpoint") {
		m.t.Errorf("the stop did not wait for LTFS:\n%s", tail(log))
	}
	if n := m.repairs(); n != 0 {
		m.t.Errorf("the tape was left open %d times:\n%s", n, tail(log))
	}
	m.photosAre("R00002L5")
}

// when lets the VM itself do something as soon as a tape has more than some bytes, because a
// whole job can take less than two seconds. It looks a hundred times in a second. In the
// script, $pid is the first process of the container.
func (m machine) when(tape string, bytes int, script string) {
	m.t.Helper()
	m.run(fmt.Sprintf(`
		pid=$(docker inspect --format '{{.State.Pid}}' $(%sps --quiet tapeshelf))
		(
			for _ in $(seq 6000); do
				if [ "$(du -sb /var/lib/mhvtl/%s | cut -f 1)" -gt %d ]; then %s; break; fi
				sleep 0.01
			done
		) > /dev/null 2>&1 < /dev/null &`, m.compose, tape, bytes, script))
}

// repairs is how often the log says that a tape was left open, which an interrupted write does.
func (m machine) repairs() int {
	m.t.Helper()
	log := m.run(m.compose + "logs --no-color 2>&1")
	return strings.Count(log, "LTFS has completed the last session") + strings.Count(log, "the volume was not unmounted properly")
}

// photosAre checks that a job has brought all photos to one tape.
func (m machine) photosAre(tape string) {
	m.t.Helper()
	m.allOn("photos", tape)
}

// allOn checks that the jobs have brought a whole folder to one tape.
func (m machine) allOn(folder, tape string) {
	m.t.Helper()
	if n := m.waiting(folder); n != 0 {
		m.t.Errorf("%d bytes wait for a tape after the job", n)
	}
	m.run("rm -rf /mnt/nas/restore/back")
	m.restore(folder, tape)
	m.check("T001")
	m.end()
	m.eject(hp, tape)
	m.compare(folder, tape)
}

// powerCut kills LTFS and everything else in the middle of a write, and starts the whole
// computer again, with the photos of killed. The tape keeps what the drive has got; what a
// real drive loses of that is for docs/hardware-runs.md. The job asks before it goes on.
func (m machine) powerCut() {
	m.begin()
	m.blank("C00001L5")
	m.insert(hp, "C00001L5")
	m.await("the blank tape", func() bool { return m.loaded().Blank })
	m.collect("photos")
	const boot = "cat /proc/sys/kernel/random/boot_id"
	before := m.run(boot)
	// Docker must not start the container again. mhvtl has to end properly, because it does not
	// find its own list of blocks after a reset, and then writes over the beginning of the tape.
	m.when("C00001L5", 100_000_000, "pkill -STOP dockerd; kill -9 $pid; vtlcmd 11 exit; "+
		"for _ in $(seq 600); do pgrep -x vtltape || break; sleep 0.1; done; sync; echo b > /proc/sysrq-trigger")
	id := m.write("photos")
	m.await("the computer to start again", func() bool {
		now, err := m.try(boot, "")
		return err == nil && now != before
	})
	if out, err := exec.Command("./vm.sh", "up").CombinedOutput(); err != nil {
		m.t.Fatalf("vm.sh up: %v\n%s", err, out)
	}
	var j struct {
		State   string `json:"state"`
		Problem *int64 `json:"problem"`
	}
	m.await("the question after the power cut", func() bool {
		return m.ask("GET", fmt.Sprintf("/jobs/%d", id), nil, &j) == nil && j.State == "stopped" && j.Problem != nil
	})
	var p struct {
		Kind string `json:"kind"`
		Tape string `json:"tape"`
	}
	m.must(m.ask("GET", fmt.Sprintf("/problems/%d", *j.Problem), nil, &p))
	if p.Kind != "power_cut" || p.Tape != "T001" {
		m.t.Fatalf("the problem is %+v", p)
	}
	m.insert(hp, "C00001L5") // a virtual drive does not keep its tape
	m.must(m.ask("POST", fmt.Sprintf("/problems/%d/resolve", *j.Problem), map[string]any{"action": "continue"}, nil))
	m.finished(id)
	if m.repairs() == 0 {
		m.t.Errorf("the tape was not left open, so the power cut did not hit the write:\n%s", tail(m.run(m.compose+"logs --no-color 2>&1")))
	}
	m.photosAre("C00001L5")
}

// full writes more than a tape holds. tapeshelf takes a new one for what it is sold with,
// 1.4 TB, so the end comes much too early.
func (m machine) full() {
	m.run("rm -rf /mnt/nas/photos/* /mnt/nas/restore/back") // of the tests before; this one needs the room
	m.run(`cd /mnt/nas/projects; for i in $(seq 30); do head -c $((20000000 + i * 333)) /dev/urandom > "$i.iso"; done`)
	m.begin()
	m.collect("projects")
	m.blank("F00000L5")
	m.protect("F00000L5")
	m.insert(hp, "F00000L5")
	m.await("the write protection", func() bool { l := m.loaded(); return l.Blank && l.WriteProtected })
	id := m.write("projects")
	m.await("the job to wait, because it cannot write this tape", func() bool { return m.job(id).State == "waiting" })
	m.eject(hp, "F00000L5")

	m.blank("F00001L5")
	m.insert(hp, "F00001L5")
	m.await("the job to wait for the second tape", func() bool { j := m.job(id); return j.State == "waiting" && j.TapeIndex == 2 })
	rest := m.waiting("projects")
	if rest < 100e6 || rest > 500e6 {
		m.t.Errorf("%d bytes wait for another tape, so the first one was not full", rest)
	}
	m.eject(hp, "F00001L5")

	m.blank("F00002L5")
	m.insert(hp, "F00002L5")
	m.finished(id)
	if rest := m.waiting("projects"); rest != 0 {
		m.t.Errorf("%d bytes wait for a tape after both", rest)
	}
	m.restore("projects", "F00002L5", "F00001L5")
	m.end()
	m.eject(hp, "F00001L5")
	m.compare("projects", "F00001L5", "F00002L5")
}

// restore brings a folder back from its tapes and compares it with the NAS. The first tape is
// in the drive, and the last one stays there.
func (m machine) restore(folder string, tapes ...string) {
	m.t.Helper()
	var j job
	m.must(m.ask("POST", "/jobs", map[string]any{
		"kind": "restore", "folders": []any{map[string]any{"collection": folder, "path": "/storage/" + folder}}, "to": "/storage/restore/back",
	}, &j))
	for i, name := range tapes[1:] {
		m.await("the job to wait for the next tape", func() bool { j := m.job(j.ID); return j.State == "waiting" && j.TapeIndex == i+2 })
		m.eject(hp, tapes[i])
		m.insert(hp, name)
	}
	m.finished(j.ID)
	list := func(of string) string {
		return m.run("cd " + of + " && find . -type f -printf '%P %s %T@ %m %U:%G\n' | sort && find . -type f -print0 | sort -z | xargs -0 sha256sum")
	}
	if want, got := list("/mnt/nas/"+folder), list("/mnt/nas/restore/back/"+folder); got != want {
		m.t.Errorf("what came back is\n%s\nand on the NAS is\n%s\n%s", got, want, m.log(j.ID))
	}
}

// check reads the tape in the drive back, with everything that tapeshelf has written to it.
func (m machine) check(number string) {
	m.t.Helper()
	var j job
	m.must(m.ask("POST", "/tapes/"+number+"/check", nil, &j))
	m.finished(j.ID)
	if log := m.log(j.ID); !strings.Contains(log, "Nothing is wrong.") {
		m.t.Errorf("the check of %s says\n%s", number, log)
	}
}

// protect moves the switch in the corner of a cartridge, which must not be in a drive.
func (m machine) protect(name string) {
	m.t.Helper()
	m.run("edit_tape -l 10 -m " + name + " -w on")
}

// compare reads tapes without tapeshelf, as somebody does who has nothing else, and looks
// for every file of a folder of the NAS by its checksum. Small files are in tars. Then it throws the tapes away,
// because the disk of the VM is small, and the application needs 2 GB of it free.
func (m machine) compare(folder string, tapes ...string) {
	m.t.Helper()
	found := map[string]bool{}
	for _, name := range tapes {
		m.protect(name)
		m.insert(hp, name)
		m.run(`cat > /srv/bin/sums <<- 'END'
			#!/bin/sh
			set -eu
			mkdir /tmp/tape
			ltfs -o devname=/dev/sg0 /tmp/tape
			cd /tmp/tape
			if touch new 2> /dev/null; then echo 'the write protection does not work'; exit 1; fi
			find . -type f ! -path './_tapeshelf/*' -exec sha256sum {} +
			find . -name '*.tar' -exec tar --extract --to-command=sha256sum --file {} \;
			cd / && umount /tmp/tape
			while grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null; do sleep 0.1; done
			END
			chmod +x /srv/bin/sums`)
		out, err := m.contain("-v /srv/bin:/srv/bin:ro", "/srv/bin/sums")
		if err != nil {
			m.t.Fatalf("reading %s: %v\n%s", name, err, out)
		}
		for line := range strings.Lines(out) {
			if sum, _, ok := strings.Cut(line, " "); ok {
				found[strings.TrimPrefix(sum, `\`)] = true
			}
		}
		m.eject(hp, name)
		m.run("rm -rf /var/lib/mhvtl/" + name)
	}
	files := 0
	for line := range strings.Lines(m.run("cd /mnt/nas/" + folder + " && find . -type f -exec sha256sum {} +")) {
		sum, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		files++
		if !found[strings.TrimPrefix(sum, `\`)] { // sha256sum marks a name with a line break
			m.t.Errorf("%s is not on the tapes %q, or it is damaged", name, tapes)
		}
	}
	if files < 30 {
		m.t.Errorf("only %d files were compared", files)
	}
	m.t.Logf("compared %d files with those on %q", files, tapes)
}

// begin starts the application with an empty catalog and the first drive alone.
func (m machine) begin() {
	m.t.Helper()
	m.beginWith(hp)
}

// beginWith does it with another drive. There is only one, so that it is known which drive a job takes. A test
// that failed can have left a container and a tape in the drive.
func (m machine) beginWith(drive string) {
	m.t.Helper()
	m.run(m.compose + `down 2>&1
		for n in 11 12 13; do if [ $n != ` + drive + ` ]; then systemctl stop vtltape@$n; fi; done
		systemctl restart vtltape@` + drive + `
		rm -rf /srv/tapeshelf/data/*`)
	m.t.Cleanup(func() {
		if m.t.Failed() {
			log, _ := m.try(m.compose+"logs --no-color 2>&1", "")
			m.t.Logf("the end of the log of tapeshelf:\n%s", tail(log))
		}
	})
	m.run(m.compose + "up --detach --wait --wait-timeout 60 2>&1")
}

// end looks at the whole log of the application before it goes.
func (m machine) end() {
	m.t.Helper()
	log := m.run(m.compose + "logs --no-color 2>&1")
	m.noDeepRecovery(log)
	if !strings.Contains(log, "Launched by") {
		m.t.Error("the log does not say how the programs of LTFS were started, so it shows nothing about a deep recovery")
	}
	m.run(m.compose + "down 2>&1")
}

func tail(log string) string {
	lines := strings.Split(log, "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool { return strings.Contains(l, "level=INFO") && strings.Contains(l, "ltfs_message") })
	return strings.Join(lines[max(0, len(lines)-60):], "\n")
}

// ask sends a request to the API. The answer goes into to, unless it is nil.
func (m machine) ask(method, path string, body, to any) error {
	m.t.Helper()
	content, err := json.Marshal(body)
	if err != nil {
		m.t.Fatal(err)
	}
	out, err := m.try(fmt.Sprintf("curl --silent --show-error --fail-with-body --max-time 10 -X %s -H 'Content-Type: application/json' --data-binary @- 'http://localhost:8420/api/v1%s'", method, path), string(content))
	if err == nil && to != nil {
		err = json.Unmarshal([]byte(out), to)
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", method, path, err, out)
	}
	return nil
}

func (m machine) must(err error) {
	m.t.Helper()
	if err != nil {
		m.t.Fatal(err)
	}
}

// await asks every second until something has happened.
func (m machine) await(what string, happened func() bool) {
	m.t.Helper()
	for end := time.Now().Add(5 * time.Minute); !happened(); time.Sleep(time.Second) {
		if time.Now().After(end) {
			m.t.Fatalf("still no sign of this after 5 minutes: %s", what)
		}
	}
}

type loaded struct {
	Tape           string `json:"tape"`
	Blank          bool   `json:"blank"`
	Foreign        bool   `json:"foreign"`
	WriteProtected bool   `json:"write_protected"`
}

func (m machine) loaded() loaded {
	m.t.Helper()
	var drives []struct {
		ID     string  `json:"id"`
		Loaded *loaded `json:"loaded"`
	}
	m.must(m.ask("GET", "/drives", nil, &drives))
	for _, d := range drives {
		if d.ID == "VTLDRIVE01" && d.Loaded != nil {
			return *d.Loaded
		}
	}
	return loaded{}
}

// collect makes a collection of a folder of the NAS, and waits until tapeshelf knows all
// files in it.
func (m machine) collect(folder string) {
	m.t.Helper()
	m.must(m.ask("POST", "/collections", map[string]any{
		"name": folder, "kind": "archive", "folders": []any{map[string]any{"path": "/storage/" + folder}},
	}, nil))
	m.must(m.ask("POST", "/scan", struct{}{}, nil))
	var size int64
	_, err := fmt.Sscan(m.run("find /mnt/nas/"+folder+" -type f -printf '%s\\n' | awk '{ n += $1 } END { printf \"%d\", n }'"), &size)
	m.must(err)
	m.await("all files of "+folder, func() bool { return m.waiting(folder) == size })
	// Before the setup has ended, no write job begins. Doing it again changes nothing.
	m.must(m.ask("POST", "/setup/complete", map[string]any{"start_first_tape": false}, nil))
}

// waiting is how many bytes of a collection are not on a tape.
func (m machine) waiting(collection string) int64 {
	m.t.Helper()
	var c struct {
		Stats struct {
			Waiting int64 `json:"waiting_bytes"`
		} `json:"stats"`
	}
	m.must(m.ask("GET", "/collections/"+collection, nil, &c))
	return c.Stats.Waiting
}

type job struct {
	ID        int64  `json:"id"`
	State     string `json:"state"`
	TapeIndex int    `json:"tape_index"`
	Wait      *struct {
		Reason string `json:"reason"`
		Tape   string `json:"tape"`
	} `json:"wait"`
}

func (m machine) write(collection string) int64 {
	m.t.Helper()
	var j job
	m.must(m.ask("POST", "/jobs", map[string]any{"kind": "write", "collection": collection, "force": true}, &j))
	return j.ID
}

func (m machine) job(id int64) job {
	m.t.Helper()
	var j job
	m.must(m.ask("GET", fmt.Sprintf("/jobs/%d", id), nil, &j))
	return j
}

func (m machine) log(id int64) string {
	m.t.Helper()
	var log json.RawMessage
	m.must(m.ask("GET", fmt.Sprintf("/jobs/%d/log", id), nil, &log))
	return string(log)
}

// finished waits for the end of a job. After a kill, the application does not answer for
// some seconds.
func (m machine) finished(id int64) {
	m.t.Helper()
	var j job
	m.await(fmt.Sprintf("the end of job %d", id), func() bool {
		if m.ask("GET", fmt.Sprintf("/jobs/%d", id), nil, &j) != nil {
			return false
		}
		return slices.Contains([]string{"done", "failed", "cancelled", "stopped", "paused"}, j.State)
	})
	if j.State != "done" {
		m.t.Fatalf("job %d is %s:\n%s", id, j.State, m.log(id))
	}
}
