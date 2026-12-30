package ltfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// mounted is a script for an ltfs that prints the rest of its recording when the
// tape is unmounted.
func mounted(output string) script { return script{Output: output, Until: "14029I"} }

func mountTape(t *testing.T, d *Device, k *fakeKernel, opts MountOptions) *Mount {
	t.Helper()
	opts.Dir = k.dir
	m, err := d.Mount(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMount(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	work := filepath.Join(d.stateDir, "work")
	k.wantArgs("-f", "-o", "devname=/dev/sg1", "-o", "work_directory="+work, "-o", "sync_type=unmount", "-o", "direct_io", k.dir)
	if _, err := os.Stat(work); err != nil {
		t.Error(err)
	}
	if m.Dir() != k.dir || m.Repaired() || m.Err() != nil {
		t.Errorf("Dir = %q, Repaired = %t, Err = %v", m.Dir(), m.Repaired(), m.Err())
	}

	v, err := m.Volume(t.Context())
	want := Volume{UUID: k.attributes["volumeUUID"], Name: volume, Serial: "T00001",
		Index: Index{Generation: 1, Position: tape.Position{Partition: "a", Block: 5}}}
	if v != want || err != nil {
		t.Errorf("Volume = %+v, %v; want %+v", v, err, want)
	}
	if u, err := m.Usage(t.Context()); u != k.usage || err != nil {
		t.Errorf("Usage = %+v, %v", u, err)
	}
	if _, err := d.Check(t.Context()); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("Check while mounted = %v, want ErrBusy", err)
	}

	index, err := m.Sync(t.Context())
	if want := (Index{Generation: 2, Position: tape.Position{Partition: "b", Block: 10}}); index != want || err != nil {
		t.Errorf("Sync = %+v, %v; want %+v", index, err, want)
	}

	if err := m.Unmount(t.Context()); err != nil {
		t.Fatal(err)
	}
	if k.syncs != 2 {
		t.Errorf("%d syncs, want another one before the unmount", k.syncs)
	}
	<-m.Done()
	if err := errors.Join(m.Err(), m.Unmount(t.Context()), m.Stop(t.Context())); err != nil {
		t.Errorf("after Unmount: %v", err)
	}
	if _, err := m.Sync(t.Context()); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("Sync after Unmount = %v, want ErrUnmounted", err)
	}
	if _, err := m.Usage(t.Context()); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("Usage after Unmount = %v, want ErrUnmounted", err)
	}
}

func TestMountArguments(t *testing.T) {
	d, _ := install(t, script{})
	d.backend = "file"
	for want, opts := range map[string]MountOptions{
		"sync_type=unmount direct_io ro": {ReadOnly: true},
		"sync_type=time@5 direct_io":     {Sync: SyncPeriodically, SyncInterval: 5 * time.Minute},
		"sync_type=close direct_io":      {Sync: SyncOnClose},
	} {
		opts.Dir = "/mnt/t"
		args, err := d.mountArgs(opts)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.ReplaceAll(strings.Join(args, " "), "-o ", "")
		if !strings.Contains(got, "tape_backend=file") || !strings.HasSuffix(got, want) {
			t.Errorf("arguments %q, want %q at the end", got, want)
		}
	}
	for _, opts := range []MountOptions{
		{}, {Dir: "mnt"}, {Dir: "/a\nb"}, {Dir: "/mnt", Sync: 9}, {Dir: "/mnt", Sync: SyncPeriodically},
		{Dir: "/mnt", Sync: SyncPeriodically, SyncInterval: 90 * time.Second},
	} {
		if _, err := d.Mount(t.Context(), opts); err == nil {
			t.Errorf("Mount accepted %+v", opts)
		}
	}
}

func TestMountRepaired(t *testing.T) {
	d, k := install(t, mounted("mount-repaired"))
	m := mountTape(t, d, k, MountOptions{ReadOnly: true})
	if !m.Repaired() {
		t.Error("Repaired = false, but LTFS wrote an index")
	}
	if _, err := m.Sync(t.Context()); !errors.Is(err, tape.ErrReadOnly) {
		t.Errorf("Sync = %v, want ErrReadOnly", err)
	}
	if err := m.Unmount(t.Context()); err != nil {
		t.Error(err)
	}
	if k.syncs != 0 {
		t.Error("Unmount synced a read-only mount")
	}
}

func TestMountOfAProtectedTape(t *testing.T) {
	d, k := install(t, mounted("mount-protected"))
	if _, err := d.Mount(t.Context(), MountOptions{Dir: k.dir}); !errors.Is(err, tape.ErrWriteProtected) {
		t.Errorf("Mount = %v, want ErrWriteProtected", err)
	}
	if err := syscall.Kill(k.pid(), 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("LTFS still runs: %v", err)
	}
	k.play(mounted("mount-protected"))
	if err := mountTape(t, d, k, MountOptions{ReadOnly: true}).Unmount(t.Context()); err != nil {
		t.Error(err)
	}
}

