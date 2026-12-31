package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
	_ "time/tzdata"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// TestMain sets a zone in which two nights of the year are longer or shorter.
func TestMain(m *testing.M) {
	zone, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		panic(err)
	}
	time.Local = zone
	os.Exit(m.Run())
}

// rig has backups that run on the fake clock.
type rig struct {
	*Backups
	t      *testing.T
	folder string
	ui     atomic.Pointer[map[string]string] // what the user has chosen
	log    *bytes.Buffer
	stop   func() // returns when Run has
	sub    *events.Subscription
}

// newRig opens the backups of a store. It does not start them.
func newRig(t *testing.T, st *store.Store, folder string, keep int) *rig {
	t.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, log: &bytes.Buffer{}}
	r.choose(folder, keep)
	bus := events.New()
	r.sub = bus.Subscribe()
	r.Backups, err = Open(t.Context(), Config{
		Log: slog.New(slog.NewTextHandler(r.log, nil)), Store: st, Bus: bus, DataDir: cfg.DataDir.Value,
		Settings: func(context.Context) (config.Settings, error) { return cfg.WithUI(*r.ui.Load()) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// choose changes the settings, as the user can do at any time.
func (r *rig) choose(folder string, keep int) {
	r.folder = folder
	r.ui.Store(&map[string]string{"catalog.backup_dir": strconv.Quote(folder), "catalog.backup_keep": strconv.Itoa(keep)})
}

func (r *rig) start() *rig {
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	r.stop = func() { cancel(); <-done; r.sub.Close() }
	return r
}

// settle waits until nothing happens before the next timer.
func settle() {
	// SQLite can sleep for a moment, and synctest.Wait does not wait for that.
	synctest.Wait()
	time.Sleep(10 * time.Millisecond)
	synctest.Wait()
}

func (r *rig) status() Status {
	r.t.Helper()
	s, err := r.Status(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// byHand makes a backup and waits for it.
func (r *rig) byHand() Status {
	r.t.Helper()
	r.Start()
	settle()
	return r.status()
}

// names returns what is in the folder.
func names(t *testing.T, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, e := range entries {
		list = append(list, e.Name())
	}
	return list
}

// unpacked opens a backup as a recovery would.
func unpacked(t *testing.T, path string) *store.Store {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var database bytes.Buffer
	if err := Unpack(t.Context(), &database, f); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return storetest.Unpacked(t, database.Bytes())
}

func set(t *testing.T, st *store.Store, values map[string]string) {
	t.Helper()
	err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
		for key, value := range values {
			if err := q.SetSetting(t.Context(), gen.SetSettingParams{Key: key, Value: value}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	rows, err := st.Read().ListSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	return values
}

func TestEveryNight(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// The clock changes in the night to March 26, 2000.
		time.Sleep(time.Until(time.Date(2000, 3, 1, 15, 0, 0, 0, time.Local)))
		st := storetest.New(t)
		r := newRig(t, st, t.TempDir(), 30).start()
		defer func() { r.stop() }()

		if s := r.status(); s.LastAt != nil || s.Files == nil || len(s.Files) != 0 || !s.NextAt.Equal(time.Now().Round(0).Add(afterStart)) {
			t.Errorf("at first: %+v", s)
		}
		time.Sleep(afterStart)
		settle()
		first := r.status()
		if len(first.Files) != 1 || first.LastAt == nil || first.Problem != "" {
			t.Fatalf("after the start: %+v\n%s", first, r.log)
		}
		for day := 2; day <= 33; day++ {
			set(t, st, map[string]string{"day": fmt.Sprint(day)})
			night := time.Date(2000, 3, day, 4, 0, 0, 0, time.Local)
			if s := r.status(); !s.NextAt.Equal(night) {
				t.Errorf("the next one is at %v, want %v", s.NextAt, night)
			}
			time.Sleep(time.Until(night) - time.Second)
			synctest.Wait()
			if s := r.status(); !s.LastAt.Before(night) {
				t.Errorf("a backup at %v, too early", s.LastAt)
			}
			time.Sleep(time.Second)
			settle()
			s := r.status()
			if !s.LastAt.Equal(night) || len(s.Files) != min(day, 30) || !s.Files[0].MadeAt.Equal(night) || s.Files[0].Size == 0 {
				t.Fatalf("after the night to day %d: %d files, %+v", day, len(s.Files), s)
			}
		}
		s := r.status()
		if list := names(t, r.folder); len(list) != 30 {
			t.Errorf("the folder has %q", list)
		}
		for i, f := range s.Files {
			if want := time.Date(2000, 3, 33-i, 4, 0, 0, 0, time.Local); !f.MadeAt.Equal(want) {
				t.Errorf("backup %d is from %v, want %v", i, f.MadeAt.Local(), want)
			}
		}
		if day := get(t, unpacked(t, filepath.Join(r.folder, s.Files[29].Name)))["day"]; day != "4" {
			t.Errorf("the oldest one has day %s, want 4", day)
		}
		if info, err := os.Stat(filepath.Join(r.folder, s.Files[0].Name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("a backup has the mode %v, %v", info.Mode(), err)
		}
		if left := names(t, r.DataDir); len(left) != 0 {
			t.Errorf("the data directory has %q", left)
		}
		if n := len(r.sub.C); n != 33 {
			t.Errorf("%d events, want one for each of the 33 backups", n)
		}
	})
}

// A server that is off at night makes one backup soon after its start.
func TestMissedNights(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, folder := storetest.New(t), t.TempDir()
		r := newRig(t, st, folder, 30).start()
		time.Sleep(time.Hour)
		r.stop()
		last := r.status().LastAt

		time.Sleep(30 * time.Minute) // a restart during the day is no reason
		r = newRig(t, storetest.AfterCrash(t, st), folder, 30).start()
		time.Sleep(time.Hour)
		settle()
		if s := r.status(); len(s.Files) != 1 || s.LastAt == nil || !s.LastAt.Equal(*last) {
			t.Errorf("after a restart: %+v, want only the one from %v", s, last)
		}
		r.stop()

		time.Sleep(5*24*time.Hour + 2*time.Hour) // until after 04:00
		r = newRig(t, storetest.AfterCrash(t, st), folder, 30).start()
		time.Sleep(afterStart - time.Second)
		if s := r.status(); len(s.Files) != 1 {
			t.Error("the backup did not wait for the shares")
		}
		time.Sleep(time.Second)
		settle()
		if s := r.status(); len(s.Files) != 2 || time.Since(*s.LastAt) > time.Minute || s.NextAt.Hour() != 4 {
			t.Errorf("after five days: %+v", s)
		}
		time.Sleep(time.Hour)
		if s := r.status(); len(s.Files) != 2 {
			t.Errorf("%d backups for the missed nights, want one", len(s.Files)-1)
		}
		r.stop()
	})
}

// What the user, another instance or anything else has put into the folder stays.
func TestDeletesOnlyItsOwn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// With the same owner, as two instances with a copy of the same catalog.
		folder, outside := t.TempDir(), filepath.Join(t.TempDir(), "outside")
		r := newRig(t, storetest.New(t), folder, 2).start()
		defer func() { r.stop() }()
		write := func(path, content string) string {
			t.Helper()
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			return filepath.Base(path)
		}
		const magic = "\x28\xb5\x2f\xfd and more"
		write(outside, magic)
		old := func(day int) string {
			return filepath.Join(folder, fmt.Sprintf("tapeshelf-catalog-%s-199901%02dT030000Z.db.zst", r.owner, day))
		}
		other := strings.Map(func(c rune) rune { return map[bool]rune{true: 'b', false: 'a'}[c == 'a'] }, r.owner)
		foreign := []string{
			write(filepath.Join(folder, "photos.zip"), magic),
			write(strings.Replace(old(1), r.owner, other, 1), magic),
			write(strings.Replace(old(1), r.owner, other, 1)+".part", magic),
			write(old(2)+".keep", magic),
			write(strings.Replace(old(2), "tapeshelf", "my-tapeshelf", 1), magic),
			write(strings.Replace(old(2), "T03", "T93", 1), magic),
			write(old(3), "somebody's text"),
			write(old(4), ""),
			filepath.Base(old(5)), filepath.Base(old(6)), filepath.Base(old(7)), filepath.Base(old(8)) + ".part",
		}
		if err := errors.Join(
			os.Symlink(outside, old(5)), os.Symlink("photos.zip", old(6)), os.Mkdir(old(7), 0o700),
			os.Symlink(outside, old(8)+".part"),
		); err != nil {
			t.Fatal(err)
		}
		mine := []string{write(old(20), magic), write(old(21), magic), write(old(22)+".part", magic)}

		r.byHand()
		s := r.byHand()
		if s.Problem != "" {
			t.Fatalf("%s\n%s", s.Problem, r.log)
		}
		left := names(t, folder)
		for _, name := range foreign {
			if !slices.Contains(left, name) {
				t.Errorf("%s is gone", name)
			}
		}
		for _, name := range mine {
			if slices.Contains(left, name) {
				t.Errorf("%s is still there", name)
			}
		}
		if len(left) != len(foreign)+2 {
			t.Errorf("the folder has %q", left)
		}
		if content, err := os.ReadFile(outside); err != nil || string(content) != magic {
			t.Errorf("the file outside is %q, %v", content, err)
		}
	})
}

func TestTwoInstancesShareTheFolder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		folder := t.TempDir()
		// storetest gives every store the same owner, so only one can be from there.
		another, err := store.Open(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer another.Close()
		var rigs []*rig
		for _, st := range []*store.Store{storetest.New(t), another} {
			rigs = append(rigs, newRig(t, st, folder, 3).start())
		}
		time.Sleep(10 * 24 * time.Hour)
		settle()
		for _, r := range rigs {
			s := r.status()
			if len(s.Files) != 3 || s.Problem != "" {
				t.Errorf("%+v, want 3 backups", s)
			}
			for _, f := range s.Files {
				if !strings.Contains(f.Name, r.owner) {
					t.Errorf("%s belongs to somebody else", f.Name)
				}
			}
			r.stop()
		}
		if list := names(t, folder); len(list) != 6 {
			t.Errorf("the folder has %q", list)
		}
	})
}

