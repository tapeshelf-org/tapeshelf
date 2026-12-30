package scsi

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The offsets are those that a C compiler gives struct sg_io_hdr of scsi/sg.h
// on amd64 and arm64.
func TestHeaderLayout(t *testing.T) {
	var h sgIOHdr
	for _, f := range []struct {
		name      string
		got, want uintptr
	}{
		{"size", unsafe.Sizeof(h), 88},
		{"interface_id", unsafe.Offsetof(h.interfaceID), 0},
		{"dxfer_direction", unsafe.Offsetof(h.dxferDirection), 4},
		{"cmd_len", unsafe.Offsetof(h.cmdLen), 8},
		{"mx_sb_len", unsafe.Offsetof(h.mxSbLen), 9},
		{"iovec_count", unsafe.Offsetof(h.iovecCount), 10},
		{"dxfer_len", unsafe.Offsetof(h.dxferLen), 12},
		{"dxferp", unsafe.Offsetof(h.dxferp), 16},
		{"cmdp", unsafe.Offsetof(h.cmdp), 24},
		{"sbp", unsafe.Offsetof(h.sbp), 32},
		{"timeout", unsafe.Offsetof(h.timeout), 40},
		{"flags", unsafe.Offsetof(h.flags), 44},
		{"pack_id", unsafe.Offsetof(h.packID), 48},
		{"usr_ptr", unsafe.Offsetof(h.usrPtr), 56},
		{"status", unsafe.Offsetof(h.status), 64},
		{"masked_status", unsafe.Offsetof(h.maskedStatus), 65},
		{"msg_status", unsafe.Offsetof(h.msgStatus), 66},
		{"sb_len_wr", unsafe.Offsetof(h.sbLenWr), 67},
		{"host_status", unsafe.Offsetof(h.hostStatus), 68},
		{"driver_status", unsafe.Offsetof(h.driverStatus), 70},
		{"resid", unsafe.Offsetof(h.resid), 72},
		{"duration", unsafe.Offsetof(h.duration), 76},
		{"info", unsafe.Offsetof(h.info), 80},
	} {
		if f.got != f.want {
			t.Errorf("%s: %d, want %d", f.name, f.got, f.want)
		}
	}
}

func TestOpenRefusals(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]error{
		filepath.Join(t.TempDir(), "sg0"): ErrNoDevice,
		file + "/sg0":                     ErrNoDevice,
		file:                              ErrNotSG,
		"/dev/null":                       ErrNotSG,
	} {
		if d, err := Open(path); !errors.Is(err, want) || d != nil {
			t.Errorf("Open(%s): %v, want %q", path, err, want)
		}
		if d, err := OpenWritable(path); !errors.Is(err, want) || d != nil {
			t.Errorf("OpenWritable(%s): %v, want %q", path, err, want)
		}
	}
}

// Without O_EXCL, two programs could move the tape at once, such as a drive agent and
// tapeshelf lab. Without O_NONBLOCK our open would wait until the other one is done, and
// without O_RDWR the kernel refuses the commands for the cartridge memory.
func TestOpenFlags(t *testing.T) {
	if want := unix.O_RDWR | unix.O_EXCL | unix.O_NONBLOCK | unix.O_CLOEXEC; openFlags != want {
		t.Errorf("open flags %#x, want %#x", openFlags, want)
	}
}

func TestErrnos(t *testing.T) {
	for errno, want := range map[unix.Errno]error{
		unix.EPERM: ErrPermission, unix.EACCES: ErrPermission, unix.EBUSY: ErrBusy,
		unix.ENXIO: ErrNoDevice, unix.ENODEV: ErrNoDevice, unix.EIO: ErrTransport,
	} {
		for _, err := range []error{openError("open", errno), ioctlError("INQUIRY", errno)} {
			if !errors.Is(err, want) || !errors.Is(err, errno) {
				t.Errorf("%v: %v, want %q", errno, err, want)
			}
			if InUse(err) != (errno == unix.EBUSY) {
				t.Errorf("%v: InUse = %v", errno, InUse(err))
			}
		}
	}
}

// /dev/null is not a SCSI device, so the kernel rejects the ioctl and no
// command goes anywhere.
func TestIoctlOnOtherDevice(t *testing.T) {
	fd, err := unix.Open("/dev/null", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	d := New(&sgTransport{fd: fd})
	if err := d.TestUnitReady(); !errors.Is(err, ErrNotSG) || !errors.Is(err, unix.ENOTTY) {
		t.Errorf("without data: %v", err)
	}
	if _, err := d.Attributes(0); !errors.Is(err, ErrNotSG) {
		t.Errorf("with data: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Error(err)
	}
}

func TestInvalidRequests(t *testing.T) {
	ok := Request{CDB: make([]byte, 6), Timeout: time.Second}
	for name, change := range map[string]func(*Request){
		"no CDB":        func(r *Request) { r.CDB = nil },
		"CDB too long":  func(r *Request) { r.CDB = make([]byte, 17) },
		"two ways":      func(r *Request) { r.In, r.Out = 1, []byte{1} },
		"negative":      func(r *Request) { r.In = -1 },
		"too much":      func(r *Request) { r.In = maxTransferSize + 1 },
		"no timeout":    func(r *Request) { r.Timeout = 0 },
		"too much data": func(r *Request) { r.Out = make([]byte, maxTransferSize+1) },
	} {
		r := ok
		change(&r)
		_, err := (&sgTransport{fd: -1}).Do(r)
		if err == nil || !strings.Contains(err.Error(), "invalid request") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTransferred(t *testing.T) {
	for _, tt := range []struct {
		asked int
		resid int32
		want  int
	}{{96, 0, 96}, {96, 26, 70}, {96, 96, 0}, {96, 200, 0}, {96, -5, 96}} {
		if got := transferred(tt.asked, tt.resid); got != tt.want {
			t.Errorf("transferred(%d, %d) = %d, want %d", tt.asked, tt.resid, got, tt.want)
		}
	}
}

func TestWithoutSignals(t *testing.T) {
	// The set of blocked signals of the calling thread; bit 0 is signal 1.
	blocked := func() uint64 {
		b, err := os.ReadFile("/proc/thread-self/status")
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(b), "SigBlk:\t")
		line, _, _ := strings.Cut(rest, "\n")
		mask, err := strconv.ParseUint(line, 16, 64)
		if err != nil {
			t.Fatal(err)
		}
		return mask
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	before := blocked()
	var during uint64
	if err := withoutSignals(func() { during = blocked() }); err != nil {
		t.Fatal(err)
	}
	// SIGKILL and SIGSTOP cannot be blocked. Rosetta, which runs amd64 programs
	// in Docker on a Mac, keeps SIGTRAP and SIGSEGV for itself; both come from
	// the thread's own instructions and so cannot arrive during the ioctl.
	const exempt = 1<<(unix.SIGKILL-1) | 1<<(unix.SIGSTOP-1) | 1<<(unix.SIGTRAP-1) | 1<<(unix.SIGSEGV-1)
	if during|exempt != ^uint64(0) {
		t.Errorf("not blocked during the call: %#x", ^(during | exempt))
	}
	if after := blocked(); after != before {
		t.Errorf("blocked after the call: %#x, before it: %#x", after, before)
	}
}
