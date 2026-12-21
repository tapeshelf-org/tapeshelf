package preview

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// waitingProgram stays alive until the test has inspected its priority. start applies
// the limits before returning; a pipe avoids racing a short-lived child or sleeping.
func waitingProgram(t *testing.T) *program {
	t.Helper()
	from, to, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { from.Close(); to.Close() })
	p, err := start("/bin/sh", nil, []string{"-c", "read answer"}, from, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.kill)
	return p
}

func wantLowestPriority(t *testing.T, p *program) {
	t.Helper()
	priority, err := unix.Getpriority(unix.PRIO_PROCESS, p.cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	// Linux returns 20 - nice.
	priority = 20 - priority
	if priority != 19 {
		t.Errorf("the program has nice %d, want 19", priority)
	}
}

func TestProgramsRunAtLowestPriority(t *testing.T) {
	t.Parallel()
	p := waitingProgram(t)
	wantLowestPriority(t, p)
	const forProcess = 1 // IOPRIO_WHO_PROCESS
	priority, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, forProcess, uintptr(p.cmd.Process.Pid), 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	const idle = 3 // IOPRIO_CLASS_IDLE, the lowest disk priority
	if class := priority >> 13; class != idle {
		t.Errorf("the program has I/O class %d, want idle (%d)", class, idle)
	}
}
