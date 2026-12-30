package ltfs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The fake LTFS programs are this test binary under other names. They print what
// the real programs of LTFS 2.4.9.0 printed in the production image, with the
// directory backend in place of a drive. The recordings are in testdata. Each
// contains its command line in the message "Launched by". Standard output is in
// *.stdout.
//
// Three recordings need an explanation:
//   - mount-needsrepair, check-needsrepair and repair come from a tape whose LTFS
//     was killed after a sync and more data. The volume change reference in the
//     cartridge memory was then changed by hand, as a drive does it.
//   - format-inuse is format-nodevice with the line 30210I that an HP LTO-5 drive gave while
//     another program had it open.
//   - format-notape has an invented end. Its last two lines are missing in the
//     original, because mkltfs repeats the lines before them for ever with the
//     directory backend.

// script tells a fake program what to do.
type script struct {
	Output string // the recording, without ".txt"
	Text   string // printed instead of a recording
	Exit   int
	// Until stops the output after the message with this ID, until SIGTERM comes.
	Until string
	// Deaf does nothing at SIGTERM and goes on at SIGUSR1.
	Deaf bool
}

// Files in the directory of the fake programs.
const (
	scriptFile = "script.json"
	argsFile   = "args.json"
	pidFile    = "pid"
)

func TestMain(m *testing.M) {
	switch name := filepath.Base(os.Args[0]); name {
	case "mkltfs", "ltfs", "ltfsck":
		// install makes its directory the only one on PATH.
		os.Exit(fakeProgram(os.Getenv("PATH")))
	}
	os.Exit(m.Run())
}

