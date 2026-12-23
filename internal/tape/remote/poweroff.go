package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file switches off the computer with the drives. The main program can only ask for it. Whether
// that is possible at all is a setting of the Agent, and whether it is safe at this moment is decided
// here, from what the Agent itself knows of its drives and their spools; see docs/drive-agent.md.

// PowerSwitch switches the computer off.
type PowerSwitch interface {
	// Usable returns why it cannot be used now, or nil. It is called every few seconds.
	Usable() error
	// Press asks the computer to switch itself off, and does not wait for that.
	Press() error
	// Release takes back what Press has asked for. taken says that the computer had begun with it.
	Release() (taken bool, err error)
}

// PowerState is what an Agent says about switching off its computer. It says it only if its own
// settings allow it, so an Agent from before this field looks like one that does not.
type PowerState struct {
	// Broken is why it is not possible now although it is allowed, or "".
	Broken string `json:",omitempty"`
	// Off means that the Agent has asked its computer to switch itself off, and begins nothing new.
	Off bool `json:",omitempty"`
	// Failed is why the computer is still on although it was asked to switch itself off, and FailedAt
	// when the Agent gave that up. They stay until the next try.
	Failed   string    `json:",omitempty"`
	FailedAt time.Time `json:",omitzero"`
}

// power is what the Agent knows of it. It needs Agent.mu.
type power struct {
	// deciding means that a call finds out whether it is safe. What wants to use a drive waits for it.
	deciding bool
	off      bool
	waits    *time.Timer // until the computer should be off
	failed   string
	failedAt time.Time
}

// refusal is why the computer stays on. Its text is a sentence for the user. Every one is a
// tape.ErrBusy, so the main program can tell it from a call that has failed.
type refusal string

func (r refusal) Error() string { return string(r) }
func (refusal) Unwrap() error   { return tape.ErrBusy }

// powerOff is the call /poweroff. It has three steps, as an Erase, so that one that arrives late
// changes nothing: nobody may lose the computer that he has just switched on or woken up.
func (s *session) powerOff(c *call) error {
	var args struct{}
	return c.agreed(&args, func() error { return s.a.switchOff(c.ctx, s) })
}

// switchOff asks the computer to switch itself off, if nothing speaks against it. Afterwards nothing
// new begins in any drive, until the computer is off or the Agent gives up.
func (a *Agent) switchOff(ctx context.Context, s *session) error {
	a.mu.Lock()
	drives, err := a.mayDecide(s)
	if err != nil || a.power.off {
		a.mu.Unlock()
		return err
	}
	a.power.deciding = true
	a.mu.Unlock()

	err = safe(ctx, drives)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.power.deciding = false
	defer a.touch()
	if err == nil && a.stopping {
		err = tape.ErrDriveGone
	}
	if err == nil {
		err = a.o.Power.Press()
	}
	if err != nil {
		a.o.Log.Info("the computer stays on", "reason", err)
		return err
	}
	a.power = power{off: true, waits: time.AfterFunc(a.patience, a.stillOn)}
	a.o.Log.Info("tapeshelf switches this computer off, and nothing new begins")
	return nil
}

// mayDecide returns the drives to look at, or why the computer stays on without a look. It needs mu.
func (a *Agent) mayDecide(s *session) ([]*offered, error) {
	switch {
	case a.stopping || a.session != s:
		return nil, tape.ErrDriveGone
	case a.o.Power == nil:
		return nil, fmt.Errorf("the settings of the drive agent do not allow that tapeshelf switches the computer off: %w", errors.ErrUnsupported)
	case a.power.off:
		return nil, nil
	case a.power.deciding:
		return nil, refusal("The computer is just being asked whether it can be switched off.")
	}
	for u := range a.uses { // of every connection
		return nil, refusal(inUse(u))
	}
	return a.offered, nil
}

// inUse says what a drive does. It needs mu.
func inUse(u *use) string {
	switch w := u.now(); w {
	case Loading:
		return "The drive loads a tape."
	case Ejecting:
		return "The drive ejects a tape."
	case Formatting:
		return "The drive formats a tape."
	case Erasing:
		return "The drive erases a tape."
	case Writing:
		return "The drive still writes what waits in the spool."
	case Marking:
		return "The drive writes into the chip of a tape."
	case Unmounting: // from the mount to the end of the unmount
		return "A tape is mounted."
	default:
		return fmt.Sprintf("The drive is busy (%s).", w)
	}
}

