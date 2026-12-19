//go:build !linux

package scsi

import (
	"errors"
	"testing"
)

func TestUnsupported(t *testing.T) {
	if d, err := Open("/dev/sg0"); !errors.Is(err, ErrUnsupported) || d != nil {
		t.Errorf("Open: %v", err)
	}
	if d, err := OpenWritable("/dev/sg0"); !errors.Is(err, ErrUnsupported) || d != nil {
		t.Errorf("OpenWritable: %v", err)
	}
}
