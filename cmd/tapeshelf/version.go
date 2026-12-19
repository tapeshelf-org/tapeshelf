package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/ltfs"
)

// version is set by the image build. Other builds know their git commit.
var version string

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return strings.Trim(info.Main.Version, "()")
	}
	return "unknown"
}

// ltfsVersion gives up on a program that hangs, because the server waits for it
// when it starts.
func ltfsVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return ltfs.Version(ctx)
}

func printVersion(ctx context.Context, out io.Writer) error {
	installed, err := ltfsVersion(ctx)
	switch {
	case errors.Is(err, ltfs.ErrNotInstalled):
		installed = "not installed"
	case err != nil:
		installed = "unknown: " + err.Error()
	}
	_, err = fmt.Fprintf(out, "tapeshelf %s\nLTFS %s\n", buildVersion(), installed)
	return err
}
