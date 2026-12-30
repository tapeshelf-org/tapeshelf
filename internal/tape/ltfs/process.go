package ltfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Names in Config.StateDir.
const (
	logFile    = "messages.log" // standard error of the running program; also the lock
	outputFile = "output.txt"   // standard output of the running program
	workDir    = "work"         // LTFS keeps copies of indexes here
)

const (
	// pollInterval is how often the messages of a running program are read.
	pollInterval = 100 * time.Millisecond
	// maxLine limits a line without an end.
	maxLine = 64 << 10
	// maxMessages limits the messages that a running program keeps in memory.
	maxMessages = 2000
)

// lock makes sure that no other LTFS program runs for this drive. It locks the
// file for the messages. The program inherits the lock with its standard error,
// so the lock lasts as long as the program, even if tapeshelf ends before.
func (d *Device) lock() (*os.File, error) {
	if err := os.MkdirAll(d.stateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(d.path(logFile), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("another LTFS program runs: %w", tape.ErrBusy)
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return f, nil
}

// process is a running LTFS program.
type process struct {
	program  string
	cmd      *exec.Cmd
	patience time.Duration
	log      *slog.Logger
	// touchesTape is the message before the first access that can write.
	touchesTape string

	ready chan struct{} // closed at the message 14029I
	// done is closed when the program has exited and all its messages are read.
	done chan struct{}

	mu       sync.Mutex
	stderr   *os.File
	partial  []byte // the start of a line
	messages []Message
	dropped  int // messages that are not kept any more
	touched  bool
	isReady  bool
}

// start runs a program. It takes over the lock, also when it fails.
func (d *Device) start(lock *os.File, touchesTape, program string, args ...string) (*process, error) {
	defer lock.Close() // the program has its own copy
	if err := lock.Truncate(0); err != nil {
		return nil, err
	}
	stdout, err := os.OpenFile(d.path(outputFile), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer stdout.Close()

	cmd := exec.Command(program, args...)
	cmd.Stdout = stdout
	cmd.Stderr = lock
	// LTFS converts names and messages to the character set of the locale, and
	// ltfsck prints times in the local time zone.
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8", "TZ=UTC")
	// A session of its own keeps Ctrl-C in a terminal away from LTFS.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	stderr, err := os.Open(d.path(logFile))
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stderr.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%s: %w", program, ErrNotInstalled)
		}
		return nil, fmt.Errorf("start %s: %w", program, err)
	}
	p := &process{
		program:     program,
		cmd:         cmd,
		patience:    d.patience,
		log:         d.log,
		touchesTape: touchesTape,
		ready:       make(chan struct{}),
		done:        make(chan struct{}),
		stderr:      stderr,
	}
	p.log.Debug("started an LTFS program", "program", program, "args", args, "pid", cmd.Process.Pid)
	go p.watch()
	return p, nil
}

// watch reads the messages until the program exits.
func (p *process) watch() {
	exited := make(chan struct{})
	go func() {
		// The error repeats the exit status, which is in cmd.ProcessState.
		_ = p.cmd.Wait()
		close(exited)
	}()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			p.read()
		case <-exited:
			p.read()
			p.mu.Lock()
			if len(p.partial) > 0 {
				p.add(p.partial)
				p.partial = nil
			}
			p.stderr.Close()
			p.mu.Unlock()
			close(p.done)
			return
		}
	}
}

// read handles the messages that the program has written since the last call.
func (p *process) read() {
	p.mu.Lock()
	defer p.mu.Unlock()
	buf := make([]byte, 32<<10)
	for {
		n, err := p.stderr.Read(buf)
		p.partial = append(p.partial, buf[:n]...)
		for {
			line, rest, found := bytes.Cut(p.partial, []byte("\n"))
			if !found {
				break
			}
			p.add(bytes.TrimSuffix(line, []byte("\r")))
			p.partial = rest
		}
		if len(p.partial) > maxLine {
			p.add(p.partial)
			p.partial = nil
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
				p.log.Error("cannot read the messages of LTFS", "err", err)
			}
			return
		}
	}
}