// safe returns why the computer has to stay on because of what is in its drives and spools. What the
// drive cannot say is a reason too.
func safe(ctx context.Context, drives []*offered) error {
	for _, d := range drives {
		if s, ok := d.Drive.(interface{ Left() (int64, error) }); ok {
			switch left, err := s.Left(); {
			case err != nil:
				return refusal(fmt.Sprintf("Nobody can say whether files wait in the spool: %v.", err))
			case left > 0:
				return refusal("Files wait in the spool that are not on a tape yet.")
			}
		}
		switch status, err := d.Status(ctx); {
		case err != nil:
			return refusal(fmt.Sprintf("The drive does not say what it does: %v.", err))
		case !status.Calibrating.IsZero():
			return refusal("The drive measures a new tape, which must not be interrupted.")
		case status.State == tape.StateMoving:
			return refusal("The drive loads or ejects a tape.")
		case status.State == tape.StateCleaning:
			return refusal("A cleaning cartridge is at work in the drive.")
		}
	}
	return nil
}

// stillOn gives up: the computer was asked to switch itself off some minutes ago, and this still runs.
func (a *Agent) stillOn() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.power.off || a.stopping {
		return
	}
	a.power = power{failed: a.release(), failedAt: time.Now().Round(0)}
	a.o.Log.Error("the computer was to be switched off and is still on, so its drives work again", "reason", a.power.failed)
	a.touch()
}

// release takes the request back, and returns what is wrong with a computer that is still on. It
// needs mu.
func (a *Agent) release() string {
	switch taken, err := a.o.Power.Release(); {
	case err != nil:
		return fmt.Sprintf("The request to switch off cannot be taken back: %v.", err)
	case taken:
		return "The computer has taken the request, and is still on. Its log says why: journalctl -u tapeshelf-poweroff.service"
	default:
		return "Nothing on the computer has taken the request. Look whether tapeshelf-poweroff.path runs there, and whether it watches the folder that the drive agent has: systemctl status tapeshelf-poweroff.path"
	}
}

// decided returns when nobody finds out any more whether the computer can be switched off. It needs
// mu, and gives it back meanwhile.
func (a *Agent) decided(ctx context.Context) error {
	for a.power.deciding {
		changed := a.changed
		a.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		a.mu.Lock()
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if a.power.off {
		return fmt.Errorf("the computer is being switched off: %w", tape.ErrDriveGone)
	}
	return nil
}

// powerState is for the list of the drives. It needs mu.
func (a *Agent) powerState() *PowerState {
	if a.o.Power == nil {
		return nil
	}
	s := &PowerState{Off: a.power.off, Failed: a.power.failed, FailedAt: a.power.failedAt}
	if err := a.o.Power.Usable(); err != nil {
		s.Broken = err.Error()
	}
	return s
}

// PowerFolder is a PowerSwitch for an Agent in a container, which has no power over the computer: it
// is a folder of the computer, into which the Agent puts a request. A path unit of systemd sees it
// there and switches the computer off; see systemd/ in the repository.
type PowerFolder string

// The names in the folder. The units have the first one.
const (
	powerRequest = "request"
	powerUnready = "request.new"
)

// Usable implements PowerSwitch. It never makes the folder: one that is missing is not mounted, and
// then nobody would see the request.
func (f PowerFolder) Usable() error {
	info, err := os.Stat(string(f))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("the folder %s is missing: mount one of the computer there, see compose.agent.yml", string(f))
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is no folder", string(f))
	}
	if err := unix.Access(string(f), unix.W_OK|unix.X_OK); err != nil {
		return fmt.Errorf("the folder %s cannot be written: %w", string(f), err)
	}
	return nil
}

// Press implements PowerSwitch. The request appears in one step, so nobody sees a half of it. Its
// text is for people: nothing reads it.
func (f PowerFolder) Press() error {
	if err := f.Usable(); err != nil {
		return err
	}
	unready := filepath.Join(string(f), powerUnready)
	text := "tapeshelf has asked at " + time.Now().UTC().Format(time.RFC3339) + " to switch this computer off.\n"
	err := os.WriteFile(unready, []byte(text), 0o600)
	if err == nil {
		err = os.Rename(unready, filepath.Join(string(f), powerRequest))
	}
	if err != nil {
		_ = os.Remove(unready)
		return fmt.Errorf("the request to switch off cannot be written: %w", err)
	}
	return nil
}

// Release implements PowerSwitch.
func (f PowerFolder) Release() (taken bool, err error) {
	switch err := os.Remove(filepath.Join(string(f), powerRequest)); {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	default:
		return false, err
	}
}
