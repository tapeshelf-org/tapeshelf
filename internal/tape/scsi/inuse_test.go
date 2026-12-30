package scsi

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestInUse(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"another program":         {&Error{Op: "open /dev/sg1", Kind: ErrBusy, Err: syscall.EBUSY}, true},
		"the drive says BUSY":     {&Error{Op: "INQUIRY", Kind: ErrBusy}, false},
		"the drive is gone":       {&Error{Op: "open /dev/sg1", Kind: ErrNoDevice, Err: syscall.ENXIO}, false},
		"it has been opened well": {nil, false},
	} {
		if got := InUse(tt.err); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestPatience(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		begun, tries := time.Now(), 1
		for p := (Patience{}); p.Again(t.Context()); tries++ {
		}
		if took := time.Since(begun); took != inUseLimit || tries != int(inUseLimit/inUseEvery)+1 {
			t.Errorf("%d tries in %v", tries, took)
		}
		ctx, cancel := context.WithTimeout(t.Context(), inUseEvery/2)
		defer cancel()
		begun = time.Now()
		var p Patience
		if p.Again(ctx) || time.Since(begun) != inUseEvery/2 || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("an interruption took %v", time.Since(begun))
		}
	})
}
