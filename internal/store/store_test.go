package store

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func set(ctx context.Context, q *gen.Queries, key, value string) error {
	return q.SetSetting(ctx, gen.SetSettingParams{Key: key, Value: value})
}

// settings returns the settings that q sees.
func settings(t *testing.T, q *gen.Queries) map[string]string {
	t.Helper()
	// A blocked query fails the test instead of hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	rows, err := q.ListSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	for _, r := range rows {
		all[r.Key] = r.Value
	}
	return all
}

// The migrations run without foreign keys, so this looks at databases that were just
// created and at those that had nothing missing.
func TestEveryConnectionHasTheSettings(t *testing.T) {
	const full, normal = "2", "1"
	const large, usual = -65536, -2000
	check := func(name string, pool *sql.DB, synchronous string, cache int, readOnly bool) {
		t.Run(name, func(t *testing.T) {
			wanted := map[string]string{
				"journal_mode":       "wal",
				"synchronous":        synchronous,
				"foreign_keys":       "1",
				"busy_timeout":       "5000",
				"wal_autocheckpoint": "10000",
				"journal_size_limit": "67108864",
				"cache_size":         fmt.Sprint(cache),
				"query_only":         map[bool]string{false: "0", true: "1"}[readOnly],
			}
			size := pool.Stats().MaxOpenConnections
			// The first round begins with the connection that Open has used. The second
			// one has only new ones, because the first one breaks its own, as a
			// cancelled query can.
			for round := range 2 {
				var conns []*sql.Conn
				for range size {
					conn, err := pool.Conn(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					conns = append(conns, conn)
					for pragma, want := range wanted {
						if got := query[string](t, conn, "PRAGMA "+pragma); got != want {
							t.Errorf("round %d, connection %d: %s = %s, want %s", round, len(conns), pragma, got, want)
						}
					}
				}
				for _, conn := range conns {
					conn.Raw(func(any) error { return driver.ErrBadConn })
				}
				if open := pool.Stats().OpenConnections; open != 0 {
					t.Fatalf("%d connections are still open", open)
				}
			}
		})
	}
	dir := t.TempDir()
	for _, database := range []string{"new", "existing"} {
		s, err := Open(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		check(database+" catalog, writer", s.writer, full, large, false)
		check(database+" catalog, readers", s.readers, full, usual, true)
		mustClose(t, s)
		p := mustOpenPreviews(t, dir)
		check(database+" previews, writer", p.writer, normal, usual, false)
		check(database+" previews, readers", p.readers, full, usual, true)
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadersProceedWhileAWriteTransactionIsOpen(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	// A blocked reader fails the test instead of hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := s.WriteTx(ctx, func(q *gen.Queries) error {
		if err := set(ctx, q, "k", "new"); err != nil {
			return err
		}
		if got := settings(t, q); got["k"] != "new" {
			t.Errorf("the transaction sees %v, want its own write", got)
		}
		if got := settings(t, s.Read()); len(got) != 0 {
			t.Errorf("a reader sees %v before the commit, want nothing", got)
		}
		return s.ReadTx(ctx, func(q *gen.Queries) error {
			if got := settings(t, q); len(got) != 0 {
				t.Errorf("a read transaction sees %v before the commit, want nothing", got)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := settings(t, s.Read()); got["k"] != "new" {
		t.Errorf("a reader sees %v after the commit, want the new value", got)
	}
}

func TestAReadTransactionSeesOneState(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	// A blocked writer fails the test instead of hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := s.ReadTx(ctx, func(q *gen.Queries) error {
		before := settings(t, q)
		if err := s.WriteTx(ctx, func(w *gen.Queries) error { return set(ctx, w, "k", "v") }); err != nil {
			return err
		}
		if after := settings(t, q); len(after) != len(before) {
			t.Errorf("the state changed from %v to %v", before, after)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestParallelWritersQueue(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	const writers = 20
	results := make(chan error)
	for i := range writers {
		go func() {
			results <- s.WriteTx(t.Context(), func(q *gen.Queries) error {
				if _, err := q.ListSettings(t.Context()); err != nil {
					return err
				}
				return set(t.Context(), q, fmt.Sprint(i), "v")
			})
		}()
	}
	for range writers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if got := len(settings(t, s.Read())); got != writers {
		t.Errorf("%d rows, want %d", got, writers)
	}
}

func TestWriteTxRollsBack(t *testing.T) {
	failure := errors.New("failure")
	for name, end := range map[string]func(s *Store, cancel func()) error{
		"on an error": func(*Store, func()) error { return failure },
		"on a cancel": func(s *Store, cancel func()) error {
			cancel()
			// Wait for the rollback, which runs in the background.
			for s.writer.Stats().InUse > 0 {
				runtime.Gosched()
			}
			return nil
		},
		"after a panic": func(*Store, func()) error { panic(failure) },
	} {
		t.Run(name, func(t *testing.T) {
			s := mustOpen(t, t.TempDir(), nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := func() (err error) {
				defer func() {
					if p := recover(); p != nil {
						err = p.(error)
					}
				}()
				return s.WriteTx(ctx, func(q *gen.Queries) error {
					if err := set(ctx, q, "lost", "v"); err != nil {
						return err
					}
					return end(s, cancel)
				})
			}()
			if !errors.Is(err, failure) && !errors.Is(err, context.Canceled) {
				t.Errorf("error = %v", err)
			}

			// The next transaction gets the connection and a clean state.
			if err := s.WriteTx(t.Context(), func(q *gen.Queries) error { return set(t.Context(), q, "kept", "v") }); err != nil {
				t.Fatal(err)
			}
			if got := settings(t, s.Read()); len(got) != 1 || got["kept"] != "v" {
				t.Errorf("settings = %v, want only the second write", got)
			}
		})
	}
}

func TestReadQueriesCannotWrite(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	if err := set(t.Context(), s.Read(), "k", "v"); err == nil {
		t.Error("a write outside WriteTx succeeded")
	}
}

func TestOpenAcceptsAnyDirectoryName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a b?c=d&e#f%20ż")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustClose(t, mustOpen(t, dir, nil))
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Error(err)
	}
}

func TestOpenNeedsTheDirectory(t *testing.T) {
	_, err := Open(t.Context(), filepath.Join(t.TempDir(), "missing"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open = %v, want a missing directory", err)
	}
}

// killedDir tells the test below to play the process that is killed.
const killedDir = "TAPESHELF_TEST_KILLED_DIR"

func TestAKilledProcessLosesOnlyTheOpenTransaction(t *testing.T) {
	if dir := os.Getenv(killedDir); dir != "" {
		writeUntilKilled(t, dir)
		return
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAKilledProcessLosesOnlyTheOpenTransaction$")
	cmd.Env = append(os.Environ(), killedDir+"="+dir)
	cmd.Stderr = os.Stderr
	// The process reads this pipe forever, or until this test is gone.
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	cmd.Process.Kill()
	cmd.Wait()
	if line != "ready\n" {
		t.Fatalf("the process printed %q, want ready", line)
	}
	if log, err := os.Stat(filepath.Join(dir, FileName+"-wal")); err != nil {
		t.Fatal(err)
	} else if log.Size() < 1<<20 {
		t.Fatalf("the log has %d bytes, so the open transaction is not in it", log.Size())
	}

	s := mustOpen(t, dir, nil)
	if got := settings(t, s.Read()); len(got) != 1 || got["committed"] != "v" {
		t.Errorf("settings = %v, want only the committed one", got)
	}
	if got := query[string](t, s.readers, "PRAGMA integrity_check"); got != "ok" {
		t.Errorf("integrity check = %s", got)
	}
}

func writeUntilKilled(t *testing.T, dir string) {
	s := mustOpen(t, dir, nil)
	if err := s.WriteTx(t.Context(), func(q *gen.Queries) error { return set(t.Context(), q, "committed", "v") }); err != nil {
		t.Fatal(err)
	}
	mustExec(t, s, "PRAGMA cache_size = -2000")
	err := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		// More than the page cache now holds, so that a part reaches the log.
		for i := range 400 {
			if err := set(t.Context(), q, fmt.Sprint(i), string(make([]byte, 10_000))); err != nil {
				return err
			}
		}
		fmt.Println("ready")
		_, err := io.Copy(io.Discard, os.Stdin)
		return err
	})
	t.Errorf("the process was not killed: %v", err)
}
