package ltfs

import (
	"context"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// refused is a drive that tape.Refusal refuses. Discover lists it, so that the user learns
// why it is not used, but nothing ever opens its device. The registry takes only its Info.
type refused struct{ info tape.DriveInfo }

var _ tape.Drive = refused{}

func (d refused) err() error {
	return fmt.Errorf("%w: %s", tape.ErrGeneration, tape.Refusal(d.info, nil))
}

func (d refused) Info() tape.DriveInfo                             { return d.info }
func (d refused) Status(context.Context) (tape.Status, error)      { return tape.Status{}, d.err() }
func (d refused) Load(context.Context) error                       { return d.err() }
func (d refused) Eject() error                                     { return d.err() }
func (d refused) Format(context.Context, tape.FormatOptions) error { return d.err() }
func (d refused) Erase(context.Context, string) error              { return d.err() }
func (d refused) Mount(context.Context, tape.MountMode) (tape.Volume, error) {
	return nil, d.err()
}