// Invented lines, after messages/bin_ltfs/root.txt and libltfs/root.txt.
func TestWhyReadOnly(t *testing.T) {
	for id, want := range map[string]error{
		"14073I": tape.ErrNoSpace, "14074I": tape.ErrNoSpace, "14078I": tape.ErrGeneration, "14071I": nil,
	} {
		if got := whyReadOnly([]Message{{ID: id}}); !errors.Is(got, want) {
			t.Errorf("whyReadOnly(%s) = %v, want %v", id, got, want)
		}
	}
	// After a write error LTFS also says that the tape is protected.
	if got := whyReadOnly([]Message{{ID: "11333I"}, {ID: "14019I"}}); !errors.Is(got, tape.ErrMedia) {
		t.Errorf("after a write error: %v, want ErrMedia", got)
	}
}

func TestMountpoint(t *testing.T) {
	d, k := install(t, script{Output: "mount-notempty"}) // exit status 0
	if _, err := d.Mount(t.Context(), MountOptions{Dir: k.dir}); err == nil || !strings.Contains(err.Error(), "mountpoint is not empty") {
		t.Errorf("Mount = %v, want the reason that FUSE gives", err)
	}

	k.play(mounted("mount"))
	stray := filepath.Join(k.dir, "stray")
	if err := os.WriteFile(stray, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Mount(t.Context(), MountOptions{Dir: k.dir}); err == nil || k.pid() != 0 {
		t.Errorf("Mount over files = %v", err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Error(err)
	}
}

// Something else ends LTFS while it mounts the tape. That is no failure of the tape, unless LTFS has
// said so before.
func TestLTFSEndsDuringTheMount(t *testing.T) {
	for _, tt := range []struct {
		name   string
		script script
		signal syscall.Signal
		dead   bool // the kernel says that the program behind the mountpoint is gone
		want   error
		not    error
	}{
		{"killed", script{Output: "mount", Until: "11005I"}, syscall.SIGKILL, false, tape.ErrProgramEnded, tape.ErrUnmounted},
		{"asked to end", script{Output: "mount-cancelled", Exit: 1, Until: "11005I"}, syscall.SIGTERM, false, tape.ErrProgramEnded, tape.ErrUnmounted},
		{"killed when the tape was ready", mounted("mount"), syscall.SIGKILL, true, tape.ErrProgramEnded, tape.ErrNoVolume},
		{"asked to end when the tape was ready", mounted("mount"), syscall.SIGTERM, true, tape.ErrProgramEnded, tape.ErrNoVolume},
		{"killed after it found damage", script{Output: "mount-needsrepair", Exit: 1, Until: "11220E"}, syscall.SIGKILL, false, tape.ErrNeedsRepair, tape.ErrDriveGone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, k := install(t, tt.script)
			if tt.dead {
				k.set(func() { k.err = syscall.ENOTCONN })
			}
			sent := make(chan struct{})
			go func() { defer close(sent); k.waitForPid(); k.signal(tt.signal) }()
			_, err := d.Mount(t.Context(), MountOptions{Dir: k.dir})
			<-sent
			if !errors.Is(err, tt.want) || errors.Is(err, tt.not) {
				t.Errorf("Mount = %v, want %v and not %v", err, tt.want, tt.not)
			}
			if again, err := d.lock(); err != nil {
				t.Errorf("the drive cannot be used: %v", err)
			} else {
				again.Close()
			}
		})
	}
}

// A tape that makes LTFS crash would do it each time, so a job must not wait and try again.
func TestFromOutside(t *testing.T) {
	const exited = syscall.WaitStatus(1 << 8) // status 1
	for _, tt := range []struct {
		status  syscall.WaitStatus
		message string
		want    bool
	}{
		{syscall.WaitStatus(syscall.SIGKILL), "", true},
		{syscall.WaitStatus(syscall.SIGTERM), "", true},
		{exited, "LTFS17159I Process was interrupted by user.", true},
		{syscall.WaitStatus(syscall.SIGSEGV), "", false},
		{syscall.WaitStatus(syscall.SIGABRT), "", false},
		{exited, "LTFS14013E Cannot mount the volume.", false},
		{0, "", false},
		{syscall.WaitStatus(syscall.SIGKILL), "LTFS12045E Cannot write block: backend call failed (-20400).", false},
	} {
		if got := fromOutside(tt.status, []Message{parseMessage(tt.message)}); got != tt.want {
			t.Errorf("fromOutside(%#x, %q) = %t, want %t", tt.status, tt.message, got, tt.want)
		}
	}
}

// The attributes tell whether LTFS is really there.
func TestMountWithoutLTFSBehindIt(t *testing.T) {
	d, k := install(t, mounted("mount"))
	delete(k.attributes, "volumeUUID")
	if _, err := d.Mount(t.Context(), MountOptions{Dir: k.dir}); err == nil {
		t.Error("Mount succeeded")
	}
	if err := syscall.Kill(k.pid(), 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("LTFS still runs: %v", err)
	}
}

func TestLTFSDies(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	k.set(func() { k.err = syscall.ENOTCONN })
	k.kill()
	<-m.Done()
	if err := m.Err(); !errors.Is(err, ErrExited) || !errors.Is(err, ErrIndexNotWritten) {
		t.Errorf("Err = %v, want ErrExited and ErrIndexNotWritten", err)
	}
	if _, err := m.Sync(t.Context()); !errors.Is(err, ErrExited) {
		t.Errorf("Sync = %v, want ErrExited", err)
	}
	if err := m.Unmount(t.Context()); !errors.Is(err, ErrExited) {
		t.Errorf("Unmount = %v, want ErrExited", err)
	}
}

// Somebody else runs umount, or sends SIGTERM.
func TestUnmountFromOutside(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	k.unmount(k.dir)
	if _, err := m.Sync(t.Context()); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("Sync = %v, want ErrUnmounted: it must not reach the directory below", err)
	}
	if k.syncs != 0 {
		t.Error("the sync went to the directory below the mountpoint")
	}
	if err := errors.Join(m.Err(), m.Unmount(t.Context())); err != nil {
		t.Errorf("the index is written, but: %v", err)
	}
}