func (p *process) add(line []byte) {
	m := parseMessage(string(line))
	m.log(p.log, p.program)
	if m.ID == noTimeouts {
		return // it would push out the messages that say why something failed
	}
	if len(p.messages) == maxMessages {
		p.dropped += maxMessages / 2
		p.messages = append([]Message(nil), p.messages[maxMessages/2:]...)
	}
	p.messages = append(p.messages, m)
	if m.ID == p.touchesTape {
		p.touched = true
	}
	if m.ID == "14029I" && !p.isReady { // ready to receive file system requests
		p.isReady = true
		close(p.ready)
	}
}

// mark returns a position for since.
func (p *process) mark() int {
	p.read()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dropped + len(p.messages)
}

// since returns the messages after mark, up to now.
func (p *process) since(mark int) []Message {
	p.read()
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Message(nil), p.messages[max(0, mark-p.dropped):]...)
}

func (p *process) all() []Message { return p.since(0) }

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// finish waits for the end of the program and ends it when ctx ends first.
func (p *process) finish(ctx context.Context) {
	select {
	case <-p.done:
	case <-ctx.Done():
		p.stop()
	}
}

// stop sends SIGTERM and waits for the end of the program. LTFS handles the
// signal between two steps. It is killed only if it does not react and cannot
// have written to the tape. tape_wait_device_ready in libltfs/tape.c is a place
// where LTFS does not look for the signal and may stay forever, when the drive
// cannot load the tape.
func (p *process) stop() {
	p.signal(syscall.SIGTERM)
	ticker := time.NewTicker(p.patience)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
		}
		p.read()
		p.mu.Lock()
		touched := p.touched
		p.mu.Unlock()
		if touched {
			p.log.Warn("waiting for an LTFS program that may be writing to the tape", "program", p.program)
			continue
		}
		p.log.Warn("killing an LTFS program that does not react", "program", p.program)
		p.signal(syscall.SIGKILL)
	}
}

func (p *process) signal(s os.Signal) {
	if err := p.cmd.Process.Signal(s); err != nil && !errors.Is(err, os.ErrProcessDone) {
		p.log.Error("cannot send a signal to an LTFS program", "program", p.program, "signal", s, "err", err)
	}
}

// status returns the exit status. Call it only after done is closed.
func (p *process) status() int { return p.cmd.ProcessState.ExitCode() }

// failure returns an Error for a program that has exited, with the given cause
// or else with the one that its messages name.
func (p *process) failure(cause error) error {
	messages := p.all()
	if cause == nil {
		cause = classify(messages)
	}
	return &Error{Program: p.program, Status: p.status(), Messages: worthReporting(messages), Err: cause}
}

// endedByOthers is failure(nil), with the cause tape.ErrProgramEnded if something else has ended the
// program: a job then waits, looks at the tape and goes on. It does not do so for ever, because the
// engine counts how often that happens.
//
// Call it only when nobody here has ended the program.
func (p *process) endedByOthers() error {
	status, _ := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !fromOutside(status, p.all()) {
		return p.failure(nil)
	}
	return p.failure(fmt.Errorf("something else has ended the program: %w", tape.ErrProgramEnded))
}

// fromOutside reports whether a program ended without a reason of its own. The kernel ends one when
// the memory is full, and somebody can do it by hand. A crash is not that, because what is on the tape
// may be its cause, and then it would come each time. Neither is the end of a program that has named
// another cause before.
func fromOutside(status syscall.WaitStatus, messages []Message) bool {
	if classify(messages) != nil {
		return false
	}
	if status.Signaled() {
		switch status.Signal() {
		case syscall.SIGKILL, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP:
			return true
		}
	}
	return has(messages, "17159I") // "Process was interrupted by user", after a signal that LTFS handles
}

// interrupted is the error of a program that ended because ctx did.
func (p *process) interrupted(ctx context.Context) error {
	return fmt.Errorf("%s was interrupted: %w", p.program, ctx.Err())
}
