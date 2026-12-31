package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test/image compares the texts in the image with the modules of the binary in it.
func TestTheTextsOfTheProgram(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "doc")
	if err := run([]string{"v1.2.3", "../../cmd/tapeshelf", dir}); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		text, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	texts := read("THIRD-PARTY.txt")
	for _, want := range []string{
		"\nGo go1.", "Copyright 2009 The Go Authors",
		"Copyright (c) 2019 Containrrr", "Fatih Arslan", // both in shoutrrr
		"/paho.golang v0.23.0: edl-v10\n", "zstd/internal/xxhash/LICENSE.txt\n", "modernc.org/libc v1.80.1: LICENSE-3RD-PARTY.md\n",
		"\nEmbedded files: Inter-LICENSE.txt\n", "\nEmbedded files: JetBrainsMono-LICENSE.txt\n",
		"\nEmbedded files: sortable-LICENSE.txt\n", "\nEmbedded files: htmax-LICENSE.txt\n",
	} {
		if !strings.Contains(texts, want) {
			t.Errorf("THIRD-PARTY.txt has no %q", want)
		}
	}
	for _, no := range []string{"chromedp", "snappy/LICENSE"} { // only for tests, and not compiled
		if strings.Contains(texts, no) {
			t.Errorf("THIRD-PARTY.txt has %q", no)
		}
	}
	if text := read("SOURCE.txt"); !strings.Contains(text, "tapeshelf:v1.2.3-sources") {
		t.Errorf("SOURCE.txt = %s", text)
	}
}

func TestAModuleWithoutALicence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var p goPackage
	p.Dir = filepath.Join(dir, "sub")
	p.Module = &struct {
		Path, Version, Dir string
		Main               bool
	}{Path: "example.org/m", Version: "v1.0.0", Dir: dir}
	// A licence for a part of the module is not enough, and neither is a list of authors.
	for _, file := range []string{"sub/LICENSE", "AUTHORS"} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("text"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err := moduleTexts(p, func(string, string, string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "example.org/m v1.0.0 has no licence file") {
		t.Errorf("err = %v", err)
	}
}