// The clock was wrong for a while. The backups from then must neither stay for ever
// nor push out the good ones.
func TestBackupsFromTheFuture(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, folder := storetest.New(t), t.TempDir()
		r := newRig(t, st, folder, 3)
		content, err := os.ReadFile(saved(t, r))
		if err != nil {
			t.Fatal(err)
		}
		for _, year := range []string{"2031", "2032", "2033"} {
			if err := os.WriteFile(filepath.Join(folder, "tapeshelf-catalog-"+r.owner+"-"+year+"0101T030000Z.db.zst"), content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		r.state.last = time.Date(2033, 1, 1, 4, 0, 0, 0, time.Local)
		r.start()
		defer func() { r.stop() }()
		time.Sleep(36 * time.Hour)
		settle()
		s := r.status()
		if len(s.Files) != 3 {
			t.Fatalf("%d backups, want 3", len(s.Files))
		}
		for _, f := range s.Files {
			if f.MadeAt.After(time.Now()) {
				t.Errorf("%s is still there", f.Name)
			}
		}
	})
}

// saved makes a backup without Run and returns its path.
func saved(t *testing.T, r *rig) string {
	t.Helper()
	dir, file, err := r.try(t.Context(), time.Now(), state{}, true)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, file.Name)
}

// Every step in the folder fails once. The old backups stay, nothing is left behind,
// and the next try works.
func TestFailures(t *testing.T) {
	t.Parallel()
	all := stepsOf(t)
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, storetest.New(t), t.TempDir(), 1)
		var steps []string // of the backup so far
		failAt := 0        // 0 for never
		r.before = func(use, step string) error {
			if use == "list" {
				return nil
			}
			if steps = append(steps, step); len(steps) == failAt {
				return syscall.EIO
			}
			return nil
		}
		r.start()
		defer func() { r.stop() }()
		tested := map[string]bool{}
		for n := 1; ; n++ {
			if n > 1 && n < len(all) && all[n-2] == all[n-1] && all[n-1] == all[n] {
				continue // in the middle of a file, where every step is like the one before
			}
			failAt = 0
			time.Sleep(time.Second)
			good := r.byHand()
			if good.Problem != "" || good.FailedAt != nil || len(good.Files) != 1 {
				t.Fatalf("a try without a failure: %+v", good)
			}
			time.Sleep(time.Second) // a backup of the same second takes another step
			steps, failAt = nil, n
			r.Start()
			settle()
			if len(steps) < n {
				break
			}
			failed, renamed := steps[n-1], slices.Contains(steps[:n-1], "rename")
			what := fmt.Sprintf("step %d (%s, renamed: %v)", n, failed, renamed)
			tested[failed] = true
			failAt = 0
			bad := r.status()
			if renamed && failed != "sync folder" {
				// The backup was complete, and only old ones could not be deleted.
				if bad.Problem != "" || !strings.Contains(r.log.String(), "cannot delete the oldest") {
					t.Errorf("%s: %+v", what, bad)
				}
			} else if !strings.Contains(bad.Problem, "connection to the NAS") || bad.FailedAt == nil || !bad.LastAt.Equal(*good.LastAt) {
				t.Errorf("%s: %+v, want a problem with the connection", what, bad)
			}
			if !renamed && !slices.Equal(bad.Files, good.Files) {
				t.Errorf("%s: the backups were %v and are %v", what, good.Files, bad.Files)
			}
			if list := names(t, r.folder); slices.ContainsFunc(list, func(name string) bool { return strings.HasSuffix(name, ".part") }) {
				t.Errorf("%s: the folder has %q", what, list)
			}
		}
		for _, step := range all {
			if !tested[step] {
				t.Errorf("the step %q has never failed", step)
			}
		}
		if left := names(t, r.DataDir); len(left) > 0 {
			t.Errorf("the data directory has %q", left)
		}
	})
}

