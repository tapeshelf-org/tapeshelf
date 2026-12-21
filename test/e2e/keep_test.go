package e2e

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// keepVariable names a directory in which every scenario that runs keeps what it leaves: the data
// of the last process, the NAS and the shelf with the tapes, in a directory with the name of the
// test. A real server can then run on it, as "Scenarios" in AGENTS.md says; `make screenshots-year`
// does that with TestAYear. Without the variable, everything goes into temporary directories.
const keepVariable = "TAPESHELF_E2E_KEEP"

// envFile is the file in the directory of a kept scenario with the variables of a server on it.
const envFile = "tapeshelf.env"

// keepRoot is the value of keepVariable, read once, because scenarios run in parallel.
var keepRoot = os.Getenv(keepVariable)

// scenarioDir returns the directory of a scenario, and whether it stays after the test. A kept one is
// emptied first, so that the files of an earlier run do not mix with these. keep overrides
// keepVariable.
func scenarioDir(t *testing.T, keep string) (dir string, kept bool) {
	t.Helper()
	keep = cmp.Or(keep, keepRoot)
	if keep == "" {
		return t.TempDir(), false
	}
	dir, err := filepath.Abs(filepath.Join(keep, filepath.FromSlash(t.Name())))
	if err == nil {
		err = os.RemoveAll(dir)
	}
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir, true
}

// keep writes the variables for a server on what the scenario has left. It runs when the last
// process has stopped, also after a failure, which the files may help to understand.
func (s *scenario) keep() {
	if s.kept == "" {
		return
	}
	p := s.process
	vars := []string{
		"TAPESHELF_DATA_DIR=" + filepath.Join(p.dir, "data"),
		"TAPESHELF_STAGING_DIR=" + filepath.Join(p.dir, "staging"),
		"TAPESHELF_BACKUP_DIR=" + cmp.Or(s.backupDir, filepath.Join(p.dir, "backup")),
		"TAPESHELF_STORAGE_DIR=" + s.nas.root,
		"TAPESHELF_DEV=1",
		"TAPESHELF_DEV_DRIVE_DIR=" + filepath.Join(s.kept, "shelf"),
		fmt.Sprint("TAPESHELF_DEV_DRIVE_GENERATION=", int(s.generation)),
	}
	vars = append(vars, s.env...)
	content := "# The variables of a server on what " + s.t.Name() + " has left. See \"Scenarios\" in AGENTS.md.\n" +
		strings.Join(vars, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(s.kept, envFile), []byte(content), 0o644); err != nil {
		s.t.Error(err)
		return
	}
	s.t.Logf("kept in %s", s.kept)
}

// A kept scenario leaves what a server needs, and the simulated drive of the program is the one
// of the scenario, with its tape.
func TestKeep(t *testing.T) {
	keep := t.TempDir()
	play(t, setup{keep: keep}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		s.collect("Games", collection.Archive, "games")
		s.scan()
		s.insert(s.blank())
	})
	content, err := os.ReadFile(filepath.Join(keep, "TestKeep", envFile))
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for line := range strings.Lines(string(content)) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(name, "#") {
			vars[name] = value
		}
	}
	if _, err := os.Stat(filepath.Join(vars["TAPESHELF_STORAGE_DIR"], "games")); err != nil || vars["TAPESHELF_DEV"] != "1" {
		t.Errorf("the NAS is not there: %v, %q", err, content)
	}
	st := storetest.Open(t, vars["TAPESHELF_DATA_DIR"])
	if all, err := st.Read().ListCollections(t.Context()); err != nil || len(all) != 1 || all[0].Collection.Name != "Games" {
		t.Errorf("the catalog has %+v, %v", all, err)
	}
	sim, err := simulator.OpenWith(vars["TAPESHELF_DEV_DRIVE_DIR"], 5)
	if err != nil {
		t.Fatal(err)
	}
	if found, _ := sim.Find(t.Context()); len(found) != 1 || found[0].Info().Serial != simulator.Serial {
		t.Errorf("the program finds the drives %v", found)
	}
	if state := sim.State(); len(state.Tapes) != 1 || state.Tapes[0].Drive != simulator.Serial {
		t.Errorf("the tape is not in the drive: %+v", state)
	}
}
