package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// marker is an environment variable set for every process of a tier. Children
// inherit it, so they can be found after they leave the process group or after
// their parent exits.
const marker = "TESTBUDGET_RUN"

// runProcess runs a program in its own process group. When ctx ends, it kills
// the program and everything the program started; an error then means that
// something survived.
func runProcess(ctx context.Context, dir string, argv []string, stdout, stderr io.Writer) error {
	mark := fmt.Sprintf("%s=%d-%d", marker, os.Getpid(), time.Now().UnixNano())
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(tierEnv(), mark)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A surviving child can hold the output pipes open; do not wait for it.
	cmd.WaitDelay = 5 * time.Second
	var killErr error
	cmd.Cancel = func() error {
		killErr = killAll(cmd.Process.Pid, mark)
		return nil
	}

	err := cmd.Run()
	if cmd.Process != nil {
		// Background processes must not outlive their tier. An error only means
		// that there are none.
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if ctx.Err() != nil {
		return killErr
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return errors.New("it exited, but a process that it started kept its output open")
	}
	return err
}

// tierEnv is the environment without the variables through which an outer make
// passes flags such as -i (ignore errors) to the make that a tier runs.
func tierEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return name == "MAKEFLAGS" || name == "MFLAGS" || name == "MAKELEVEL" || name == marker
	})
}

type process struct {
	parent int
	marked bool
}

// killAll kills the process group of root, the descendants of root and every
// process that carries mark. It repeats until none is left, because a process
// can start another one while the list is read.
//
// macOS hides the environment of its own programs, such as /bin/sleep. One of
// those escapes if it left the group and its parent had already exited.
func killAll(root int, mark string) error {
	// Stopping the group first keeps the parents alive until the list is read.
	// Killing them at once would make their children look unrelated.
	syscall.Kill(-root, syscall.SIGSTOP)
	var left []int
	for range 50 {
		all, err := listProcesses(mark)
		syscall.Kill(-root, syscall.SIGKILL)
		if err != nil {
			return fmt.Errorf("only the process group was killed, others may still run: %w", err)
		}
		left = left[:0]
		for pid, p := range all {
			if p.marked || descendsFrom(all, pid, root) {
				left = append(left, pid)
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		if len(left) == 0 {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("these processes survived being killed: %v", left)
}

func descendsFrom(all map[int]process, pid, root int) bool {
	// The bound guards against a loop from a process ID that was reused while
	// the list was read.
	for range len(all) {
		if pid == root {
			return true
		}
		p, ok := all[pid]
		if !ok {
			return false
		}
		pid = p.parent
	}
	return false
}

// listProcesses returns all live processes; a process is marked if its
// environment contains mark.
func listProcesses(mark string) (map[int]process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Both variants list every process and print the environment after the
	// command line.
	flags := "axeww"
	if runtime.GOOS == "darwin" {
		flags = "-AEww"
	}
	out, err := exec.CommandContext(ctx, "ps", flags, "-o", "pid=,ppid=,state=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	all := map[int]process{}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		// Z is a zombie. E is macOS for a process that is already exiting.
		if len(fields) < 3 || strings.ContainsAny(fields[2], "ZE") {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		parent, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue // the rest of a command line that contains a line break
		}
		all[pid] = process{parent, slices.Contains(fields[3:], mark)}
	}
	return all, nil
}