// Unmount cannot sync such a tape. LTFS still writes the index, so umount has nothing to unmount, and
// Stop is what the volume tries next.
func TestUnmountAfterSomebodyElse(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	k.set(func() { k.unmounted, k.unmountErr = true, syscall.EINVAL })
	if err := m.Unmount(t.Context()); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("Unmount = %v, want EINVAL", err)
	}
	if err := m.Stop(t.Context()); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("Stop = %v, want ErrUnmounted", err)
	}
	if k.syncs != 0 {
		t.Error("the sync went to the directory below the mountpoint")
	}
}

func TestSyncErrors(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	for errno, want := range map[syscall.Errno]error{
		syscall.ENOSPC: tape.ErrNoSpace,
		syscall.EROFS:  tape.ErrMedia,
		syscall.EIO:    tape.ErrMedia,
		syscall.EFAULT: tape.ErrNoTape,
		syscall.EPERM:  syscall.EPERM,
	} {
		k.set(func() { k.syncErr = errno })
		if _, err := m.Sync(t.Context()); !errors.Is(err, want) || !errors.Is(err, errno) {
			t.Errorf("Sync with %v = %v, want %v", errno, err, want)
		}
	}
	// Near the end of the tape only the unmount writes the index, so this is no
	// failure.
	k.set(func() { k.syncErr = syscall.ENOSPC })
	if err := m.Unmount(t.Context()); err != nil {
		t.Errorf("Unmount of a full tape = %v", err)
	}
}

func TestUnmountReportsLostData(t *testing.T) {
	// The exit status is 0.
	d, k := install(t, mounted("mount-writeerror"))
	m := mountTape(t, d, k, MountOptions{})
	k.set(func() { k.syncErr = syscall.EROFS })
	err := m.Unmount(t.Context())
	if !errors.Is(err, ErrIndexNotWritten) || !errors.Is(err, tape.ErrMedia) || errors.Is(err, ErrExited) {
		t.Errorf("Unmount = %v, want ErrIndexNotWritten and ErrMedia", err)
	}
	if again := m.Unmount(t.Context()); again == nil || again.Error() != err.Error() {
		t.Errorf("the second Unmount = %v", again)
	}

	// The buffers did not reach the tape, and the index did. The line is invented
	// after the source.
	k.play(script{Text: "1 LTFS14029I Ready\n1 LTFS11034I Volume unmounted successfully.\n", Until: "14029I"})
	k.set(func() {
		k.unmounted, k.syncErr = false, syscall.ENOSPC
		k.onSync = func() {
			appendTo(t, d.path(logFile), "1 LTFS11325E Cannot flush the data (-1051).\n")
		}
	})
	m = mountTape(t, d, k, MountOptions{})
	if err := m.Unmount(t.Context()); !errors.Is(err, tape.ErrNoSpace) {
		t.Errorf("Unmount = %v, want ErrNoSpace", err)
	}
}

func appendTo(t *testing.T, path, text string) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		_, err = f.WriteString(text)
		f.Close()
	}
	if err != nil {
		t.Error(err)
	}
}

