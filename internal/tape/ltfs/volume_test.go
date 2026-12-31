package ltfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// mountedRig returns a rig with a fresh volume, mounted for writing.
func mountedRig(t *testing.T) (*rig, tape.Volume) {
	t.Helper()
	r := newRig(t)
	r.must(r.Format(t.Context(), options))
	return r, r.mountTape(tape.ReadWrite)
}

func (r *rig) mountTape(mode tape.MountMode) tape.Volume {
	r.t.Helper()
	v, err := r.Mount(r.t.Context(), mode)
	r.must(err)
	r.ltfs.called()
	return v
}

func (r *rig) write(v tape.Volume, name, content string) {
	r.t.Helper()
	r.must(writeTo(r.t.Context(), v, name, content))
}

func writeTo(ctx context.Context, v tape.Volume, name, content string) error {
	w, err := v.Create(ctx, name, time.Time{})
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, content); err != nil {
		return err
	}
	return w.Close()
}

func (r *rig) read(v tape.Volume, name string) string {
	r.t.Helper()
	f, err := v.Open(r.t.Context(), name, 0, tape.ToEnd)
	r.must(err)
	defer f.Close()
	b, err := io.ReadAll(f)
	r.must(err)
	return string(b)
}

func (r *rig) paths(v tape.Volume) []string {
	r.t.Helper()
	files, err := v.List(r.t.Context())
	r.must(err)
	var names []string
	for _, f := range files {
		names = append(names, f.Path)
	}
	return names
}

func (r *rig) wantPaths(v tape.Volume, want ...string) {
	r.t.Helper()
	if got := r.paths(v); !slices.Equal(got, want) {
		r.t.Errorf("the files are %q, want %q", got, want)
	}
}

// onTape returns the files of the last index, as they are after a power cut.
func (r *rig) onTape() []string {
	r.tape.mu.Lock()
	defer r.tape.mu.Unlock()
	return slices.Sorted(maps.Keys(r.tape.last.files))
}

// fault makes the calls of LTFS that begin with what fail with err.
func (r *rig) fault(what string, err error) {
	r.ltfs.on(func(called string) error {
		if strings.HasPrefix(called, what) {
			return err
		}
		return nil
	})
}

// hang makes the calls that begin with what wait until LTFS is killed, or the returned
// function is called.
func (r *rig) hang(what string) (goOn func()) {
	released := make(chan struct{})
	r.ltfs.on(func(called string) error {
		if !strings.HasPrefix(called, what) {
			return nil
		}
		select {
		case <-released:
			return nil
		case <-r.ltfs.session.end:
			return syscall.ENOTCONN
		}
	})
	return func() { close(released) }
}

// TestOrder lists files in the order on the tape, which is the order for reading them.
func TestOrder(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "z/1", "a")
	r.write(v, "empty 2", "")
	r.write(v, "a/3", "b")
	r.write(v, "empty 4", "")
	want := []string{"z/1", "empty 2", "a/3", "empty 4"}
	r.wantPaths(v, want...)
	if f, err := v.Stat("z/1"); err != nil || f.Position != (tape.Position{}) {
		t.Errorf("before a sync: %+v, %v", f, err)
	}
	r.must(v.Sync())
	r.wantPaths(v, want...)
	if f, err := v.Stat("a/3"); err != nil || f.Position.Partition != "b" || f.Position.Block == 0 {
		t.Errorf("after a sync: %+v, %v", f, err)
	}
	r.write(v, "0", "c")
	r.must(v.Rename("a/3", "y"))
	want = []string{"z/1", "empty 2", "y", "empty 4", "0"}
	r.wantPaths(v, want...)
	r.must(v.Unmount())
	r.wantPaths(r.mountTape(tape.ReadOnly), want...)
}

