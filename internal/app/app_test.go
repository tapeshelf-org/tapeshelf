package app

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func TestExplain(t *testing.T) {
	locked := &config.LockedError{Field: "notify.ntfy_url", EnvVar: "TAPESHELF_NTFY_URL"}
	tests := []struct {
		err     error
		code    fault.Code
		message string
		details map[string]any
	}{
		{fault.New(fault.NotFound, "There is no tape T099."), fault.NotFound, "There is no tape T099.", nil},
		{locked, fault.LockedByEnv, "notify.ntfy_url is set by TAPESHELF_NTFY_URL and cannot be changed here.",
			map[string]any{"field": "notify.ntfy_url", "env_var": "TAPESHELF_NTFY_URL"}},
		// settings.Update joins its errors.
		{errors.Join(&config.InvalidError{Field: "numbering.digits", Reason: "must be 3 or 4."}), fault.BadRequest,
			"numbering.digits must be 3 or 4.", map[string]any{"field": "numbering.digits"}},
		{tape.ErrBusy, fault.DriveBusy, "The tape drive is busy.", nil},
		{tape.ErrInUse, fault.DriveBusy, "Another program uses the tape drive, for example tapeshelf lab or a second tapeshelf. Wait until it is done, or end it, and try again.", nil},
		{tape.ErrDriveGone, fault.NoDrive, "The tape drive does not answer. Check that it is switched on and connected.", nil},
		{tape.ErrWrongTape, fault.WrongTape, "Another tape than the expected one is in the drive.", nil},
		{tape.ErrNotBlank, fault.TapeNotBlank, "The tape in the drive is not blank.", nil},
	}
	for _, tt := range tests {
		// The context that callers add is for the log.
		got := Explain(fmt.Errorf("open /dev/sg3: %w", tt.err))
		if got.Code != tt.code || got.Message != tt.message || !maps.Equal(got.Details, tt.details) {
			t.Errorf("Explain(%v) = %s %q %v, want %s %q %v", tt.err, got.Code, got.Message, got.Details, tt.code, tt.message, tt.details)
		}
	}
}

func TestExplainHidesUnknownErrors(t *testing.T) {
	err := errors.New("open /data/catalog.db: token ts_secret")
	got := Explain(err)
	if got.Code != fault.Internal || !errors.Is(got, err) {
		t.Errorf("Explain = %+v, want an internal error with its cause", got)
	}
	if strings.Contains(got.Message, "ts_secret") || got.Details != nil {
		t.Errorf("the client would see %q %v", got.Message, got.Details)
	}
}
