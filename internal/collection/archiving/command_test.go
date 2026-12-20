package archiving

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
)

// The command runs before the scan, so what it writes is in the snapshot.
func TestCommandBeforeSnapshot(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/a", 100)
		line := "echo dumping; printf dump > '" + r.path("docs/dump.sql") + "'; echo done >&2"
		r.docs(collection.SnapshotChanges{PreCommand: &line})
		r.insert(r.blank())
		id := r.queueSnapshot()
		r.finish(id)
		if all := r.snapshots(); len(all) != 1 || all[0].Files != 2 {
			t.Errorf("the catalog has %+v", all)
		}
		if !strings.Contains(r.lines(id), "The command before the snapshot is done after 0s.\n> dumping\n> done\n") {
			t.Errorf("the log is\n%s", r.lines(id))
		}

		// If it fails, the job stops, and runs it again when somebody says so.
		update := func(line string) {
			c := must(r.collections.Get(t.Context(), "docs"))
			must(r.collections.Update(t.Context(), "docs", c.Version, collection.Changes{Snapshot: &collection.SnapshotChanges{PreCommand: &line}}))
		}
		update("echo the database is locked; exit 3")
		id = r.queueSnapshot()
		r.until(id, "stopped")
		p := r.problem(id)
		if p.Kind != problem.CommandFailed || !strings.Contains(p.Message, "docs has failed with the exit code 3. Nothing was written.") {
			t.Errorf("the problem is %+v", p)
		}
		if !strings.Contains(r.lines(id), "> the database is locked\n") {
			t.Errorf("the log is\n%s", r.lines(id))
		}
		if all := r.snapshots(); len(all) != 1 {
			t.Errorf("the catalog has %+v", all)
		}
		update("true")
		r.answer(id, problem.Retry)
		r.until(id, "done")
		if all := r.snapshots(); len(all) != 2 {
			t.Errorf("the catalog has %+v", all)
		}
	})
}

func TestRun(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		line, want string
		err        string
	}{
		"both outputs":   {"echo one; echo two >&2; echo three", "one|two|three", ""},
		"a pipe":         {"echo one | tr o 0", "0ne", ""},
		"nothing":        {":", "", ""},
		"a failure":      {"echo why; exit 7", "why", "has failed with the exit code 7"},
		"killed":         {"kill -9 $$", "", "has failed: signal: killed"},
		"not there":      {"no-such-program-here", "no-such-program-here", "has failed with the exit code 127"},
		"control":        {`printf 'a\033[31mred\tb\r\n\n  \nlast\377'`, "a[31mred b|last\uFFFD", ""},
		"stdin is empty": {"cat; echo end", "end", ""},
		"directory":      {"pwd", "/", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			said, err := run(t.Context(), time.Minute, tt.line)
			if got := strings.Join(said, "|"); got != tt.want && !(name == "not there" && strings.Contains(got, tt.want)) {
				t.Errorf("it says %q, want %q", got, tt.want)
			}
			if err == nil && tt.err != "" || err != nil && err.Error() != tt.err {
				t.Errorf("the error is %v, want %q", err, tt.err)
			}
		})
	}
}

// The command learns nothing about tapeshelf, such as where its secrets are.
func TestEnvironmentOfCommand(t *testing.T) {
	t.Setenv("TAPESHELF_SECRET_FILE", "/run/secret")
	t.Setenv("TZ", "Europe/Warsaw")
	said, err := run(t.Context(), time.Minute, "env | cut -d= -f1")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range said {
		if !slices.Contains([]string{"PATH", "HOME", "LANG", "TZ", "PWD", "SHLVL", "_", "OLDPWD"}, name) && !strings.HasPrefix(name, "__CF") {
			t.Errorf("the command has the variable %s", name)
		}
	}
	if !slices.Contains(said, "TZ") {
		t.Errorf("it has only %q", said)
	}
}

// A command that writes without an end fills neither the memory nor the log.
func TestOutputOfCommandIsLimited(t *testing.T) {
	t.Parallel()
	said, err := run(t.Context(), time.Minute, "i=0; while [ $i -lt 20000 ]; do echo line $i; i=$((i+1)); done; head -c 3000000 /dev/zero | tr '\\0' x; echo; echo end")
	if err != nil {
		t.Fatal(err)
	}
	if len(said) > maxOutputLines+1 || said[len(said)-1] != "end" || !strings.Contains(said[0], "left out") {
		t.Errorf("it says %d lines: %q", len(said), said)
	}
	for _, line := range said {
		if len(line) > maxOutputLine+10 {
			t.Errorf("a line has %d bytes", len(line))
		}
	}
}

// What takes too long is killed, with everything that it has started, and so is what goes on in
// the background.
func TestCommandEndsWithItsGroup(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		line  string
		limit time.Duration
		err   string
	}{
		"too long":          {"sleep 1000 & echo $! > FILE; wait", time.Second, "has not ended within 1s, so it was killed"},
		"ignores a signal":  {"trap '' TERM; sleep 1000 & echo $! > FILE; while :; do sleep 1; done", time.Second, "has not ended within 1s, so it was killed"},
		"cancelled":         {"sleep 1000 & echo $! > FILE; wait", time.Minute, "has failed: signal: killed"},
		"in the background": {"sleep 1000 & echo $! > FILE", time.Minute, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "pid")
			job, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if name == "cancelled" {
				job, cancel = context.WithTimeout(job, time.Second)
				defer cancel()
			}
			_, err := run(job, tt.limit, strings.ReplaceAll(tt.line, "FILE", "'"+file+"'"))
			if err == nil && tt.err != "" || err != nil && err.Error() != tt.err {
				t.Errorf("the error is %v, want %q", err, tt.err)
			}
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
			if err != nil {
				t.Fatal(err)
			}
			gone := func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			for !gone() && ctx.Err() == nil {
				select { // init collects it at once
				case <-ctx.Done():
				case <-time.After(10 * time.Millisecond):
				}
			}
			if !gone() {
				t.Errorf("process %d still runs", pid)
			}
		})
	}
}