// TestUnfinished looks at the tape while a file is written, as an LTFS would leave it
// that writes an index without being asked.
func TestUnfinished(t *testing.T) {
	r, v := mountedRig(t)
	w, err := v.Create(t.Context(), "PS5/Game.pkg", time.Time{})
	r.must(err)
	_, err = io.WriteString(w, "half")
	r.must(err)
	s := r.ltfs.session
	s.c.mu.Lock()
	r.must(s.sync(1))
	s.c.mu.Unlock()
	if got := r.onTape(); !slices.Equal(got, []string{unfinished}) {
		t.Errorf("on the tape is %q", got)
	}
	r.wantPaths(v)
	r.want("Create", writeTo(t.Context(), v, "x", ""), tape.ErrBusy)
	s.kill() // together with tapeshelf
	w.Abort()
	if err := v.Unmount(); err == nil {
		t.Error("Unmount hides that LTFS has ended")
	}
	r.tape.mu.Lock()
	r.tape.vouch(0, 1)
	r.tape.vouch(1, 1)
	r.tape.mu.Unlock()

	v = r.mountTape(tape.ReadOnly)
	r.wantPaths(v)
	r.must(v.Unmount())
	v = r.mountTape(tape.ReadWrite)
	r.wantPaths(v)
	for name, want := range map[string]error{unfinished: tape.ErrInvalidPath, "_tapeshelf": fs.ErrExist} {
		r.want("Create "+name, writeTo(t.Context(), v, name, ""), want)
	}
	r.must(v.Unmount())
	if got := r.onTape(); len(got) != 0 {
		t.Errorf("on the tape is still %q", got)
	}
}

func TestForeignEntries(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "a", "x")
	r.must(v.Unmount())
	r.ltfs.links = []string{"link", "folder/link"}
	v = r.mountTape(tape.ReadWrite)
	r.wantPaths(v, "a")
	for _, name := range []string{"link", "link/below", "folder", "folder/link"} {
		r.want("Create "+name, writeTo(t.Context(), v, name, ""), fs.ErrExist)
	}
	r.write(v, "folder/file", "y")
}

func TestNamesThatLTFSWouldChange(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "caf\u00e9", "x")
	r.want("decomposed", writeTo(t.Context(), v, "cafe\u0301", ""), tape.ErrInvalidPath)
	r.want("Rename", v.Rename("caf\u00e9", "cafe\u0301"), tape.ErrInvalidPath)
	r.must(v.Unmount())
	r.wantPaths(r.mountTape(tape.ReadOnly), "caf\u00e9")
}

// TestDeadLTFS kills LTFS at every kind of call.
func TestDeadLTFS(t *testing.T) {
	for _, what := range []string{"create", "write", "close", "time", "rename", "mkdir", "position", "sync", "open", "read", "remove"} {
		t.Run(what, func(t *testing.T) {
			r, v := mountedRig(t)
			r.write(v, "a", "x")
			r.must(v.Sync())
			r.write(v, "b", "x") // is lost
			r.ltfs.on(func(called string) error {
				if strings.HasPrefix(called, what) {
					r.ltfs.on(nil)
					r.ltfs.session.kill()
				}
				return nil
			})
			var err error
			switch what {
			case "open", "read":
				var f io.ReadCloser
				if f, err = v.Open(t.Context(), "a", 0, tape.ToEnd); err == nil {
					_, err = io.ReadAll(f)
					f.Close()
				}
			case "remove":
				err = v.Remove("a")
			case "sync", "position":
				err = v.Sync()
			default:
				err = writeTo(t.Context(), v, "new/c", "x")
			}
			r.want(what, err, tape.ErrProgramEnded)

			// Nothing works any more, and nothing waits.
			_, err = r.Status(t.Context())
			r.want("Status", err, tape.ErrDriveGone)
			r.want("Create", writeTo(t.Context(), v, "d", ""), tape.ErrDriveGone)
			r.want("Sync", v.Sync(), tape.ErrDriveGone)
			_, err = v.List(t.Context())
			r.want("List", err, tape.ErrDriveGone)
			_, err = v.Usage()
			r.want("Usage", err, tape.ErrDriveGone)
			r.want("Unmount", v.Unmount(), tape.ErrDriveGone)
			r.must(v.Unmount()) // a second one does nothing

			// The drive can be used again, with what the last sync has saved.
			if got := r.loadedTape(); got.Content != tape.ContentVolume {
				t.Errorf("%+v", got)
			}
			v = r.mountTape(tape.ReadWrite)
			if got := r.paths(v); !slices.Contains(got, "a") || slices.Contains(got, "new/c") {
				t.Errorf("after the repair: %q", got)
			}
			r.must(v.Unmount())
		})
	}
}

