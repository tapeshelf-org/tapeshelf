package chromium

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// cleanUp runs in a shell that outlives this process. Its file descriptor 3 is a
// pipe that nobody writes to, so `cat` returns when this process closes the other
// end or is gone.
//
// The name of the profile is on the command line of every process of the
// browser. On macOS, the browser has its socket in a directory next to the
// profile, and leaves it there when it is killed.
//
// The end of the output says that the cleaning is over, so the shell itself ends it.
// Many shells become the last program instead of waiting for it, and rm closes its
// output a moment before it ends.
const cleanUp = `(
	cat <&3
	tries=0
	while pkill -KILL -f "/$NAME([^0-9]|\$)" && [ $tries -lt 100 ]; do
		tries=$((tries + 1))
		sleep 0.05
	done
	socket=$(readlink "$PROFILE/SingletonSocket")
	case "$socket" in
		/*/SingletonSocket) rm -rf "${socket%/SingletonSocket}" ;;
	esac
	rm -rf "$PROFILE"
	exec >&-
) &`

// A cleaner kills what is left of a browser and deletes its profile, at the
// latest when this process ends. Deferred calls and signal handlers cannot do
// that: they do not run when a test panics, when `go test` reaches its timeout or
// when testbudget kills the tier.
type cleaner struct {
	profile  string
	lifeline *os.File // closing it starts the cleaning
	done     *os.File // ends when the cleaning has ended
}

func startCleaner(profile string) (*cleaner, error) {
	childLifeline, lifeline, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer childLifeline.Close()
	done, childDone, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, lifeline.Close())
	}
	defer childDone.Close()

	cmd := exec.Command("/bin/sh", "-c", cleanUp)
	// Without the variable by which testbudget finds the processes of a tier: it
	// would kill the cleaner together with the browser. For the same reason the
	// shell puts the work into the background and exits, and has a session of its
	// own. The cleaner ends by itself, a moment after the browser.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "PROFILE=" + profile, "NAME=" + filepath.Base(profile)}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{childLifeline}
	cmd.Stdout = childDone
	if err := cmd.Run(); err != nil {
		return nil, errors.Join(fmt.Errorf("start the shell that cleans up after the browser: %w", err),
			lifeline.Close(), done.Close())
	}
	return &cleaner{profile: profile, lifeline: lifeline, done: done}, nil
}

// finish cleans up now and waits until that is done.
func (c *cleaner) finish() error {
	err := errors.Join(c.lifeline.Close(), c.done.SetReadDeadline(time.Now().Add(limit)))
	if err == nil {
		_, err = io.Copy(io.Discard, c.done)
	}
	if err := errors.Join(err, c.done.Close()); err != nil {
		return fmt.Errorf("clean up after the browser: %w", err)
	}
	if _, err := os.Stat(c.profile); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the profile %s of the browser could not be deleted", c.profile)
	}
	return nil
}