func TestUnmountOfABusyTape(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	k.set(func() { k.unmountErr = syscall.EBUSY })
	if err := m.Unmount(t.Context()); !errors.Is(err, tape.ErrBusy) {
		t.Errorf("Unmount = %v, want ErrBusy", err)
	}
	if _, err := m.Sync(t.Context()); err != nil {
		t.Errorf("Sync after a refused Unmount = %v", err)
	}
	// SIGTERM works in spite of open files.
	if err := m.Stop(t.Context()); err != nil {
		t.Errorf("Stop = %v", err)
	}
}

// An interruption never reaches LTFS while it writes the index.
func TestInterruptedSyncAndUnmount(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	release := make(chan struct{})
	started := make(chan struct{})
	k.set(func() {
		k.onSync = func() { started <- struct{}{}; <-release }
	})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-started; cancel() }()
	if _, err := m.Sync(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Sync = %v, want an interruption", err)
	}

	// The next calls wait for the sync that goes on.
	ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := m.Unmount(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Unmount during a sync = %v, want a deadline error", err)
	}
	if m.Err() != nil || k.unmounted {
		t.Errorf("the tape is not mounted any more: %v", m.Err())
	}
	close(release)
	k.set(func() { k.onSync = nil })
	if err := m.Unmount(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestInterruptedUnmountCanBeRepeated(t *testing.T) {
	// LTFS takes its time.
	d, k := install(t, script{Text: "1 LTFS14029I Ready\n1 LTFS11034I Volume unmounted successfully.\n", Until: "14029I", Deaf: true})
	m := mountTape(t, d, k, MountOptions{})
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := m.Unmount(ctx); !errors.Is(err, context.DeadlineExceeded) || !k.unmounted {
		t.Errorf("Unmount = %v, want a deadline error", err)
	}
	if err := syscall.Kill(k.pid(), 0); err != nil {
		t.Errorf("LTFS does not run any more: %v", err)
	}
	k.signal(syscall.SIGUSR1)
	if err := m.Unmount(t.Context()); err != nil {
		t.Error(err)
	}
}

// The mount is gone long before LTFS has written its last index. A question gets the same error then as
// after an unmount by somebody else, so nobody may ask during an unmount; see mountedVolume.endSession.
func TestUsageWhileLTFSEnds(t *testing.T) {
	d, k := install(t, script{Text: "1 LTFS14029I Ready\n1 LTFS11034I Volume unmounted successfully.\n", Until: "14029I", Deaf: true})
	m := mountTape(t, d, k, MountOptions{})
	k.unmount(k.dir)
	if _, err := m.Usage(t.Context()); !errors.Is(err, tape.ErrUnmounted) {
		t.Errorf("Usage = %v, want ErrUnmounted", err)
	}
	k.signal(syscall.SIGUSR1)
	if err := m.Unmount(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestFinishLeftover(t *testing.T) {
	t.Run("nothing", func(t *testing.T) {
		d, k := install(t, script{})
		if err := d.FinishLeftover(t.Context(), k.dir); err != nil {
			t.Error(err)
		}
	})

	// A second Device stands for the next process.
	start := func(t *testing.T, output string) (*Device, *fakeKernel, *Mount) {
		d, k := install(t, mounted(output))
		m := mountTape(t, d, k, MountOptions{})
		next := *d
		return &next, k, m
	}
	t.Run("mounted", func(t *testing.T) {
		d, k, old := start(t, "mount")
		if _, err := d.Mount(t.Context(), MountOptions{Dir: k.dir}); !errors.Is(err, tape.ErrBusy) {
			t.Errorf("Mount = %v, want ErrBusy", err)
		}
		if err := d.FinishLeftover(t.Context(), k.dir); err != nil || !k.unmounted || k.syncs != 1 {
			t.Errorf("FinishLeftover = %v, unmounted %t, %d syncs", err, k.unmounted, k.syncs)
		}
		<-old.Done()
	})
	t.Run("index not written", func(t *testing.T) {
		d, k, old := start(t, "mount-writeerror")
		if err := d.FinishLeftover(t.Context(), k.dir); !errors.Is(err, ErrIndexNotWritten) || !errors.Is(err, tape.ErrMedia) {
			t.Errorf("FinishLeftover = %v, want ErrIndexNotWritten and ErrMedia", err)
		}
		<-old.Done()
	})
	t.Run("busy and interrupted", func(t *testing.T) {
		d, k, old := start(t, "mount")
		k.set(func() { k.unmountErr = syscall.EBUSY })
		if err := d.FinishLeftover(t.Context(), k.dir); !errors.Is(err, tape.ErrBusy) {
			t.Errorf("FinishLeftover = %v, want ErrBusy", err)
		}
		// As if LTFS had not mounted the tape yet.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if err := d.FinishLeftover(ctx, k.dir+"2"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("FinishLeftover = %v, want a deadline error", err)
		}
		k.set(func() { k.unmountErr = nil })
		if err := old.Unmount(t.Context()); err != nil {
			t.Error(err)
		}
	})
}