// TestWriteErrors has a tape with a bad spot. What was written before can still be read.
func TestWriteErrors(t *testing.T) {
	for _, what := range []string{"write", "close", "sync"} {
		t.Run(what, func(t *testing.T) {
			r, v := mountedRig(t)
			r.write(v, "a", "good")
			r.must(v.Sync())
			r.fault(what, fmt.Errorf("%w: %w", tape.ErrMedia, syscall.EIO))
			err := writeTo(t.Context(), v, "b", "x")
			if what == "sync" {
				r.must(err)
				err = v.Sync()
			}
			r.want(what, err, tape.ErrMedia)
			r.ltfs.on(nil)
			r.want("Create", writeTo(t.Context(), v, "c", ""), tape.ErrMedia)
			r.want("Sync", v.Sync(), tape.ErrMedia)
			if got := r.read(v, "a"); got != "good" {
				t.Errorf("a = %q", got)
			}
			if what == "sync" {
				_, err := v.Open(t.Context(), "b", 0, tape.ToEnd)
				r.want("Open", err, tape.ErrMedia) // nobody knows what it is
			}
			if st := r.status(); st.State != tape.StateLoaded {
				t.Errorf("%+v", st)
			}
			r.ltfs.session.kill() // and now it ends
			_, err = v.Open(t.Context(), "a", 0, tape.ToEnd)
			r.want("Open", err, tape.ErrDriveGone)
			_, err = r.Status(t.Context())
			r.want("Status", err, tape.ErrDriveGone)
			r.want("Unmount", v.Unmount(), tape.ErrMedia)
			if st := r.status(); st.State != tape.StateLoaded {
				t.Errorf("%+v", st)
			}
		})
	}
}

// TestIncompleteFile cannot remove the rest of a file that was aborted. No index may
// follow then.
func TestIncompleteFile(t *testing.T) {
	r, v := mountedRig(t)
	r.fault("remove", syscall.EINVAL)
	w, err := v.Create(t.Context(), "a", time.Time{})
	r.must(err)
	w.Abort()
	r.want("Sync", v.Sync(), tape.ErrMedia)
	r.want("Unmount", v.Unmount(), tape.ErrMedia)
}

func TestHangingLTFS(t *testing.T) {
	for _, what := range []string{"write", "sync", "read", "walk", "unmount"} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, v := mountedRig(t)
				r.write(v, "a", "x")
				if what == "walk" {
					r.must(v.Unmount())
					goOn := r.hang(what)
					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					defer cancel()
					time.AfterFunc(time.Minute, goOn)
					_, err := r.Mount(ctx, tape.ReadWrite)
					r.want("Mount", err, context.DeadlineExceeded)

					r.hang(what)
					_, err = r.Mount(t.Context(), tape.ReadWrite)
					r.want("Mount", err, tape.ErrDriveGone)
					r.ltfs.on(nil)
					r.mountTape(tape.ReadWrite)
					return
				}
				if what == "read" {
					r.must(v.Sync()) // with nothing to lose, Unmount says how LTFS has ended
				}
				r.hang(what)
				begun := time.Now()
				var err error
				limit := callLimit
				switch what {
				case "write":
					err = writeTo(t.Context(), v, "b", "x")
				case "sync":
					err = v.Sync()
				case "read":
					var f io.ReadCloser
					f, err = v.Open(t.Context(), "a", 0, 1)
					r.must(err)
					_, err = io.ReadAll(f)
					f.Close()
				case "unmount":
					err = v.Unmount()
					limit = unmountLimit
				}
				r.want(what, err, tape.ErrDriveGone)
				if took := time.Since(begun); took != limit {
					t.Errorf("that took %v, want %v", took, limit)
				}
				if what != "unmount" {
					err := v.Unmount()
					r.want("Unmount", err, tape.ErrDriveGone)
					if errors.Is(err, tape.ErrProgramEnded) {
						t.Errorf("Unmount = %v, but LTFS did not end by itself", err)
					}
				}
				r.loadedTape()
			})
		})
	}
}

