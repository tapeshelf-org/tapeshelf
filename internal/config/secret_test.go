package config

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestSecretIsNeverPrintedOrSerialised(t *testing.T) {
	c := mustParse(t,
		"TAPESHELF_NTFY_TOKEN_FILE="+secretFileWith(t, "hunter2"),
		"TAPESHELF_SMTP_PASSWORD_FILE="+secretFileWith(t, "hunter2"),
		"TAPESHELF_NOTIFY_URLS=gotify://host/hunter2")
	if c.Secrets.NtfyToken.Reveal() != "hunter2" || c.Secrets.NotifyURLs[0].Reveal() != "gotify://host/hunter2" {
		t.Fatal("the secrets were not read")
	}
	// fmt does not call methods on the value of an unexported field.
	hidden := struct{ s Secret }{c.Secrets.NtfyToken}

	var out strings.Builder
	for _, value := range []any{c, *c, c.Secrets, c.Secrets.NtfyToken, &c.Secrets.NtfyToken, c.Secrets.NotifyURLs, hidden} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			fmt.Fprintf(&out, verb+"\n", value)
		}
		for _, handler := range []slog.Handler{slog.NewTextHandler(&out, nil), slog.NewJSONHandler(&out, nil)} {
			slog.New(handler).Info("test", "value", value)
		}
	}
	for _, secret := range []string{"hunter2", fmt.Sprintf("%x", "hunter2")} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("the output contains the secret as %s:\n%s", secret, out.String())
		}
	}

	for _, value := range []any{c, c.Secrets, c.Secrets.NtfyToken, c.Secrets.NotifyURLs} {
		if content, err := json.Marshal(value); err == nil {
			t.Errorf("json.Marshal(%T) = %s, want an error", value, content)
		}
	}
	if content, err := xml.Marshal(c.Secrets.NtfyToken); err == nil {
		t.Errorf("xml.Marshal = %s, want an error", content)
	}

	settings, err := json.Marshal(c.settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"hunter2", "token", "password", "redacted"} {
		if strings.Contains(string(settings), word) {
			t.Errorf("the JSON form of the settings contains %q: %s", word, settings)
		}
	}
}

func TestEmptySecret(t *testing.T) {
	for _, s := range []Secret{{}, NewSecret("")} {
		if s.IsSet() || s.Reveal() != "" {
			t.Errorf("IsSet = %t, Reveal = %q, want no secret", s.IsSet(), s.Reveal())
		}
	}
}