func TestExplain(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]string{
		syscall.EROFS: "read-only", syscall.EACCES: "read-only", syscall.ENOSPC: "folder is full", syscall.EDQUOT: "folder is full",
		syscall.ESTALE: "connection to the NAS", syscall.EIO: "connection to the NAS", errors.New("secret"): "server log",
		store.ErrDamaged: "is damaged",
		// What happens in the data directory says nothing about the backup folder.
		fmt.Errorf("%w: %w", errCopy, syscall.EACCES):                                          "could not be copied",
		fmt.Errorf("%w: %w: %w", errCopy, errNoRoomForCopy, syscall.ENOSPC):                    "data directory",
		fmt.Errorf("%w: %w", errCopy, fmt.Errorf("%w: %w", store.ErrDamaged, errors.New("x"))): "is damaged",
	} {
		if got := explain(&fs.PathError{Op: "write", Path: "/mnt/private", Err: err}); !strings.Contains(got, want) || strings.Contains(got, "private") || strings.Contains(got, "secret") {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// stepsOf returns the steps of a backup that replaces the one before it.
func stepsOf(t *testing.T) []string {
	t.Helper()
	r := newRig(t, storetest.New(t), t.TempDir(), 1)
	saved(t, r)
	var steps []string
	r.before = func(use, step string) error { steps = append(steps, step); return nil }
	saved(t, r)
	for _, step := range []string{"open", "list", "create", "remove", "look", "write", "sync", "read", "rename", "sync folder"} {
		if !slices.Contains(steps, step) {
			t.Fatalf("the steps %q lack %s", steps, step)
		}
	}
	return steps
}

func TestFoldersThatCannotBeUsed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		parent := t.TempDir()
		occupied := filepath.Join(parent, "file")
		if err := os.WriteFile(occupied, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for folder, want := range map[string]string{filepath.Join(parent, "missing"): "does not exist", occupied: "not a folder"} {
			r := newRig(t, storetest.New(t), folder, 3).start()
			s := r.byHand()
			if !strings.Contains(s.Problem, want) || s.LastAt != nil || s.Files != nil {
				t.Errorf("%s: %+v, want a problem with %q", folder, s, want)
			}
			if strings.Contains(s.Problem, parent) {
				t.Errorf("the problem has a path: %s", s.Problem)
			}
			r.stop()
		}
		if list := names(t, parent); len(list) != 1 {
			t.Errorf("there is %q now", list)
		}

		r := newRig(t, storetest.New(t), t.TempDir(), 3)
		r.reserve = 1 << 60
		r.start()
		if s := r.byHand(); !strings.Contains(s.Problem, "data directory") || len(s.Files) != 0 {
			t.Errorf("without room in the data directory: %+v", s)
		}
		r.stop()
	})
}