// TestCancelWhileLTFSHangs ends a job at once, although LTFS does not answer. The
// abandoned call must not disturb what comes next, and must not use a buffer that
// belongs to the caller again.
func TestCancelWhileLTFSHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		ctx, cancel := context.WithCancel(t.Context())
		w, err := v.Create(ctx, "new/a", time.Time{})
		r.must(err)
		goOn := r.hang("write")
		begun := time.Now()
		time.AfterFunc(time.Second, cancel)
		p := []byte("content")
		_, err = w.Write(p)
		r.want("Write", err, context.Canceled)
		r.want("Close", w.Close(), context.Canceled)
		clear(p)
		if took := time.Since(begun); took != time.Second {
			t.Errorf("that took %v", took)
		}
		time.AfterFunc(time.Minute, goOn)
		r.must(v.Sync()) // waits for it
		if r.ltfs.wrote != "content" {
			t.Errorf("the abandoned call wrote %q, so it has used the buffer of the caller", r.ltfs.wrote)
		}
		r.write(v, "new", "x") // the folder of the other one is gone
		r.wantPaths(v, "new")
		r.must(v.Unmount())
		if got := r.onTape(); !slices.Equal(got, []string{"new"}) {
			t.Errorf("on the tape is %q", got)
		}

		// Unmount waits for an abandoned read.
		v = r.mountTape(tape.ReadOnly)
		goOn = r.hang("read")
		ctx, cancel = context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		f, err := v.Open(ctx, "new", 0, tape.ToEnd)
		r.must(err)
		_, err = f.Read(make([]byte, 1))
		r.want("Read", err, context.DeadlineExceeded)
		f.Close()
		time.AfterFunc(time.Minute, goOn)
		begun = time.Now()
		r.must(v.Unmount())
		if took := time.Since(begun); took != time.Minute {
			t.Errorf("Unmount took %v", took)
		}
	})
}

// TestUsageWhileLTFSIsBusy asks for the free space while LTFS writes an index.
func TestUsageWhileLTFSIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		before, err := v.Usage()
		r.must(err)
		goOn := r.hang("usage")
		for range 3 {
			begun := time.Now()
			got, err := v.Usage()
			if err != nil || got != before || time.Since(begun) != usageWait {
				t.Errorf("Usage = %+v, %v after %v", got, err, time.Since(begun))
			}
		}
		if calls := r.ltfs.called(); len(calls) != 2 {
			t.Errorf("LTFS was asked %d times, want one question to be open at a time", len(calls)-1)
		}
		goOn()
	})
}

// slowUnmount lets the unmount take 20 seconds, as LTFS needs for its last index. The mount is gone from
// the beginning of that, so a question finds what TestUsageWhileLTFSEnds finds. log is what the drive logs.
func (r *rig) slowUnmount() (log *lockedBuffer) {
	log = &lockedBuffer{}
	r.log = slog.New(slog.NewTextHandler(io.MultiWriter(log, r.t.Output()), nil))
	var gone atomic.Bool
	r.ltfs.on(func(what string) error {
		switch {
		case what == "unmount":
			gone.Store(true)
			<-time.After(20 * time.Second) // of the fake clock: such an unmount belongs into a bubble
		case what == "mount":
			gone.Store(false)
		case what == "usage" && gone.Load():
			return tape.ErrUnmounted
		}
		return nil
	})
	return log
}

// ask asks for the free space every 5 seconds until stop, as the agent for a drive in another computer
// does, also while a job unmounts the tape.
func (r *rig) ask(v tape.Volume) (stop func()) {
	ctx, cancel := context.WithCancel(r.t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			if _, err := v.Usage(); err != nil && !errors.Is(err, tape.ErrUnmounted) {
				r.t.Errorf("Usage: %v", err)
			}
		}
	}()
	return func() { cancel(); <-ended }
}

const lossInLog = "the mounted volume is lost"

