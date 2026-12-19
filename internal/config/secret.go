package config

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
)

// Secret is a string that cannot be printed, logged or serialised by accident.
// Only Reveal returns it.
type Secret struct {
	// A function, because fmt prints the unexported fields of a struct without
	// asking any method of their types.
	reveal func() string
}

const redacted = "[redacted]"

// NewSecret returns a Secret that holds value.
func NewSecret(value string) Secret {
	if value == "" {
		return Secret{}
	}
	return Secret{func() string { return value }}
}

// IsSet says whether there is a secret.
func (s Secret) IsSet() bool { return s.reveal != nil }

// Reveal returns the secret, or "" if there is none. Pass it only to the
// service that needs it.
func (s Secret) Reveal() string {
	if s.reveal == nil {
		return ""
	}
	return s.reveal()
}

// Format hides the secret from every fmt verb.
func (s Secret) Format(f fmt.State, _ rune) { io.WriteString(f, redacted) }

// LogValue hides the secret from log/slog.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText makes encoding/json and other encoders fail. A placeholder could
// end up in storage and be taken for the secret later.
func (s Secret) MarshalText() ([]byte, error) {
	return nil, errors.New("a secret cannot be serialised")
}
