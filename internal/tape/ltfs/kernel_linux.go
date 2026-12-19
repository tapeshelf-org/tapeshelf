package ltfs

import (
	"errors"
	"fmt"
	"syscall"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

type systemKernel struct{}

func (systemKernel) getxattr(path, name string) (string, error) {
	// The values that this package reads are short, except for the volume name.
	buf := make([]byte, 4096)
	for {
		n, err := syscall.Getxattr(path, name, buf)
		switch {
		case errors.Is(err, syscall.EINTR):
		case errors.Is(err, syscall.ERANGE) && len(buf) < 64<<10:
			buf = make([]byte, 2*len(buf))
		case err != nil:
			return "", noMedium(err)
		default:
			return string(buf[:n]), nil
		}
	}
}

func (systemKernel) setxattr(path, name, value string) error {
	// Not repeated after EINTR: the caller decides whether to sync again.
	return noMedium(syscall.Setxattr(path, name, []byte(value), 0))
}

func (systemKernel) statfs(path string) (tape.Usage, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return tape.Usage{}, noMedium(err)
	}
	size := int64(s.Bsize)
	return tape.Usage{Capacity: int64(s.Blocks) * size, Free: int64(s.Bfree) * size}, nil
}

func (systemKernel) unmount(path string) error { return syscall.Unmount(path, 0) }

func (systemKernel) detach(path string) error { return syscall.Unmount(path, syscall.MNT_DETACH) }

// noMedium translates the only error number that other systems do not have.
func noMedium(err error) error {
	if errors.Is(err, syscall.ENOMEDIUM) {
		return fmt.Errorf("%w: %w", tape.ErrNoTape, err)
	}
	return err
}