// TestUsageDuringUnmount asks for the free space while the volume itself unmounts the tape. That is no loss.
func TestUsageDuringUnmount(t *testing.T) {
	for _, synced := range []bool{true, false} {
		t.Run(fmt.Sprintf("synced %t", synced), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, v := mountedRig(t)
				log := r.slowUnmount()
				r.write(v, "a", "x")
				if synced {
					r.must(v.Sync())
				}
				stop := r.ask(v)
				err := v.Unmount()
				stop()
				r.must(err)
				if strings.Contains(log.String(), lossInLog) {
					t.Error("the log has a loss")
				}
				if !strings.Contains(log.String(), "unmounting the tape") {
					t.Error("the log does not say that the tape is unmounted")
				}
				if got := r.onTape(); !slices.Equal(got, []string{"a"}) {
					t.Errorf("on the tape: %q", got)
				}
			})
		})
	}
	t.Run("full tape", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r, v := mountedRig(t)
			log := r.slowUnmount()
			content := strings.Repeat("x", 2*reserve)
			r.write(v, "a", content)
			r.tape.set(func() { r.tape.capacity = r.tape.used - reserve })
			begun := time.Now()
			stop := r.ask(v)
			err := v.Sync() // unmounts the tape and mounts it again
			stop()
			r.must(err)
			if took := time.Since(begun); took != 20*time.Second {
				t.Errorf("Sync took %v, so it has not unmounted the tape", took)
			}
			if strings.Contains(log.String(), lossInLog) {
				t.Error("the log has a loss")
			}
			if got := r.read(v, "a"); got != content {
				t.Error("the content is different")
			}
			r.ltfs.called()
			_, err = v.Usage()
			r.must(err)
			if got := r.ltfs.called(); !slices.Equal(got, []string{"usage"}) {
				t.Errorf("LTFS was called for %q, want a question again after the mount", got)
			}
			r.must(v.Unmount())
		})
	})
}

// TestUnmountWaitsForUsage unmounts the tape while LTFS has not answered yet.
func TestUnmountWaitsForUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		goOn := r.hang("usage")
		_, err := v.Usage()
		r.must(err)
		r.ltfs.called()
		time.AfterFunc(time.Minute, func() {
			r.wantCalls() // not even the unmount
			goOn()
		})
		r.must(v.Unmount())
		r.wantCalls("unmount")
	})
}

// TestLossThatUsageFinds has an LTFS that ends without this volume.
func TestLossThatUsageFinds(t *testing.T) {
	t.Run("before the unmount", func(t *testing.T) {
		r, v := mountedRig(t)
		log := r.slowUnmount()
		r.write(v, "a", "x")
		r.ltfs.session.kill()
		_, err := v.Usage()
		r.want("Usage", err, tape.ErrProgramEnded)
		if strings.Count(log.String(), lossInLog) != 1 {
			t.Error("the log does not have the loss once")
		}
		r.ltfs.on(nil)
		r.want("Unmount", v.Unmount(), tape.ErrProgramEnded)
	})
	t.Run("by somebody else", func(t *testing.T) {
		r, v := mountedRig(t)
		log := r.slowUnmount()
		r.write(v, "a", "x")
		r.fault("usage", tape.ErrUnmounted)
		_, err := v.Usage()
		r.want("Usage", err, tape.ErrProgramEnded)
		if strings.Count(log.String(), lossInLog) != 1 {
			t.Error("the log does not have the loss once")
		}
		r.want("Unmount", v.Unmount(), tape.ErrProgramEnded)
	})
	t.Run("during the unmount", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r, v := mountedRig(t)
			r.slowUnmount()
			r.write(v, "a", "x")
			stop := r.ask(v)
			time.AfterFunc(12*time.Second, func() { r.ltfs.session.kill() })
			err := v.Unmount()
			stop()
			r.want("Unmount", err, tape.ErrProgramEnded)
			if r.known != nil {
				t.Error("the drive still believes that the tape was unmounted properly")
			}
		})
	})
}