// A failure is repeated every hour, the log has it once, and the next start knows it.
func TestTriesAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, folder := storetest.New(t), filepath.Join(t.TempDir(), "share")
		r := newRig(t, st, folder, 3).start()
		time.Sleep(afterStart)
		settle()
		failed := r.status()
		if failed.FailedAt == nil || !failed.NextAt.Equal(failed.FailedAt.Add(tryAgain)) {
			t.Errorf("after a failure: %+v", failed)
		}
		time.Sleep(5 * tryAgain)
		settle()
		if n := strings.Count(r.log.String(), "has failed"); n != 1 {
			t.Errorf("the log has the failure %d times:\n%s", n, r.log)
		}
		if s := r.status(); !s.FailedAt.After(*failed.FailedAt) {
			t.Error("it did not try again")
		}
		// The screen must also learn that a backup has ended with a failure.
		if n := len(r.sub.C); n != 6 {
			t.Errorf("%d events for 6 failures", n)
		}
		r.stop()

		r = newRig(t, storetest.AfterCrash(t, st), folder, 3).start()
		defer func() { r.stop() }()
		if s := r.status(); s.Problem != failed.Problem || s.FailedAt == nil {
			t.Errorf("after a restart: %+v", s)
		}
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * tryAgain)
		settle()
		if s := r.status(); s.Problem != "" || s.FailedAt != nil || len(s.Files) != 1 {
			t.Errorf("with the folder: %+v", s)
		}
	})
}

