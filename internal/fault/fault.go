// Package fault is the error for everything that the user or a script can
// understand or act on. Any package may return one. The API sends it as JSON,
// and the user interface shows its message in the place of a fragment.
//
// Every other error is a defect or a failure of the machine. The caller learns
// only that something went wrong, and the log has the rest.
package fault

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
)

// Code says to a program what went wrong. Codes are part of the API, so never
// rename or remove one.
type Code string

const (
	BadRequest        Code = "bad_request"
	Unauthorized      Code = "unauthorized"
	ForbiddenScope    Code = "forbidden_scope"
	NotFound          Code = "not_found"
	MethodNotAllowed  Code = "method_not_allowed"
	Conflict          Code = "conflict"
	LockedByEnv       Code = "locked_by_env"
	KindImmutable     Code = "kind_immutable"
	WrongTape         Code = "wrong_tape"
	TapeNotBlank      Code = "tape_not_blank"
	DriveBusy         Code = "drive_busy"
	NoDrive           Code = "no_drive"
	SourceUnreachable Code = "source_unreachable"
	SetupIncomplete   Code = "setup_incomplete"
	ConfirmRequired   Code = "confirm_required"
	// UpgradeRequired is for a computer with a drive whose request has no upgrade, or another
	// number of the protocol, see docs/drive-agent.md.
	UpgradeRequired Code = "upgrade_required"
	// The codes for the Idempotency-Key header, see the package idempotency.
	RequestInProgress Code = "request_in_progress"
	KeyReused         Code = "idempotency_key_reused"
	AnswerUnavailable Code = "answer_unavailable"
	// Internal is for errors that are no fault. app.Explain uses it.
	Internal Code = "internal"
)

// statuses has the HTTP status of every code.
var statuses = map[Code]int{
	BadRequest:        http.StatusBadRequest,
	Unauthorized:      http.StatusUnauthorized,
	ForbiddenScope:    http.StatusForbidden,
	NotFound:          http.StatusNotFound,
	MethodNotAllowed:  http.StatusMethodNotAllowed,
	Conflict:          http.StatusConflict,
	LockedByEnv:       http.StatusConflict,
	KindImmutable:     http.StatusConflict,
	WrongTape:         http.StatusConflict,
	TapeNotBlank:      http.StatusConflict,
	DriveBusy:         http.StatusConflict,
	NoDrive:           http.StatusConflict,
	SourceUnreachable: http.StatusServiceUnavailable,
	SetupIncomplete:   http.StatusConflict,
	ConfirmRequired:   http.StatusBadRequest,
	UpgradeRequired:   http.StatusUpgradeRequired,
	RequestInProgress: http.StatusConflict,
	KeyReused:         http.StatusUnprocessableEntity,
	AnswerUnavailable: http.StatusConflict,
	Internal:          http.StatusInternalServerError,
}

// Status is the HTTP status that goes with the code.
func (c Code) Status() int { return statuses[c] }

// Codes returns all codes in alphabetical order.
func Codes() []Code { return slices.Sorted(maps.Keys(statuses)) }

// Error is an error that may be shown to the user.
type Error struct {
	Code Code
	// Message is a complete sentence for the user.
	Message string
	// Details are for programs, such as the field that is wrong. The names are in
	// snake_case. Both Message and Details go to the client, so they never hold a
	// secret, an internal path or the text of another error.
	Details map[string]any
	// Cause is the error behind it, if any. It goes only to the log.
	Cause error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s (%v)", e.Message, e.Cause)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

// New returns an error whose message is formatted as by fmt.Sprintf:
//
//	fault.New(fault.NotFound, "There is no tape %s.", id)
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Invalid means that a field of the request has a value that is not acceptable.
// reason continues a sentence that starts with the field:
//
//	fault.Invalid("copies", "must be 1, 2 or 3.")
func Invalid(field, reason string) *Error {
	return &Error{
		Code:    BadRequest,
		Message: field + " " + reason,
		Details: map[string]any{"field": field},
	}
}

// CheckVersion returns an error when a change is based on another version of a
// resource than the current one. Versions start at 1, so 0 means that the
// request has none.
//
// Read the current version in the WriteTx that stores the change, as "Detect a
// stale change" in AGENTS.md shows. Otherwise another change can come between.
func CheckVersion(current, given int64) error {
	switch given {
	case current:
		return nil
	case 0:
		return Invalid("version", "is required. Send the version that you read.")
	}
	stale := New(Conflict, "This was changed in the meantime. Load it again and repeat the change.")
	stale.Details = map[string]any{"version": current}
	return stale
}