// TestFullTape writes until LTFS takes nothing more, also no index.
func TestFullTape(t *testing.T) {
	r, v := mountedRig(t)
	r.tape.set(func() { r.tape.capacity = r.tape.used + 100_000 })
	chunk := strings.Repeat("x", 30_000)
	var written []string
	for i := 0; ; i++ {
		name := fmt.Sprintf("new %d/file", i)
		err := writeTo(t.Context(), v, name, chunk)
		if errors.Is(err, tape.ErrNoSpace) {
			break
		}
		r.must(err)
		written = append(written, name)
	}
	if len(written) != 3 {
		t.Fatalf("%d files fit", len(written))
	}
	if u, err := v.Usage(); err != nil || u.Free != 0 {
		t.Errorf("Usage = %+v, %v", u, err)
	}
	r.want("Create", writeTo(t.Context(), v, "a", ""), tape.ErrNoSpace)
	r.must(v.Sync()) // LTFS still writes indexes
	r.must(v.Rename(written[0], "new 1/renamed"))
	written[0] = "new 1/renamed"
	slices.Sort(written)

	// Now it does not.
	r.tape.set(func() { r.tape.capacity = r.tape.used - reserve })
	r.ltfs.called()
	r.must(v.Sync())
	r.wantCalls("sync", "unmount", "mount", "mount")
	if !r.ltfs.last.ReadOnly || r.ltfs.last.Sync != SyncManually {
		t.Errorf("mounted with %+v", r.ltfs.last)
	}
	if got := r.onTape(); !slices.Equal(got, written) {
		t.Errorf("on the tape: %q, want %q", got, written)
	}
	r.must(v.Sync())
	r.want("Create", writeTo(t.Context(), v, "a", ""), tape.ErrNoSpace)
	r.want("Remove", v.Remove(written[0]), tape.ErrNoSpace)
	if got := r.read(v, written[0]); got != chunk {
		t.Error("the content is different")
	}
	if f, err := v.Stat(written[0]); err != nil || f.Position.Block == 0 {
		t.Errorf("%+v, %v", f, err)
	}
	r.must(v.SetLabel("PS5 Vol. 3, full")) // the chip has room
	r.must(v.Unmount())
	if got := r.loadedTape(); got.Content != tape.ContentVolume || got.Label != "PS5 Vol. 3, full" {
		t.Errorf("%+v", got)
	}
}

// TestFullTapeThatDoesNotMountAgain must not say that the sync worked: the volume cannot
// be used, although everything is on the tape.
func TestFullTapeThatDoesNotMountAgain(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "a", "x")
	r.ltfs.on(func(what string) error {
		switch what {
		case "sync":
			return tape.ErrNoSpace
		case "mount":
			return errors.New("no")
		}
		return nil
	})
	r.want("Sync", v.Sync(), tape.ErrDriveGone)
	r.want("Unmount", v.Unmount(), tape.ErrDriveGone)
	r.ltfs.on(nil)
	r.wantPaths(r.mountTape(tape.ReadOnly), "a")
}

// TestFullTapeThatTakesLong gives the unmount within a Sync as much time as any other unmount.
func TestFullTapeThatTakesLong(t *testing.T) {
	for _, takes := range []time.Duration{callLimit + time.Hour, unmountLimit + time.Hour} {
		t.Run(takes.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, v := mountedRig(t)
				r.write(v, "a", "x")
				first := r.ltfs.session
				r.ltfs.on(func(what string) error {
					switch what {
					case "sync":
						return tape.ErrNoSpace
					case "unmount", "stop":
						select {
						case <-time.After(takes):
						case <-first.end:
						}
					}
					return nil
				})
				begun := time.Now()
				err := v.Sync()
				if takes < unmountLimit {
					r.must(err)
				} else {
					r.want("Sync", err, tape.ErrDriveGone)
				}
				if took, want := time.Since(begun), min(takes, unmountLimit); took != want {
					t.Errorf("Sync took %v, want %v", took, want)
				}
				r.ltfs.on(nil)
				if err := v.Unmount(); (err == nil) != (takes < unmountLimit) {
					t.Errorf("Unmount = %v", err)
				}
			})
		})
	}
}

// TestUnmountWithVisitors has somebody in a shell in the folder of the tape.
func TestUnmountWithVisitors(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "a", "x")
	r.fault("unmount", tape.ErrBusy)
	r.must(v.Unmount())
	r.wantCalls("unmount", "stop")
	if got := r.onTape(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("on the tape: %q", got)
	}
}

// TestTapeThatStaysMounted refuses every way to end LTFS but the last one. The drive must
// be free after that.
func TestTapeThatStaysMounted(t *testing.T) {
	r, v := mountedRig(t)
	r.ltfs.on(func(what string) error {
		if what == "unmount" || what == "stop" {
			return syscall.EPERM
		}
		return nil
	})
	r.want("Unmount", v.Unmount(), tape.ErrDriveGone)
	r.wantCalls("unmount", "stop", "kill", "stop")
	r.ltfs.on(nil)
	r.loadedTape()
}

// TestFailedUnmount must tell the job that its files may be missing.
func TestFailedUnmount(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "a", "x")
	failure := fmt.Errorf("%w: %w", ErrIndexNotWritten, tape.ErrMedia)
	r.ltfs.on(func(what string) error {
		if what == "unmount" {
			r.ltfs.session.kill() // it ends, but not well
			return failure
		}
		return nil
	})
	r.want("Unmount", v.Unmount(), tape.ErrMedia)
	if r.known != nil {
		t.Error("the drive still believes that the tape was unmounted properly")
	}
}