// Without its share, the folder is an empty one on the local disk.
func TestShareNotMounted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, folder := storetest.New(t), t.TempDir()
		r := newRig(t, st, folder, 3).start()
		defer func() { r.stop() }()
		r.byHand()
		share := filepath.Join(t.TempDir(), "share")
		if err := errors.Join(os.Rename(folder, share), os.Mkdir(folder, 0o700)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(48 * time.Hour)
		settle()
		r.StartAfterTape()
		settle()
		if s := r.status(); !strings.Contains(s.Problem, "not mounted") || len(names(t, folder)) != 0 {
			t.Errorf("without the share: %+v, the folder has %q", s, names(t, folder))
		}
		if s := r.byHand(); s.Problem != "" || len(s.Files) != 1 {
			t.Errorf("the user wants it there: %+v", s)
		}
		time.Sleep(24 * time.Hour)
		settle()
		if s := r.status(); s.Problem != "" || len(s.Files) != 2 {
			t.Errorf("the night after that: %+v", s)
		}
	})
}

// A share stops to answer at every step. Nothing waits for it longer than it has to,
// and when it comes back, everything goes on.
func TestHangingShare(t *testing.T) {
	t.Parallel()
	steps := stepsOf(t)
	for at, step := range steps {
		if at > 0 && steps[at-1] == step {
			continue // the same again
		}
		t.Run(fmt.Sprintf("%d %s", at+1, step), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, storetest.New(t), t.TempDir(), 1)
				good := filepath.Base(saved(t, r))
				r.state.last, r.state.dir = time.Now(), r.folder
				comeBack := make(chan struct{})
				var n atomic.Int32
				var hangs atomic.Bool
				r.before = func(use, _ string) error {
					if use == "write" && n.Add(1) == int32(at+1) {
						hangs.Store(true)
					}
					if hangs.Load() {
						<-comeBack
					}
					return nil
				}
				r.start()
				defer func() { r.stop() }()
				r.Start()
				time.Sleep(silence + time.Second)
				settle()
				start := time.Now()
				s := r.status()
				if waited := time.Since(start); waited > listLimit {
					t.Errorf("%s: the status took %v", step, waited)
				}
				if !strings.Contains(s.Problem, "does not answer") || s.Files != nil || s.Running {
					t.Errorf("%s: %+v", step, s)
				}
				start = time.Now()
				r.status()
				r.Start()
				settle()
				if waited := time.Since(start); waited > 2*time.Second {
					t.Errorf("%s: the next status and backup took %v", step, waited)
				}

				hangs.Store(false)
				close(comeBack)
				settle()
				list := names(t, r.folder)
				// What hung at the rename or later has left a complete backup, and has deleted
				// none.
				renamed := at >= slices.Index(steps, "rename")
				if len(list) > 2 || len(list) == 2 && !renamed || list[0] != good && !renamed {
					t.Errorf("%s: after it came back, the folder has %q, want %s", step, list, good)
				}
				if s := r.byHand(); s.Problem != "" || len(s.Files) != 1 || s.Files[0].Name == good {
					t.Errorf("%s: the next backup: %+v", step, s)
				}
			})
		})
	}
}

