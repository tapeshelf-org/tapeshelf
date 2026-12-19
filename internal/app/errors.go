package app

import (
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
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
	if locked, ok := errors.AsType[*config.LockedError](err); ok {
		f := fault.New(fault.LockedByEnv, "%s", locked.Error())
		f.Details = map[string]any{"field": locked.Field, "env_var": locked.EnvVar}
		return f
	}
	if invalid, ok := errors.AsType[*config.InvalidError](err); ok {
		return fault.Invalid(invalid.Field, invalid.Reason)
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

var tapeErrors = []struct {
	err     error
	code    fault.Code
	message string
}{
	{tape.ErrDriveGone, fault.NoDrive, "The tape drive does not answer. Check that it is switched on and connected."},
	{tape.ErrBusy, fault.DriveBusy, "The tape drive is busy."},
	{tape.ErrWrongTape, fault.WrongTape, "Another tape than the expected one is in the drive."},
	{tape.ErrNotBlank, fault.TapeNotBlank, "The tape in the drive is not blank."},
}