// TestVolumeThatSomebodyElseUnmounts is TestUnmountAfterSomebodyElse for the volume. The job must look
// at the tape again, as after every error of the drive, and must not end.
func TestVolumeThatSomebodyElseUnmounts(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "a", "x")
	r.ltfs.on(func(what string) error {
		switch what {
		case "unmount":
			return syscall.EINVAL
		case "stop":
			r.ltfs.on(nil)
			return errors.Join(tape.ErrUnmounted, r.ltfs.session.Stop(t.Context())) // LTFS has written the index
		}
		return nil
	})
	r.want("Unmount", v.Unmount(), tape.ErrDriveGone)
	r.wantPaths(r.mountTape(tape.ReadWrite), "a")
}

// TestMountedTree uses real directories in place of a tape.
func TestMountedTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mnt")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(dir, 0o755))
	root, err := os.OpenRoot(dir)
	must(err)
	k := &fakeKernel{}
	tr := mountedTree{dir: dir, root: root, kernel: k}
	must(tr.sameFolder())

	must(tr.mkdir("a"))
	f, err := tr.create("a/b")
	must(err)
	_, err = f.Write([]byte("content"))
	must(err)
	must(f.Close())
	if f, err := tr.create("a/b"); !errors.Is(err, fs.ErrExist) || f != nil {
		t.Errorf("create = %v, %v", f, err)
	}
	when := time.Date(2025, 12, 18, 10, 0, 0, 0, time.UTC)
	must(tr.setTime("a/b", when))
	must(tr.rename("a/b", "a/c"))
	f, err = tr.open("a/c")
	must(err)
	b := make([]byte, 3)
	if _, err := f.ReadAt(b, 4); err != nil || string(b) != "ent" {
		t.Errorf("read %q, %v", b, err)
	}
	must(f.Close())
	must(os.Symlink("c", filepath.Join(dir, "a/link")))
	var seen []string
	must(tr.walk(t.Context(), func(name string, info fs.FileInfo) error {
		seen = append(seen, fmt.Sprintf("%s %v", name, info.Mode().Type()))
		if name == "a/c" && (!info.ModTime().Equal(when) || fileNumber(info) == 0) {
			t.Errorf("%v, number %d", info.ModTime(), fileNumber(info))
		}
		return nil
	}))
	if want := []string{"a d---------", "a/c ----------", "a/link L---------"}; !slices.Equal(seen, want) {
		t.Errorf("walk saw %q, want %q", seen, want)
	}
	if _, err := tr.create("a/../../outside"); err == nil {
		t.Error("a path can leave the tape")
	}

	// The tape goes away, and the empty mountpoint is in its place.
	must(os.Rename(dir, dir+".tape"))
	must(os.Mkdir(dir, 0o755))
	if err := tr.sameFolder(); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("sameFolder = %v", err)
	}
	tr.mkdir("late")
	if f, err := tr.create("late file"); err == nil {
		f.Write([]byte("x"))
		f.Close()
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("written to the disk below the mountpoint: %v, %v", left, err)
	}
	must(tr.close())
	if _, err := tr.create("x"); err == nil {
		t.Error("create after close")
	}
}

// TestBigFile is larger than one transfer.
func TestBigFile(t *testing.T) {
	r, v := mountedRig(t)
	content := bytes.Repeat([]byte("0123456789abcdef"), transfer/16*2+1)
	w, err := v.Create(t.Context(), "big", time.Time{})
	r.must(err)
	n, err := io.Copy(w, bytes.NewReader(content))
	r.must(err)
	r.must(w.Close())
	if n != int64(len(content)) || r.read(v, "big") != string(content) {
		t.Errorf("the content is different; %d bytes copied", n)
	}
	// One that comes back too short.
	r.tape.set(func() { r.ltfs.session.now.files["big"].data = content[:transfer+5] })
	f, err := v.Open(t.Context(), "big", 0, tape.ToEnd)
	r.must(err)
	defer f.Close()
	got, err := io.ReadAll(f)
	r.want("ReadAll", err, tape.ErrMedia)
	if len(got) != transfer {
		t.Errorf("%d bytes", len(got))
	}
}