// The user can choose another folder while the server runs, also because the share of
// the old one does not answer. Any absolute path can be stored, so nobody has looked
// whether it works.
func TestAnotherFolder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old, parent := t.TempDir(), t.TempDir()
		r := newRig(t, storetest.New(t), old, 5)
		comeBack := make(chan struct{})
		var hangs atomic.Bool
		r.before = func(_, _ string) error {
			if hangs.Load() {
				<-comeBack
			}
			return nil
		}
		r.start()
		defer func() { r.stop() }()
		r.byHand()
		r.byHand()

		r.choose(filepath.Join(parent, "typo"), 5)
		if s := r.status(); s.Dir != r.folder || s.Files != nil || s.LastAt == nil {
			t.Errorf("before the next backup: %+v", s)
		}
		time.Sleep(24 * time.Hour)
		settle()
		if s := r.status(); !strings.Contains(s.Problem, "does not exist") || len(names(t, parent)) != 0 {
			t.Errorf("a folder that does not exist: %+v", s)
		}

		r.choose(old, 5)
		hangs.Store(true)
		time.Sleep(tryAgain + silence)
		settle()
		hangs.Store(false) // only what has begun still hangs
		if s := r.status(); !strings.Contains(s.Problem, "does not answer") {
			t.Errorf("the old folder hangs: %+v", s)
		}
		// This folder is empty, which is right after a change.
		r.choose(t.TempDir(), 1)
		time.Sleep(2 * tryAgain)
		settle()
		if s := r.status(); s.Problem != "" || len(s.Files) != 1 {
			t.Errorf("another folder: %+v", s)
		}
		close(comeBack)
		settle()
		if list := names(t, old); len(list) != 2 {
			t.Errorf("the old folder has %q, want its two backups", list)
		}
	})
}

// The process can end before every step. No backup with a final name is ever
// incomplete, and the next start removes the rest.
func TestKilled(t *testing.T) {
	t.Parallel()
	r := newRig(t, storetest.New(t), t.TempDir(), 1)
	saved(t, r)
	copies, parts := 0, 0
	r.before = func(use, step string) error {
		complete := 0
		for _, name := range names(t, r.folder) {
			if strings.HasSuffix(name, ".part") {
				parts++
				continue
			}
			complete++
			f, err := os.Open(filepath.Join(r.folder, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := Unpack(t.Context(), io.Discard, f); err != nil {
				t.Errorf("before %q, %s is incomplete: %v", step, name, err)
			}
			f.Close()
		}
		if complete == 0 {
			t.Errorf("before %q, there is no backup", step)
		}
		copies += len(names(t, r.DataDir))
		return nil
	}
	saved(t, r)
	if copies == 0 || parts == 0 {
		t.Errorf("the test has seen %d copies and %d unfinished files", copies, parts)
	}

	for path := range map[string]bool{
		filepath.Join(r.DataDir, "catalog-copy-OLD.tmp"): true, filepath.Join(r.DataDir, "catalog-copy-OLD.tmp-journal"): true,
		filepath.Join(r.DataDir, "catalog.db"): true, filepath.Join(r.folder, r.name(0)+".part"): true,
	} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	again, err := Open(t.Context(), r.Config)
	if err != nil {
		t.Fatal(err)
	}
	if left := names(t, r.DataDir); !slices.Equal(left, []string{"catalog.db"}) {
		t.Errorf("the data directory has %q", left)
	}
	r.Backups = again
	saved(t, r)
	if list := names(t, r.folder); len(list) != 1 || strings.HasSuffix(list[0], ".part") {
		t.Errorf("the folder has %q", list)
	}
}

// The name of the data directory can have the characters of a pattern.
func TestRemoveCopiesInAFolderWithAnOddName(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tapes [home] *")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "catalog-copy-OLD.tmp"), nil, 0o600), os.WriteFile(filepath.Join(dir, "catalog.db"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := (&Backups{Config: Config{DataDir: dir}}).removeCopies(); err != nil {
		t.Fatal(err)
	}
	if left := names(t, dir); !slices.Equal(left, []string{"catalog.db"}) {
		t.Errorf("the data directory has %q", left)
	}
}

// name returns the name of a backup of this instance.
func (r *rig) name(seconds int64) string {
	return (&folder{owner: r.owner}).name(time.Unix(seconds, 0))
}

func TestStopsDuringABackup(t *testing.T) {
	t.Parallel()
	steps := stepsOf(t)
	for at, step := range steps {
		if at > 0 && steps[at-1] == step {
			continue // the same again
		}
		t.Run(fmt.Sprintf("%d %s", at+1, step), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, storetest.New(t), t.TempDir(), 1)
				good := filepath.Base(saved(t, r))
				n := 0
				arrived, goOn := make(chan struct{}), make(chan struct{})
				r.before = func(use, _ string) error {
					if use == "list" {
						return nil
					}
					if n++; n == at+1 {
						close(arrived)
						<-goOn
					}
					return nil
				}
				r.start()
				r.Start()
				<-arrived
				start := time.Now()
				// The call that is under way returns a second later.
				time.AfterFunc(time.Second, func() { close(goOn) })
				r.stop()
				if took := time.Since(start); took > guard.PartingTime {
					t.Errorf("%s: the end took %v", step, took)
				}
				synctest.Wait()
				list := names(t, r.folder)
				if len(list) == 0 || !slices.Contains(list, good) && step != "remove" && step != "read" && step != "list" {
					t.Errorf("%s: the folder has %q, want %s", step, list, good)
				}
				if slices.ContainsFunc(list, func(name string) bool { return strings.HasSuffix(name, ".part") }) && step != "remove" {
					t.Errorf("%s: the folder has %q", step, list)
				}
				if r.state.problem != "" || strings.Contains(r.log.String(), "level=WARN") {
					t.Errorf("%s: the end is taken for a failure: %s", step, r.log)
				}
			})
		})
	}
}

