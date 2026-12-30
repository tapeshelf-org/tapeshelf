package scsi

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// InUse reports whether err means that another program has the device open. No command
// was sent then. A drive that answers that it is busy is only ErrBusy.
func InUse(err error) bool { return errors.Is(err, syscall.EBUSY) }

// Most programs have a drive open for a moment only. The longest use that is not a job is
// a look at a tape that was just inserted, which took some seconds with an LTO-5 drive.
const (
	inUseLimit = 20 * time.Second
	inUseEvery = 500 * time.Millisecond
)

// Patience says how long to try again while another program uses the drive. The zero value
// is ready, and each use begins with a new one.
type Patience struct{ until time.Time }

// Again waits a moment and returns true, or returns false when it is time to give up. The
// time begins with the first call.
func (p *Patience) Again(ctx context.Context) bool {
	if p.until.IsZero() {
		p.until = time.Now().Add(inUseLimit)
	}
	if !time.Now().Before(p.until) {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(inUseEvery):
		return true
	}
}
