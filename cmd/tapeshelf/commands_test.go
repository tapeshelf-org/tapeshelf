package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	print := func() string {
		var out strings.Builder
		if err := command([]string{"version"}, nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got, want := print(), "tapeshelf "+buildVersion()+"\nLTFS not installed\n"; got != want {
		t.Errorf("without LTFS it prints %q, want %q", got, want)
	}
	fake := "#!/bin/sh\necho 'LTFS version 2.4.9.0 (Prelim).'\n"
	if err := os.WriteFile(filepath.Join(dir, "ltfs"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := print(), "tapeshelf "+buildVersion()+"\nLTFS 2.4.9.0\n"; got != want {
		t.Errorf("with LTFS it prints %q, want %q", got, want)
	}
}

func TestUnknownCommandDoesNotStartTheServer(t *testing.T) {
	err := command([]string{"versoin"}, nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("command = %v, want the usage", err)
	}
}

func TestHealthcheck(t *testing.T) {
	dir := t.TempDir()
	var stopped []string
	runUntilSIGTERM(t, environment("127.0.0.1:0", dir), func(addr string) {
		stopped = environment(addr, dir)
		// A proxy must not get the request.
		t.Setenv("HTTP_PROXY", "http://192.0.2.1:1")
		if err := command([]string{"healthcheck"}, stopped, io.Discard, io.Discard); err != nil {
			t.Errorf("healthcheck of a running server = %v", err)
		}
	})
	if err := healthcheck(stopped); err == nil {
		t.Error("healthcheck of a stopped server = nil, want an error")
	}
}

func TestLocalAddress(t *testing.T) {
	for listen, want := range map[string]string{
		":8420":            "127.0.0.1:8420",
		"0.0.0.0:8420":     "127.0.0.1:8420",
		"[::]:8420":        "[::1]:8420",
		"192.168.1.5:8420": "192.168.1.5:8420",
		"nas.lan:8420":     "nas.lan:8420",
	} {
		if got := localAddress(listen); got != want {
			t.Errorf("localAddress(%q) = %q, want %q", listen, got, want)
		}
	}
}

func TestLabCommand(t *testing.T) {
	var out strings.Builder
	data := t.TempDir()
	t.Setenv("TMPDIR", t.TempDir())
	environ := []string{"TAPESHELF_DATA_DIR=" + data}
	if err := command([]string{"lab", "probe", "--dir", filepath.Join(t.TempDir(), "trial")}, environ, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	reports, err := filepath.Glob(filepath.Join(data, "lab/*-probe/report.json"))
	if err != nil || len(reports) != 1 {
		t.Errorf("reports = %q, %v", reports, err)
	}
	if strings.Contains(out.String(), "Stopping") {
		t.Errorf("the command says that it was interrupted:\n%s", &out)
	}
	if err := command([]string{"lab", "fly"}, environ, &out, io.Discard); err == nil {
		t.Error("lab fly = nil, want an error")
	}
}