// Whoever asks gets a backup with everything that was there before, and nobody gets
// more than one.
func TestAsking(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st := storetest.New(t)
		r := newRig(t, st, t.TempDir(), 30)
		r.before = func(use, step string) error {
			if step == "write" { // after the copy was made
				time.Sleep(time.Minute)
			}
			return nil
		}
		r.start()
		defer func() { r.stop() }()
		for range 5 {
			r.Start()
			// Only a backup that is held, as here, is certainly still there for this look.
			if !r.status().Running {
				t.Error("nothing runs after Start")
			}
		}
		time.Sleep(30 * time.Second)
		if !r.status().Running {
			t.Error("nothing runs in the middle of a backup")
		}
		set(t, st, map[string]string{"tape": "finished"})
		for range 5 {
			r.StartAfterTape()
		}
		time.Sleep(time.Hour)
		settle()
		s := r.status()
		if len(s.Files) != 2 || s.Running {
			t.Fatalf("%+v, want two backups", s)
		}
		if got := get(t, unpacked(t, filepath.Join(r.folder, s.Files[0].Name))); got["tape"] != "finished" {
			t.Errorf("the newest backup has %v", got)
		}
	})
}

// Somebody writes while backups are made, in real time.
//
// Not parallel: it counts what is written during a few backups, and other tests would take
// the processor from the writer.
func TestConsistentDuringWrites(t *testing.T) {
	st := storetest.New(t)
	r := newRig(t, st, t.TempDir(), 30)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	written := make(chan int)
	go func() {
		n := 0
		defer func() { written <- n }()
		for ctx.Err() == nil {
			n++
			values := map[string]string{}
			for i := range 200 {
				values[fmt.Sprint(i)] = fmt.Sprint(n)
			}
			err := st.WriteTx(ctx, func(q *gen.Queries) error {
				for key, value := range values {
					if err := q.SetSetting(ctx, gen.SetSettingParams{Key: key, Value: value}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil && ctx.Err() == nil {
				t.Error(err)
			}
		}
	}()
	different := map[string]bool{}
	for range 5 {
		path := saved(t, r)
		state := ""
		for key, value := range get(t, unpacked(t, path)) {
			if state == "" {
				state = value
			}
			if value != state {
				t.Fatalf("%s is from write %s, another one from %s", key, value, state)
			}
		}
		different[state] = true
	}
	stop()
	if n := <-written; n < 10 || len(different) < 3 {
		t.Errorf("only %d writes, and %d different states", n, len(different))
	}
}

func TestExportAndUnpack(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	set(t, st, map[string]string{"a": "b"})
	r := newRig(t, st, t.TempDir(), 30)
	var packed, database bytes.Buffer
	if err := r.Export(t.Context(), &packed); err != nil {
		t.Fatal(err)
	}
	if err := Unpack(t.Context(), &database, bytes.NewReader(packed.Bytes())); err != nil {
		t.Fatal(err)
	}
	if got := get(t, storetest.Unpacked(t, database.Bytes())); got["a"] != "b" {
		t.Errorf("the copy has %v", got)
	}
	if left := names(t, r.DataDir); len(left) != 0 {
		t.Errorf("the data directory has %q", left)
	}

	for cut := 0; cut < packed.Len(); cut += 1 + packed.Len()/50 {
		if err := Unpack(t.Context(), io.Discard, bytes.NewReader(packed.Bytes()[:cut])); err == nil {
			t.Errorf("the first %d of %d bytes are accepted", cut, packed.Len())
		}
		changed := bytes.Clone(packed.Bytes())
		changed[cut] ^= 0x40
		// A few changes make no difference, such as a reference to other zeros. The
		// checksum is that of the data, so they are accepted.
		var got bytes.Buffer
		if err := Unpack(t.Context(), &got, bytes.NewReader(changed)); err == nil && !bytes.Equal(got.Bytes(), database.Bytes()) {
			t.Errorf("a change of byte %d is accepted", cut)
		}
	}

	failed := errors.New("no tape")
	if err := r.Export(t.Context(), writerFunc(func([]byte) (int, error) { return 0, failed })); !errors.Is(err, failed) {
		t.Errorf("Export = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Export(ctx, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("Export = %v", err)
	}
	if left := names(t, r.DataDir); len(left) != 0 {
		t.Errorf("after failures, the data directory has %q", left)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The share loses something without reporting an error.
func TestReadsBack(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, storetest.New(t), t.TempDir(), 1)
		good := saved(t, r)
		r.before = func(use, step string) error {
			if step == "read" {
				for _, name := range names(t, r.folder) {
					if strings.HasSuffix(name, ".part") {
						return os.Truncate(filepath.Join(r.folder, name), 1000)
					}
				}
			}
			return nil
		}
		r.start()
		defer func() { r.stop() }()
		if s := r.byHand(); !strings.Contains(s.Problem, "reading it back") {
			t.Errorf("%+v", s)
		}
		if list := names(t, r.folder); !slices.Equal(list, []string{filepath.Base(good)}) {
			t.Errorf("the folder has %q", list)
		}
	})
}

// A process without rights, on a real file system.
func TestReadOnlyFolder(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Log("root may write everywhere, so TestFailures is all there is")
		return
	}
	synctest.Test(t, func(t *testing.T) {
		folder := t.TempDir()
		if err := os.Chmod(folder, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(folder, 0o700)
		r := newRig(t, storetest.New(t), folder, 1).start()
		defer func() { r.stop() }()
		if s := r.byHand(); !strings.Contains(s.Problem, "read-only") || s.Files == nil {
			t.Errorf("%+v", s)
		}
	})
}

// Settings says whether the backup folder is on the disk of the catalog, where both would be lost
// together. That is whether the folder is on the file system of the data directory. A file system
// of its own needs root to be made, so the other device is one that Linux and macOS have
// everywhere, also in a container: /dev, which only has to be listed for that.
func TestFolderOnTheDiskOfTheCatalog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, storetest.New(t), t.TempDir(), 5)
		data, err := os.Stat(r.DataDir)
		if err != nil {
			t.Fatal(err)
		}
		other, err := os.Stat("/dev")
		if err != nil {
			t.Fatal(err)
		}
		if other.Sys().(*syscall.Stat_t).Dev == data.Sys().(*syscall.Stat_t).Dev {
			t.Fatalf("/dev is on the file system of %s here, so this computer has no folder on another device for the test", r.DataDir)
		}
		inside := filepath.Join(r.DataDir, "backups")
		if err := os.Mkdir(inside, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name, folder string
			same         bool
		}{
			{"in the data directory", inside, true},
			{"beside it, in the same temporary folder", r.folder, true},
			{"on another device", "/dev", false},
		} {
			r.choose(c.folder, 5)
			if s := r.status(); s.SameDisk != c.same || s.Files == nil {
				t.Errorf("%s: the folder %s is on the disk of the catalog: %t, want %t; it has %v", c.name, c.folder, s.SameDisk, c.same, s.Files)
			}
		}
	})
}
