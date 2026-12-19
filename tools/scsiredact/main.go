// Command scsiredact removes serial numbers, names and bar codes from recorded
// SCSI commands, so that they can become test fixtures:
//
//	go run ./tools/scsiredact <directory with recorded files> <new directory>
//
// Set "source" in the new files and read them before you commit them.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: scsiredact <directory with recorded files> <new directory>")
		os.Exit(2)
	}
	n, err := redact(os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "scsiredact:", err)
		os.Exit(1)
	}
	fmt.Printf("%d files written to %s\n", n, os.Args[2])
}

// redact writes a redacted copy of every recorded file in from to the new
// directory to.
func redact(from, to string) (int, error) {
	files, err := filepath.Glob(filepath.Join(from, "*.json"))
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 0, fmt.Errorf("no recorded files (*.json) in %s", from)
	}
	if err := os.Mkdir(to, 0o755); errors.Is(err, fs.ErrExist) {
		return 0, fmt.Errorf("%s exists already", to)
	} else if err != nil {
		return 0, err
	}
	for _, file := range files {
		x, err := scsi.ReadExchange(file)
		if err != nil {
			return 0, err
		}
		if err := scsi.WriteExchange(filepath.Join(to, filepath.Base(file)), scsi.Redact(x)); err != nil {
			return 0, err
		}
	}
	return len(files), nil
}