func fakeProgram(dir string) int {
	terminate, proceed := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(terminate, syscall.SIGTERM)
	signal.Notify(proceed, syscall.SIGUSR1)

	var s script
	content, err := os.ReadFile(filepath.Join(dir, scriptFile))
	if err == nil {
		err = json.Unmarshal(content, &s)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	args, _ := json.Marshal(os.Args[1:])
	if err := os.WriteFile(filepath.Join(dir, argsFile), args, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}

	output := s.Text
	if s.Output != "" {
		output = recording(dir, s.Output+".txt")
		os.Stdout.WriteString(recording(dir, s.Output+".stdout"))
	}
	before, after := output, ""
	if s.Until != "" {
		at := strings.Index(output, "LTFS"+s.Until)
		end := at + strings.Index(output[at:], "\n") + 1
		before, after = output[:end], output[end:]
	}
	os.Stderr.WriteString(before)
	if err := os.WriteFile(filepath.Join(dir, pidFile), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 99
	}
	if s.Until != "" || s.Deaf {
		<-terminate
		if s.Deaf {
			<-proceed
		}
	}
	os.Stderr.WriteString(after)
	return s.Exit
}

func recording(dir, name string) string {
	content, err := os.ReadFile(filepath.Join(dir, "testdata", name))
	if err != nil && strings.HasSuffix(name, ".txt") {
		return err.Error()
	}
	return string(content)
}

// fakes is the directory with the fake programs.
type fakes struct {
	t   *testing.T
	dir string
}

// install makes the fake programs the only ones on PATH and returns a Device that
// uses them, with a mountpoint and a kernel that belong to the test.
func install(t *testing.T, s script) (*Device, *fakeKernel) {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	testdata, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"mkltfs": self, "ltfs": self, "ltfsck": self, "testdata": testdata} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	// The race detector would hold up the end of every fake program for a second.
	t.Setenv("GORACE", "atexit_sleep_ms=0")

	log := &lockedBuffer{}
	d, err := New(Config{Name: "/dev/sg1", StateDir: filepath.Join(t.TempDir(), "state"),
		Log: slog.New(slog.NewJSONHandler(io.MultiWriter(log, t.Output()), &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	k := &fakeKernel{
		fakes: fakes{t, dir}, log: log, dir: filepath.Join(t.TempDir(), "mnt"),
		attributes: map[string]string{
			"volumeUUID": "a8b0d9a5-2f35-43c4-81d4-7dd1ef292673", "volumeName": volume, "volumeSerial": "T00001",
			"indexGeneration": "1", "indexLocation": "a:5",
		},
		usage: tape.Usage{Capacity: 2980577280, Free: 2977431552},
	}
	d.kernel = k
	k.play(s)
	t.Cleanup(func() {
		// Every test ends its programs. This is for the ones that fail.
		if t.Failed() {
			k.kill()
		}
	})
	return d, k
}

const volume = `Retro "Games" Żółw Vol. 1`

// play sets the script of the next program.
func (f fakes) play(s script) {
	f.t.Helper()
	content, err := json.Marshal(s)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, scriptFile), content, 0o600); err != nil {
		f.t.Fatal(err)
	}
	os.Remove(filepath.Join(f.dir, pidFile))
}

// args returns the arguments of the last program.
func (f fakes) args() []string {
	f.t.Helper()
	var args []string
	content, err := os.ReadFile(filepath.Join(f.dir, argsFile))
	if err == nil {
		err = json.Unmarshal(content, &args)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return args
}

func (f fakes) wantArgs(want ...string) {
	f.t.Helper()
	if got := f.args(); !slices.Equal(got, want) {
		f.t.Errorf("arguments\n got %q\nwant %q", got, want)
	}
}

// waitForPid waits until the program has printed all it prints by itself.
func (f fakes) waitForPid() {
	eventually(f.t, "the fake program does not run", func() bool { return f.pid() != 0 })
}

// eventually waits for something that another process does.
func eventually(t *testing.T, failure string, ok func() bool) {
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error(failure)
			return
		}
	}
}

func (f fakes) pid() int {
	content, _ := os.ReadFile(filepath.Join(f.dir, pidFile))
	pid, _ := strconv.Atoi(string(content))
	return pid
}

func (f fakes) kill() { f.signal(syscall.SIGKILL) }

func (f fakes) signal(s syscall.Signal) {
	if pid := f.pid(); pid != 0 {
		syscall.Kill(pid, s)
	}
}

// fakeKernel stands for a FUSE mount that is there as long as the fake ltfs runs.
type fakeKernel struct {
	fakes
	dir string // the mountpoint
	log *lockedBuffer

	mu         sync.Mutex
	attributes map[string]string
	usage      tape.Usage
	err        error // of every call, as after the death of LTFS
	syncErr    error
	syncs      int
	onSync     func() // runs during a sync
	unmountErr error
	unmounted  bool
	detached   bool
}

func (k *fakeKernel) getxattr(path, name string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case k.err != nil:
		return "", k.err
	case path != k.dir || k.unmounted || k.pid() == 0:
		return "", syscall.ENODATA
	}
	value, ok := k.attributes[strings.TrimPrefix(name, "user.ltfs.")]
	if !ok || !strings.HasPrefix(name, "user.ltfs.") {
		return "", syscall.ENODATA
	}
	return value, nil
}

func (k *fakeKernel) setxattr(path, name, value string) error {
	k.mu.Lock()
	onSync := k.onSync
	k.mu.Unlock()
	if onSync != nil {
		onSync()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if path != k.dir || name != "user.ltfs.sync" || value == "" {
		k.t.Errorf("setxattr(%q, %q, %q)", path, name, value)
	}
	if k.syncErr != nil {
		return k.syncErr
	}
	k.syncs++
	k.attributes["indexGeneration"] = strconv.Itoa(k.syncs + 1)
	k.attributes["indexLocation"] = "b:" + strconv.Itoa(10*k.syncs)
	return k.err
}

func (k *fakeKernel) statfs(string) (tape.Usage, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.usage, k.err
}

func (k *fakeKernel) unmount(path string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if path != k.dir {
		k.t.Errorf("unmount(%q)", path)
	}
	if k.unmountErr != nil {
		return k.unmountErr
	}
	k.unmounted = true
	k.signal(syscall.SIGTERM) // the fake ltfs goes on with its script
	return nil
}

func (k *fakeKernel) detach(string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.detached = true
	return nil
}

// set changes the fields under the lock.
func (k *fakeKernel) set(change func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	change()
}

func (k *fakeKernel) waitForLog(text string) {
	eventually(k.t, "the log does not say: "+text, func() bool { return strings.Contains(k.log.String(), text) })
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}
