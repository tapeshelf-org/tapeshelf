// Package config reads the TAPESHELF_* environment variables and says where
// every value comes from: the environment, the user interface or a default.
//
// All variables are declared in fields.go, each with its default and its check.
// "Configuration" in AGENTS.md explains how to add one.
package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

// prefix starts the name of every variable that belongs to tapeshelf.
const prefix = "TAPESHELF_"

// Config holds what the environment says about this process, with defaults for
// the rest. It does not change after Load.
type Config struct {
	// Listen is the TCP address of the HTTP server, as host:port.
	Listen Setting[string]
	// DataDir holds the catalog and the previews.
	DataDir Setting[string]
	// StorageDir is the root of everything that can be archived.
	StorageDir Setting[string]
	// StagingDir has room for data on its way to a tape.
	StagingDir Setting[string]
	// PreviewWorkers is how many previews are made at the same time.
	PreviewWorkers Setting[int]
	// DriveDevice is the SCSI generic device of the tape drive, AnyDrive, or empty,
	// which means that no real drive is touched. It is not used with Dev or Demo.
	DriveDevice Setting[string]
	// Hosts are names, separated by commas, under which an instance without sign-in
	// may be opened. The package access says why it must know them.
	Hosts Setting[string]
	// Dev turns on the pages and tools for developers.
	Dev Setting[bool]
	// Demo serves sample data in place of everything that is real.
	Demo Setting[bool]
	// DevDriveDir holds the simulated drive and its tapes. It is used only with Dev.
	DevDriveDir Setting[string]
	// DevDriveGeneration is the generation of the simulated drive, such as 9 for LTO-9.
	DevDriveGeneration Setting[int]

	// Secrets is separate from Settings, so that nothing that returns or stores
	// settings can include a secret.
	Secrets Secrets

	// settings lacks the values that were changed in the user interface. It is
	// private so that nobody reads it by mistake: the settings package adds them.
	settings Settings
}

// Secrets holds the credentials for the notification channels.
type Secrets struct {
	NtfyToken    Secret
	SMTPPassword Secret
	// NotifyURLs are the complete shoutrrr URLs. Settings shows only which
	// services they are for.
	NotifyURLs []Secret
}

// Load builds the configuration from environment entries of the form
// "NAME=value", as os.Environ returns them. An empty variable counts as unset.
//
// The error names every variable that is wrong or unknown. It never contains a
// value, because that could be a secret, also one in the wrong variable.
func Load(environ []string) (*Config, error) {
	c, problems := parse(environ)
	alreadyWrong := slices.ContainsFunc(problems, func(err error) bool {
		return strings.HasPrefix(err.Error(), c.DataDir.EnvVar+" ")
	})
	if info, err := os.Stat(c.DataDir.Value); !alreadyWrong && (err != nil || !info.IsDir()) {
		problems = append(problems, fmt.Errorf(
			"%s must be an existing directory, and %s is not one; in a container, mount a volume there",
			c.DataDir.EnvVar, c.DataDir.Value))
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("the configuration has problems:\n%w", errors.Join(problems...))
	}
	return c, nil
}

// parse does everything that Load does except for looking at the data
// directory. A field with a problem keeps its default.
func parse(environ []string) (*Config, []error) {
	env := map[string]string{}
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, prefix) {
			env[name] = strings.TrimSpace(value)
		}
	}

	c := &Config{}
	var problems []error
	known := map[string]bool{}
	load := func(fields []field) {
		for _, f := range fields {
			for _, name := range f.envVars {
				known[name] = true
			}
			if err := f.load(env); err != nil {
				problems = append(problems, err)
			}
		}
	}
	load(c.processFields())
	load(c.devFields())
	load(c.settingsFields())

	for _, name := range slices.Sorted(maps.Keys(env)) {
		if known[name] {
			continue
		}
		hint := ""
		if known[name+"_FILE"] {
			hint = "; put the secret into a file and name the file in " + name + "_FILE"
		}
		problems = append(problems, fmt.Errorf("%s is not a variable that tapeshelf knows%s", name, hint))
	}
	return c, problems
}

// Variables returns the names of all environment variables that Load accepts.
func Variables() []string {
	c := &Config{}
	var names []string
	for _, f := range slices.Concat(c.processFields(), c.devFields(), c.settingsFields()) {
		names = append(names, f.envVars...)
	}
	return names
}
