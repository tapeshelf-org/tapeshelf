package scsi

import (
	"errors"
	"fmt"
	"strings"
)

// The kinds of failure. Match them with errors.Is; errors.As with *Error gives
// the details.
var (
	// Reaching the device.
	ErrUnsupported = errors.New("SCSI commands work only on Linux")
	ErrNoDevice    = errors.New("the device does not exist or is gone")
	ErrNotSG       = errors.New("not a SCSI generic device (/dev/sg*)")
	ErrPermission  = errors.New("no permission for the device; in a container, check devices and device_cgroup_rules")
	ErrBusy        = errors.New("the device is in use, by LTFS or by another program")
	ErrReserved    = errors.New("the drive is reserved by another host")
	ErrTimeout     = errors.New("the drive did not answer in time")
	ErrTransport   = errors.New("the command did not get through to the drive or back")

	// The drive answered that it is not ready.
	ErrNotReady          = errors.New("the drive is not ready")
	ErrNoMedium          = errors.New("no tape in the drive")
	ErrBecomingReady     = errors.New("the drive is still starting or loading the tape")
	ErrNotLoaded         = errors.New("a tape is in the drive but not loaded")
	ErrCleaningCartridge = errors.New("a cleaning cartridge is in the drive")
	// ErrMoving is not an ErrNotReady: the tape is loaded, and the drive has not come to the end
	// of a movement that somebody else has begun. The command was not carried out.
	ErrMoving = errors.New("the drive is still moving the tape")

	// News that the drive attached to this command, which it did not carry out.
	// The same command can be sent again.
	ErrUnitAttention = errors.New("the drive reports a change since the last command")
	ErrMediumChanged = errors.New("the tape may have been changed")
	ErrReset         = errors.New("the drive was reset or switched on")
	ErrDeferred      = errors.New("an earlier command failed after it was reported as good; data written before may be lost")

	// The drive refused or failed.
	ErrIllegalRequest  = errors.New("the drive does not support this request")
	ErrCartridgeMemory = errors.New("the cartridge memory cannot be accessed")
	ErrMedium          = errors.New("the tape has a medium error")
	ErrIncompatible    = errors.New("the drive cannot use this kind of cartridge")
	ErrHardware        = errors.New("the drive has a hardware error")
	ErrWriteProtected  = errors.New("the tape is write-protected")
	ErrFailed          = errors.New("the command failed")

	// What ReadBlock found instead of a block.
	ErrFilemark  = errors.New("a file mark is here")
	ErrEndOfData = errors.New("nothing is written from here on")

	// The answer makes no sense or is not complete.
	ErrMalformed = errors.New("the drive returned malformed data")

	// Refusals of WriteLabel, before anything is written, and its check after.
	ErrReadOnly       = errors.New("the device was not opened for writing to the cartridge memory")
	ErrInvalidLabel   = errors.New("invalid label")
	ErrWrongCartridge = errors.New("another cartridge is in the drive")
	ErrNotStored      = errors.New("the cartridge memory does not contain what was written")
)

// Error is the failure of one command.
type Error struct {
	Op     string // "READ ATTRIBUTE", or "open /dev/sg1"
	Kind   error  // one of the Err variables
	Detail string // may be empty
	Sense  *Sense // nil if the drive sent none
	Err    error  // the cause in the operating system, or nil
}

func (e *Error) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %v", e.Op, e.Kind)
	if e.Detail != "" {
		fmt.Fprintf(&b, ": %s", e.Detail)
	}
	if e.Sense != nil {
		fmt.Fprintf(&b, " (sense %v)", *e.Sense)
	}
	if e.Err != nil {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	return b.String()
}

// Unwrap makes a more specific kind match the general one as well.
func (e *Error) Unwrap() []error {
	errs := []error{e.Kind}
	switch e.Kind {
	case ErrMediumChanged, ErrReset:
		errs = append(errs, ErrUnitAttention)
	case ErrNoMedium, ErrBecomingReady, ErrNotLoaded, ErrCleaningCartridge:
		errs = append(errs, ErrNotReady)
	}
	if e.Err != nil {
		errs = append(errs, e.Err)
	}
	return errs
}

func malformed(op, format string, args ...any) error {
	return &Error{Op: op, Kind: ErrMalformed, Detail: fmt.Sprintf(format, args...)}
}

// SCSI status codes ([HP5] "Status codes").
const (
	statusGood                = 0x00
	statusCheckCondition      = 0x02
	statusBusy                = 0x08
	statusReservationConflict = 0x18
	statusTaskSetFull         = 0x28
	statusTaskAborted         = 0x40
)

// check decides whether a command succeeded. Sense data comes first, because
// Linux may also set a host or driver status for a command that the drive
// itself answered.
func check(op string, r Response) error {
	if r.Status == statusCheckCondition {
		if s, ok := parseSense(r.Sense); ok {
			kind := s.kind()
			if kind == nil {
				return nil
			}
			return &Error{Op: op, Kind: kind, Sense: &s}
		}
	}
	if text, kind := hostError(r.Host); kind != nil {
		return &Error{Op: op, Kind: kind, Detail: text}
	}
	// The low four bits are the status; older kernels put a suggestion into the
	// others. 8 only says that there is sense data, and [SG] sets it even when
	// the status is good.
	switch d := r.Driver & 0x0F; d {
	case 0, 8:
	case 6:
		return &Error{Op: op, Kind: ErrTimeout, Detail: "driver status 06h"}
	default:
		return &Error{Op: op, Kind: ErrTransport, Detail: fmt.Sprintf("driver status %02Xh", d)}
	}
	switch r.Status {
	case statusGood:
		return nil
	case statusCheckCondition:
		return &Error{Op: op, Kind: ErrFailed, Detail: "CHECK CONDITION without usable sense data"}
	case statusBusy:
		return &Error{Op: op, Kind: ErrBusy, Detail: "status BUSY"}
	case statusTaskSetFull:
		return &Error{Op: op, Kind: ErrBusy, Detail: "status TASK SET FULL"}
	case statusReservationConflict:
		return &Error{Op: op, Kind: ErrReserved}
	case statusTaskAborted:
		return &Error{Op: op, Kind: ErrFailed, Detail: "status TASK ABORTED"}
	}
	return &Error{Op: op, Kind: ErrFailed, Detail: fmt.Sprintf("SCSI status %02Xh", r.Status)}
}

// hostError explains a host_status, the DID_* codes of Linux ([LTFS] lists them
// in linux/sg/sg_scsi_tape.h).
func hostError(h uint16) (text string, kind error) {
	switch h {
	case 0x00:
		return "", nil
	case 0x01:
		return "host status 01h (no connection)", ErrNoDevice
	case 0x02:
		return "host status 02h (bus busy)", ErrBusy
	case 0x03:
		return "host status 03h (timeout)", ErrTimeout
	case 0x04:
		return "host status 04h (bad target)", ErrNoDevice
	case 0x08:
		return "host status 08h (bus reset)", ErrTransport
	case 0x11:
		return "host status 11h (reservation conflict)", ErrReserved
	}
	return fmt.Sprintf("host status %02Xh", h), ErrTransport
}
