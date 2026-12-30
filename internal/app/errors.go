package app

import (
	"errors"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Explain returns what the user may know about an error: its code, which has an
// HTTP status, a message and details. The API and the user interface show every
// error through it.
//
// An error that nothing here recognises gets the code fault.Internal. Its text
// may have paths or secrets in it, so it is only in Cause, for the log.
func Explain(err error) *fault.Error {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f
	}
	// The errors of packages that do not use fault, because they are useful
	// without a user.
	if f := explainSettings(err); f != nil {
		return f
	}
	for _, t := range tapeErrors {
		if errors.Is(err, t.err) {
			f := fault.New(t.code, "%s", t.message)
			f.Cause = err
			return f
		}
	}
	return &fault.Error{Code: fault.Internal, Message: "Something went wrong. The server log says what, under this request id.", Cause: err}
}

// IsStale says whether an error means that somebody else has changed the thing since the
// caller read it. Such an error has the current version in its details; see
// fault.CheckVersion.
func IsStale(err error) bool {
	f := Explain(err)
	return f.Code == fault.Conflict && f.Details["version"] != nil
}

var tapeErrors = []struct {
	err     error
	code    fault.Code
	message string
}{
	{tape.ErrDriveGone, fault.NoDrive, "The tape drive does not answer. Check that it is switched on and connected."},
	{tape.ErrInUse, fault.DriveBusy, "Another program uses the tape drive, for example tapeshelf lab or a second tapeshelf. Wait until it is done, or end it, and try again."},
	{tape.ErrBusy, fault.DriveBusy, "The tape drive is busy."},
	{tape.ErrWrongTape, fault.WrongTape, "Another tape than the expected one is in the drive."},
	{tape.ErrNotBlank, fault.TapeNotBlank, "The tape in the drive is not blank."},
}
