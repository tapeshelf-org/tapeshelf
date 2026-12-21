package summarytest

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Program is a real exporter that runs.
type Program struct {
	t       *testing.T
	Address string
	cmd     *exec.Cmd
	mu      sync.Mutex
	log     strings.Builder
	written chan struct{} // something was added to log
}

// Exporters returns the path of a file in the folder with the exporters that tests run:
// test/exporters, where this repository keeps copies of those of tapeshelf-org/exporters, or
// the folder that TAPESHELF_TEST_EXPORTERS names, such as a checkout of that repository. Its
// CI runs the tests of the exporters this way, against a pinned version of tapeshelf. The
// test runs in a folder two levels below the root of the repository.
func Exporters(t *testing.T, path ...string) string {
	t.Helper()
	folder := os.Getenv("TAPESHELF_TEST_EXPORTERS")
	if folder == "" {
		folder = "../../test/exporters"
	}
	folder, err := filepath.Abs(filepath.Join(append([]string{folder}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

// Python runs an exporter that is written in Python, on the kit of Exporters, and says on
// which port it listens. Call it outside of a bubble.
func Python(t *testing.T, program string, environ ...string) *Program {
	t.Helper()
	program, err := filepath.Abs(program)
	if err != nil {
		t.Fatal(err)
	}
	kit := Exporters(t, "kit")
	p := &Program{t: t, cmd: exec.Command("python3", "-u", program), written: make(chan struct{}, 1)}
	// Only these variables, so that nothing of this computer matters.
	p.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "PYTHONPATH=" + kit, "PYTHONDONTWRITEBYTECODE=1", "TMPDIR=" + t.TempDir(),
		"HOST=127.0.0.1", "PORT=0"}, environ...)
	out, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p.cmd.Stdout, p.cmd.Stderr = in, in
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("this test runs an exporter, which needs Python 3: %v", err)
	}
	in.Close()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			p.mu.Lock()
			p.log.WriteString(lines.Text() + "\n")
			p.mu.Unlock()
			select {
			case p.written <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		p.cmd.Process.Signal(syscall.SIGTERM)
		kill := time.AfterFunc(10*time.Second, func() { p.cmd.Process.Kill() })
		defer kill.Stop()
		p.cmd.Wait()
		<-ended
		out.Close()
		if t.Failed() {
			t.Logf("the log of the exporter:\n%s", p.Text())
		}
	})
	port := p.WaitFor(`on port ([0-9]+)\n`)
	p.Address = "http://127.0.0.1:" + port[1]
	return p
}

// Kill ends the program at once, in the middle of an answer.
func (p *Program) Kill() error { return p.cmd.Process.Kill() }

// Text is everything that the program has written so far.
func (p *Program) Text() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.log.String()
}

// WaitFor waits until the log has something.
func (p *Program) WaitFor(pattern string) []string {
	p.t.Helper()
	limit := time.After(30 * time.Second)
	for {
		if found := regexp.MustCompile(pattern).FindStringSubmatch(p.Text()); found != nil {
			return found
		}
		select {
		case <-p.written:
		case <-limit:
			p.t.Fatalf("the log of the exporter never had %s", pattern)
		}
	}
}
