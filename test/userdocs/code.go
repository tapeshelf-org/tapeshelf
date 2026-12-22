// Package userdocs has the checks of the docs for users in docs/user, and reads the
// commands out of them for the tests that run these.
package userdocs

import (
	"os"
	"strings"
)

// Commands returns the blocks of code of a Markdown file that are marked with sh, in their
// order. Each ends with a line feed.
func Commands(path string) ([]string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var blocks []string
	inside := false
	for line := range strings.Lines(string(content)) {
		switch strings.TrimSpace(line) {
		case "```sh":
			inside = true
			blocks = append(blocks, "")
			continue
		case "```":
			inside = false
		}
		if inside {
			blocks[len(blocks)-1] += line
		}
	}
	return blocks, nil
}
