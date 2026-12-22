package ltfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// kernel is how a Mount talks to the filesystem. LTFS offers its own functions as
// extended attributes of the root directory. Tests replace it, because a FUSE
// mount needs LTFS and privileges.
type kernel interface {
	getxattr(path, name string) (string, error)
	setxattr(path, name, value string) error
	statfs(path string) (tape.Usage, error)
	unmount(path string) error
	// detach removes a mountpoint whose LTFS is gone.
	detach(path string) error
}

// Names of the attributes of LTFS. Linux wants the prefix "user.".
const (
	attributePrefix = "user.ltfs."
	syncAttribute   = attributePrefix + "sync"
)

// call runs a system call that LTFS answers, or commands to the drive. They can take as
// long as the tape needs, and they cannot be interrupted: when ctx ends first, call returns
// and f goes on. It is always called, even if ctx has ended already.
func call[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := f()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		var none T
		return none, ctx.Err()
	}
}

func attribute(ctx context.Context, k kernel, dir, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	value, err := call(ctx, func() (string, error) { return k.getxattr(dir, attributePrefix+name) })
	if err != nil {
		return "", fmt.Errorf("read the LTFS attribute %s: %w", name, err)
	}
	return value, nil
}

// isDead reports whether err comes from a mountpoint whose LTFS is gone.
func isDead(err error) bool {
	return errors.Is(err, syscall.ENOTCONN) || errors.Is(err, syscall.ECONNABORTED)
}

func unmountError(dir string, err error) error {
	if errors.Is(err, syscall.EBUSY) {
		return fmt.Errorf("a program uses files on the tape: %w", tape.ErrBusy)
	}
	return &os.PathError{Op: "unmount", Path: dir, Err: err}
}

// dropDeadMount removes what a killed LTFS leaves at the mountpoint.
func (d *Device) dropDeadMount(dir string) error {
	if _, err := os.ReadDir(dir); !isDead(err) {
		return nil
	}
	d.log.Warn("removing the mountpoint of an LTFS that is gone", "mountpoint", dir)
	if err := d.kernel.detach(dir); err != nil {
		return unmountError(dir, err)
	}
	return nil
}
