// Package ltfs runs the LTFS programs.
package ltfs

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"time"
)

// ErrNotInstalled means that there is no ltfs program, as on a developer's
// machine.
var ErrNotInstalled = errors.New("LTFS is not installed")

// Version returns the version that the installed ltfs program reports, such as
// "2.4.9.0". It starts a process, so call it once and keep the result.
func Version(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "ltfs", "--version")
	// Do not wait for a process that ltfs left behind with its output open.
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "", ErrNotInstalled
	case ctx.Err() != nil:
		return "", fmt.Errorf("ltfs --version did not finish: %w", ctx.Err())
	case err != nil:
		return "", fmt.Errorf("ltfs --version: %w: %.200q", err, out)
	}
	return parseVersion(out)
}

// versionLine is followed by a similar line with the version of the LTFS format,
// and some releases add " (Prelim)" to the number.
var versionLine = regexp.MustCompile(`(?m)^(?:LTFS\w+ )?LTFS version (\d+(?:\.\d+)+)\b`)

func parseVersion(output []byte) (string, error) {
	m := versionLine.FindSubmatch(output)
	if m == nil {
		return "", fmt.Errorf("ltfs --version printed no version: %.200q", output)
	}
	return string(m[1]), nil
}
