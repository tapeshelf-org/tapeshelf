package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// withDownload makes a backup and gives its name and what is in it.
func withDownload(t *testing.T, test func(t *testing.T, r *rig, name string, content []byte)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, storetest.New(t), t.TempDir(), 2)
		path := saved(t, r)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		test(t, r, filepath.Base(path), content)
	})
}

func wantCode(t *testing.T, err error, code fault.Code, message string) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, message) {
		t.Errorf("%v, want %s with %q", err, code, message)
	}
}

// A new backup can delete the one that somebody downloads.
func TestDownloadOfADeletedBackup(t *testing.T) {
	t.Parallel()
	withDownload(t, func(t *testing.T, r *rig, name string, content []byte) {
		d, err := r.Download(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		first := make([]byte, 10)
		if _, err := io.ReadFull(d, first); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(r.folder, name)); err != nil {
			t.Fatal(err)
		}
		rest, err := io.ReadAll(d)
		if err != nil || d.Name != name || d.Size != int64(len(content)) || !bytes.Equal(append(first, rest...), content) {
			t.Errorf("%+v: %d bytes, %v, want %d", d.File, len(rest)+10, err, len(content))
		}
		_, err = r.Download(t.Context(), name)
		wantCode(t, err, fault.NotFound, "There is no backup")
	})
}

// The name comes from a request, and the folder can have anything in it.
func TestOnlyBackupsCanBeDownloaded(t *testing.T) {
	t.Parallel()
	withDownload(t, func(t *testing.T, r *rig, name string, content []byte) {
		at := func(name string) string { return filepath.Join(r.folder, name) }
		name2 := func(day string) string { return "tapeshelf-catalog-" + r.owner + "-199901" + day + "T030000Z.db.zst" }
		outside := filepath.Join(t.TempDir(), "outside")
		if err := errors.Join(
			os.WriteFile(outside, content, 0o600),
			os.WriteFile(filepath.Join(filepath.Dir(r.folder), name), content, 0o600),
			os.WriteFile(at("photos.zip"), content, 0o600),
			os.WriteFile(at(name+".part"), content, 0o600),
			os.WriteFile(at("tapeshelf-catalog-00000000-19990101T030000Z.db.zst"), content, 0o600),
			os.Symlink(outside, at(name2("01"))), os.Symlink(name, at(name2("02"))), os.Mkdir(at(name2("03")), 0o700),
		); err != nil {
			t.Fatal(err)
		}
		for _, wrong := range []string{
			"", ".", "..", "photos.zip", name + ".part", "tapeshelf-catalog-00000000-19990101T030000Z.db.zst",
			name2("01"), name2("02"), name2("03"), name2("04"), outside, at(name), "./" + name, "../" + name, strings.ToUpper(name), name + "\x00",
		} {
			d, err := r.Download(t.Context(), wrong)
			wantCode(t, err, fault.NotFound, "There is no backup")
			if err == nil {
				d.Close()
			}
		}
	})
}

func TestDownloadFromAFolderThatFails(t *testing.T) {
	t.Parallel()
	withDownload(t, func(t *testing.T, r *rig, name string, _ []byte) {
		for step, tt := range map[string]struct {
			err  error
			want string
		}{
			"open": {errMissing, "does not exist. Mount a share there"},
			"list": {errors.New("a disk with a name"), "The server log says why."},
			"read": {os.ErrPermission, "may not read this backup"},
		} {
			r.before = func(_, at string) error {
				if at == step {
					return tt.err
				}
				return nil
			}
			_, err := r.Download(t.Context(), name)
			wantCode(t, err, fault.SourceUnreachable, tt.want)
			if !errors.Is(err, tt.err) {
				t.Errorf("%s: the log does not get %v", step, tt.err)
			}
		}

		// In the middle. Nobody can be told any more, except in the log.
		r.before = func(_, _ string) error { return nil }
		d, err := r.Download(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		r.before = func(_, _ string) error { return errors.New("the cable is out") }
		if n, err := io.Copy(io.Discard, d); err == nil || n != 0 {
			t.Errorf("read %d bytes, %v", n, err)
		}
		if !strings.Contains(r.log.String(), "cut off") || !strings.Contains(r.log.String(), "the cable is out") {
			t.Errorf("the log has %s", r.log)
		}
	})
}

// A share that does not answer holds up nobody for long, and leaves one call behind.
func TestDownloadFromAHangingShare(t *testing.T) {
	t.Parallel()
	withDownload(t, func(t *testing.T, r *rig, name string, content []byte) {
		d, err := r.Download(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		comeBack := make(chan struct{})
		r.before = func(_, _ string) error { <-comeBack; return nil }
		within := func(limit time.Duration, what string, do func() error) {
			t.Helper()
			start := time.Now()
			if err := do(); err == nil || time.Since(start) > limit {
				t.Errorf("%s: %v after %v", what, err, time.Since(start))
			}
		}
		read := func() error { _, err := io.ReadAll(d); return err }
		within(downloadLimit, "the first read", read)
		within(time.Second, "the second read", read)
		within(time.Second, "another download", func() error { _, err := r.Download(t.Context(), name); return err })
		if n := r.guard.Running(); n != 1 {
			t.Errorf("%d calls hang", n)
		}
		close(comeBack)
		synctest.Wait()

		again, err := r.Download(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		defer again.Close()
		if got, err := io.ReadAll(again); err != nil || !bytes.Equal(got, content) {
			t.Errorf("after it came back: %d bytes, %v", len(got), err)
		}

		// Nobody waits for a client that has gone.
		ctx, leave := context.WithCancel(t.Context())
		gone, err := r.Download(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		defer gone.Close()
		r.log.Reset()
		leave()
		if _, err := io.ReadAll(gone); !errors.Is(err, context.Canceled) || r.log.Len() > 0 {
			t.Errorf("%v, and the log has %s", err, r.log)
		}
	})
}
