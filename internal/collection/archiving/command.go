package archiving

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
)

// This file runs the command of a collection before its snapshots, for example to dump a
// database. It comes from the settings of the collection and from nowhere else: nothing that a
// scan has found is ever a part of it.

const (
	// commandLimit is long enough to dump a large database.
	commandLimit = time.Hour
	// maxOutput is how much of the output is kept. The end says what went wrong.
	maxOutput = 8 << 10
	// maxOutputLines is how many lines of that go into the log of the job, and maxOutputLine
	// how long they can be.
	maxOutputLines = 20
	maxOutputLine  = 300
)

// command runs the command of the collection. done is false if the job has to stop.
func (w *work) command(ctx context.Context) (out job.Outcome, done bool, err error) {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return job.Outcome{}, false, err
	}
	if c.Settings.Snapshot == nil || c.Settings.Snapshot.PreCommand == "" {
		return job.Outcome{}, true, nil
	}
	w.run.Detail("Running the command of the collection.")
	began := time.Now()
	said, err := run(ctx, w.commandLimit, c.Settings.Snapshot.PreCommand)
	if ctx.Err() != nil {
		return job.Outcome{}, false, ctx.Err()
	}
	what := "The command before the snapshot is done after %s."
	if err != nil {
		what = "The command before the snapshot has failed after %s."
	}
	if err := w.log(what, time.Since(began).Round(time.Second)); err != nil {
		return job.Outcome{}, false, err
	}
	for _, line := range said {
		if err := w.log("> %s", line); err != nil {
			return job.Outcome{}, false, err
		}
	}
	if err == nil {
		return job.Outcome{}, true, nil
	}
	p := problem.New{
		Kind: problem.CommandFailed, Drive: w.drive.Info().Serial,
		Message: fmt.Sprintf("The command that runs before each snapshot of %s %s. Nothing was written. Its output is in the log of the job.", c.Name, err),
	}
	return job.Stop(p.Message, 0).Opening(p), false, nil
}

// run runs a line of a shell and returns the last lines that it writes. When run returns,
// nothing runs any more of what the line has started, unless it has left its process group. The
// error ends a sentence about the command.
func run(ctx context.Context, limit time.Duration, line string) (said []string, err error) {
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errTooLong)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", line)
	cmd.Dir = "/"
	cmd.Env = commandEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	output := &lastBytes{}
	cmd.Stdout, cmd.Stderr = output, output // the same one, so they are in their order
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second // for a process that goes on in the background and keeps the output
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("could not be started: %w", err)
	}
	err = cmd.Wait()
	// What it has left behind. The number is not in use again this soon.
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	var exit *exec.ExitError
	switch {
	case err != nil && context.Cause(ctx) == errTooLong:
		err = fmt.Errorf("has not ended within %s, so it was killed", limit)
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		err = nil
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		err = fmt.Errorf("has failed with the exit code %d", exit.ExitCode())
	default:
		err = fmt.Errorf("has failed: %w", err)
	}
	return output.lines(), err
}

var errTooLong = errors.New("the command takes too long")

// commandEnvironment is what the command gets of the environment of tapeshelf. The rest is
// nobody's business: it can say where the secrets are.
func commandEnvironment() []string {
	env := []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LANG=C.UTF-8"}
	if zone, ok := os.LookupEnv("TZ"); ok {
		env = append(env, "TZ="+zone)
	}
	return env
}

// lastBytes keeps the end of what is written to it.
type lastBytes struct {
	mu   sync.Mutex // the last write can come after WaitDelay
	text []byte
	more bool // the beginning is missing
}

func (l *lastBytes) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = append(l.text, p[max(0, len(p)-maxOutput):]...)
	if over := len(l.text) - maxOutput; over > 0 {
		l.text, l.more = append(l.text[:0], l.text[over:]...), true
	}
	return len(p), nil
}

// lines returns the last lines, without characters that do something to a terminal.
func (l *lastBytes) lines() (lines []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for line := range strings.FieldsFuncSeq(strings.ToValidUTF8(string(l.text), "\uFFFD"), func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			switch {
			case r == '\t':
				return ' '
			case r < ' ' || r >= 0x7f && r < 0xa0 || r == 0x2028 || r == 0x2029 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069:
				return -1
			}
			return r
		}, line))
		if runes := []rune(line); len(runes) > maxOutputLine {
			line = string(runes[:maxOutputLine]) + "…"
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	if over := len(lines) - maxOutputLines; over > 0 {
		lines, l.more = lines[over:], true
	}
	if l.more {
		lines = append([]string{"(The beginning of the output is left out.)"}, lines...)
	}
	return lines
}
