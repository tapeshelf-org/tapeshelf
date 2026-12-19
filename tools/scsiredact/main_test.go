package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

func TestRedact(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "new")
	x := scsi.Exchange{
		CDB:  []byte{0x12, 1, 0x80, 0, 252, 0},
		Data: append([]byte{1, 0x80, 0, 10}, "HU0000TEST"...),
	}
	if err := scsi.WriteExchange(filepath.Join(from, "0001-inquiry.json"), x); err != nil {
		t.Fatal(err)
	}

	if n, err := redact(from, to); n != 1 || err != nil {
		t.Fatalf("redact = %d, %v", n, err)
	}
	got, err := scsi.ReadExchange(filepath.Join(to, "0001-inquiry.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := append([]byte{1, 0x80, 0, 10}, "XXXXXXXXXX"...); !bytes.Equal(got.Data, want) {
		t.Errorf("data = %q, want %q", got.Data, want)
	}

	if _, err := redact(from, to); err == nil {
		t.Error("a second run into the same directory must fail")
	}
	if _, err := redact(t.TempDir(), filepath.Join(t.TempDir(), "new")); err == nil {
		t.Error("a directory without recorded files must be an error")
	}
}
