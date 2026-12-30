package ltfs

import (
	"errors"
	"fmt"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The methods of this package return the errors of package tape where they fit,
// and these.
var (
	// ErrExited means that LTFS ended although nobody unmounted the tape.
	// Everything since the last Sync may be lost.
	ErrExited = errors.New("LTFS ended while the tape was mounted")
	// ErrIndexNotWritten means that LTFS could not write the index at the end. The
	// tape has the index of the last successful Sync, and it may need a repair.
	ErrIndexNotWritten = errors.New("LTFS did not write the index to the tape")
	// ErrNoEnd means that a write was cut off so that a partition has no
	// end-of-data mark. It is a tape.ErrNeedsRepair that only the mode FindEnd
	// repairs.
	ErrNoEnd = fmt.Errorf("the end of the data is not marked: %w", tape.ErrNeedsRepair)
)

// unknownStatus is the exit status of a program that a signal ended or that was
// started by another process.
const unknownStatus = -1

// Error says why an LTFS program failed. Use errors.Is to test for a cause.
type Error struct {
	Program string // "mkltfs", "ltfs" or "ltfsck"
	// Status is the exit status, or -1 if there is none. The status of ltfs is 0
	// after many failures.
	Status int
	// Messages are the error messages of the program, or its last lines if it
	// printed none.
	Messages []Message
	// Err is the cause: an error of this package or of package tape. It is nil for
	// a failure that this package does not know.
	Err error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Program)
	b.WriteString(" failed")
	if e.Status != unknownStatus {
		fmt.Fprintf(&b, " with exit status %d", e.Status)
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(strings.ReplaceAll(e.Err.Error(), "\n", ": "))
	}
	for i, m := range e.Messages {
		if i == 0 {
			b.WriteString(" [")
		} else {
			b.WriteString("; ")
		}
		b.WriteString(m.String())
		if i == len(e.Messages)-1 {
			b.WriteString("]")
		}
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// maxReported limits the messages in an Error. The log has all of them.
const maxReported = 8

// worthReporting picks the messages for an Error. The first errors name the
// cause and the last ones the result, so it leaves out the middle.
func worthReporting(messages []Message) []Message {
	var errs, all []Message
	for _, m := range messages {
		if m.Text == "" {
			continue
		}
		all = append(all, m)
		// The directory backend prints 30061E at every start.
		if m.isError() && m.ID != "30061E" {
			errs = append(errs, m)
		}
	}
	if len(errs) == 0 {
		return all[max(0, len(all)-3):]
	}
	if len(errs) > maxReported {
		errs = append(errs[:maxReported/2:maxReported/2], errs[len(errs)-maxReported/2:]...)
	}
	return errs
}

// indexWritten reports whether LTFS unmounted the tape and wrote the index. The
// exit status does not tell: ltfs_fuse_umount in ltfs_fuse.c ignores errors.
func indexWritten(messages []Message) bool {
	return has(messages, "11034I") && !has(messages, "11033E")
}

// classify finds the cause of a failure in the error messages. It returns nil if
// it does not know the cause.
//
// The codes are in libltfs/ltfs_error.h (1000 and up) and libltfs/tape_ops.h
// (20000 and up).
func classify(messages []Message) error {
	var codes []int
	for _, m := range messages {
		if m.isError() {
			codes = append(codes, m.code())
		}
	}
	code := func(match func(int) bool) bool {
		for _, c := range codes {
			if c != 0 && match(c) {
				return true
			}
		}
		return false
	}
	is := func(wanted ...int) func(int) bool {
		return func(c int) bool {
			for _, w := range wanted {
				if c == w {
					return true
				}
			}
			return false
		}
	}
	between := func(first, last int) func(int) bool {
		return func(c int) bool { return first <= c && c <= last }
	}

	switch {
	case openedByOthers(messages):
		return tape.ErrInUse
	case code(is(21710, 21719)): // busy, reservation conflict
		return tape.ErrBusy
	case has(messages, "10004E", "15009E", "16011E"), code(is(20403, 20603, 21711, 21720, 21723)):
		// Cannot open the device; no connection; reset or switched on; unopenable;
		// connection lost; switched on while it was in use.
		return tape.ErrDriveGone
	case has(messages, "12016E"), code(is(1008, 20209)):
		return tape.ErrNoTape
	case has(messages, "15047E"):
		return tape.ErrNotBlank
	case has(messages, "11095E"), code(is(1125)), code(between(20700, 20703)):
		return tape.ErrWriteProtected
	case has(messages, "11298E"), code(is(1016, 1194, 20303)):
		return tape.ErrGeneration
	case has(messages, "17146E"), code(is(1034)):
		return ErrNoEnd
	// Before the damaged tape, because a missing end of an index is read as one.
	case has(messages, "11220E", "16021E", "16087E"):
		return tape.ErrNeedsRepair
	case code(is(1126, 1205)), code(between(20300, 20399)),
		// The drive refused a block or an index without a better reason.
		has(messages, "12045E"):
		return tape.ErrMedia
	case code(is(1051, 1124)):
		return tape.ErrNoSpace
	case has(messages, "17168E", "11009E"), code(is(1011, 1012)):
		return tape.ErrNoVolume
	case code(is(1014, 1015, 1053)):
		return tape.ErrNeedsRepair
	}
	return nil
}

// openedByOthers reports whether LTFS could not open the device because another program has it
// open. It has done nothing then. Its error messages are the same as for a drive that is gone;
// only this one, which is no error to LTFS, has the number of the system: EBUSY, which is 16 on
// Linux, where LTFS runs. See _raw_open in tape_drivers/linux/sg/sg_tape.c.
func openedByOthers(messages []Message) bool {
	for _, m := range messages {
		if m.ID == "30210I" && strings.HasSuffix(strings.TrimSpace(m.Text), "(16).") {
			return true
		}
	}
	return false
}

// join is errors.Join that returns a single error as it is.
func join(errs ...error) error {
	var kept []error
	for _, err := range errs {
		if err != nil {
			kept = append(kept, err)
		}
	}
	if len(kept) == 1 {
		return kept[0]
	}
	return errors.Join(kept...)
}
