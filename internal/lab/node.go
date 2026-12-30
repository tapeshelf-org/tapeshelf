package lab

import (
	"errors"
	"os"
	"syscall"
)

// tapeNode is the tape without LTFS, through the st driver of Linux. Opening and
// closing it must not move the tape, so only /dev/nst* is used.
type tapeNode interface {
	// write makes one block of p.
	write(p []byte) error
	// writeMark writes a file mark and returns when everything before it is on
	// the tape.
	writeMark() error
	rewind() error
	close() error
}

var errNotLinux = errors.New("tape drives work only on Linux")

// openCharDevice opens a device file without waiting for the device.
func openCharDevice(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
}
