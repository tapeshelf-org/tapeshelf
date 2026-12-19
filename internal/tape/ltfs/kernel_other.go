//go:build !linux

package ltfs

import (
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// systemKernel does nothing outside Linux. LTFS runs only in the container.
type systemKernel struct{}

func (systemKernel) getxattr(string, string) (string, error) { return "", errors.ErrUnsupported }
func (systemKernel) setxattr(string, string, string) error   { return errors.ErrUnsupported }
func (systemKernel) statfs(string) (tape.Usage, error)       { return tape.Usage{}, errors.ErrUnsupported }
func (systemKernel) unmount(string) error                    { return errors.ErrUnsupported }
func (systemKernel) detach(string) error                     { return errors.ErrUnsupported }
