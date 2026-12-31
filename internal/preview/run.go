package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// failure is an error that the file is to blame for, and not tapeshelf or the NAS.
type failure struct {
	reason string
	late   bool // a program did not finish in time, so trying again at once is no use
	killed bool // a signal has ended a program
}

func (f failure) Error() string { return f.reason }

func failed(format string, args ...any) error { return failure{reason: fmt.Sprintf(format, args...)} }

func tooLate(name string, limit time.Duration) error {
	return failure{reason: fmt.Sprintf("%s did not finish within %s", name, limit), late: true}
}

// canPass says whether a failure may have come from the computer and not from the file: a program
// is killed too when there is no memory left, and is slow when everything else is.
func canPass(err error) bool {
	f, ok := errors.AsType[failure](err)
	return ok && (f.late || f.killed)
}

// Limits of one program. They are for files that nobody has seen before, so each is
// what a large photo or video needs, several times.
const (
	maxMemory = 2 << 30
	// grace is how long a program may take to end after it was killed. One that reads
	// from a share that is gone does not end at all; it is left behind.
	grace = 5 * time.Second
)

// environment is all that the programs get. No configuration of a user is read, and
// nothing else of tapeshelf's environment, which can have secrets, is passed on.
// more is what a single program needs besides.
func environment(more []string) []string {
	return append([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "LANG=C.UTF-8", "LC_ALL=C.UTF-8",
		// libvips then uses only the loaders that its authors trust with any file.
		"VIPS_BLOCK_UNTRUSTED=1",
		"VIPS_CONCURRENCY=1",
		// A large picture must not go to a temporary file instead of the memory.
		"VIPS_DISC_THRESHOLD=16g",
		// Each thread would get an arena of its own.
		"MALLOC_ARENA_MAX=2",
	}, more...)
}

// program is a running program, the leader of a process group of its own.
type program struct {
	name   string
	cmd    *exec.Cmd
	stderr *tail
	ended  chan struct{} // closed when Wait has returned
	result error         // of Wait
	once   sync.Once
}

// start runs a program. If it cannot be started, the error is not a failure.
func start(name string, env, args []string, stdin, stdout *os.File) (*program, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = "/"
	cmd.Env = environment(env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.Stdout = stdout
	p := &program{name: name, cmd: cmd, stderr: &tail{}, ended: make(chan struct{})}
	cmd.Stderr = p.stderr
	cmd.WaitDelay = time.Second // for a process that has left the group and keeps stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	// It has run for a moment without these limits, but has hardly read anything yet.
	restrain(cmd.Process.Pid)
	go func() {
		p.result = cmd.Wait()
		// What it has started itself. Its number is not in use again this soon.
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		close(p.ended)
	}()
	return p, nil
}

// kill ends the whole process group and waits for it, but not for ever.
func (p *program) kill() {
	p.once.Do(func() {
		select {
		case <-p.ended:
		default:
			syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
	})
	p.wait()
}

// wait returns whether the program has ended.
func (p *program) wait() bool {
	select {
	case <-p.ended:
		return true
	case <-time.After(grace):
		return false
	}
}

// problem says why a program that ended by itself did not do its work.
func (p *program) problem() failure {
	said := p.stderr.String()
	if said != "" {
		said = ": " + said
	}
	if exit, ok := errors.AsType[*exec.ExitError](p.result); ok {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return failure{reason: fmt.Sprintf("%s crashed (%s)%s", p.name, status.Signal(), said), killed: true}
		}
		return failure{reason: fmt.Sprintf("%s could not read it%s", p.name, said)}
	}
	return failure{reason: fmt.Sprintf("%s: %v%s", p.name, p.result, said)}
}

// fromMemory returns a file from which a program can read some bytes.
func fromMemory(content []byte) (*os.File, error) {
	from, to, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	go func() {
		to.Write(content) // it ends with an error when nobody reads any more
		to.Close()
	}()
	return from, nil
}

// run runs a program with a file as its standard input, and returns what it writes to
// its standard output. Nothing is ever written to the disk. The error is a failure if
// the file is to blame. env is for the environment, besides what every program has there.
func run(ctx context.Context, limit time.Duration, most int64, file *os.File, env []string, name string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	from, to, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer from.Close()
	p, err := start(name, env, args, file, to)
	to.Close()
	if err != nil {
		return nil, err
	}
	defer p.kill()
	deadline := time.Now().Add(limit)
	from.SetReadDeadline(deadline)
	defer context.AfterFunc(ctx, func() { from.SetReadDeadline(time.Now()) })()
	out, err := io.ReadAll(io.LimitReader(from, most+1))
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, os.ErrDeadlineExceeded):
		return nil, tooLate(name, limit)
	case err != nil:
		return nil, err
	case int64(len(out)) > most:
		return nil, failed("%s wrote more than %d bytes", name, most)
	}
	// It has closed its output, so it is about to end.
	select {
	case <-p.ended:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(max(time.Until(deadline), time.Second)):
		return nil, tooLate(name, limit)
	}
	if p.result != nil {
		return nil, p.problem()
	}
	return out, nil
}

// tail keeps the first lines that a program writes to its standard error, which have
// the reason more often than the last ones. It is safe for concurrent use.
type tail struct {
	mu   sync.Mutex
	text []byte
}

const maxSaid = 300

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if room := maxSaid - len(t.text); room > 0 {
		t.text = append(t.text, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return clean(noise.ReplaceAllString(string(t.text), ""), maxSaid)
}

// noise is what differs each time, in the lines of ffmpeg and libvips.
var noise = regexp.MustCompile(`\[[^\[\]\n]* @ 0x[0-9a-f]+\] |\(\S+:\d+\): \S+-WARNING \*\*: \S+ `)

func (t *tail) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = nil
}

// clean makes one line of a text that comes from a file or a program.
func clean(text string, most int) string {
	text = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(text, "�"), func(r rune) bool {
		return r <= ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r == '\u2028' || r == '\u2029' || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	}), " ")
	if runes := []rune(text); len(runes) > most {
		text = string(runes[:most])
	}
	return text
}
