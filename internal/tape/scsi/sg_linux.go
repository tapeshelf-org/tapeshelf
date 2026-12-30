package scsi

import (
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// From [SG] sg.h. golang.org/x/sys has no definitions for the sg driver.
const (
	sgIO            = 0x2285
	sgInterfaceID   = 'S'
	sgDxferNone     = -1
	sgDxferToDev    = -2
	sgDxferFromDev  = -3
	sgMajor         = 21  // SCSI_GENERIC_MAJOR, include/uapi/linux/major.h
	maxSenseLength  = 252 // the most that SPC-4 allows
	maxCDBLength    = 16  // of the commands in this package
	maxTransferSize = 1 << 20
)

// sgIOHdr is struct sg_io_hdr.
type sgIOHdr struct {
	interfaceID    int32
	dxferDirection int32
	cmdLen         uint8
	mxSbLen        uint8
	iovecCount     uint16
	dxferLen       uint32
	dxferp         unsafe.Pointer
	cmdp           unsafe.Pointer
	sbp            unsafe.Pointer
	timeout        uint32 // milliseconds
	flags          uint32
	packID         int32
	usrPtr         unsafe.Pointer
	status         uint8
	maskedStatus   uint8
	msgStatus      uint8
	sbLenWr        uint8
	hostStatus     uint16
	driverStatus   uint16
	resid          int32
	duration       uint32
	info           uint32
}

type sgTransport struct{ fd int }

// openFlags has O_RDWR because the kernel otherwise lets only a list of commands
// through, and those for the cartridge memory are not on it (scsi_cmd_allowed in
// drivers/scsi/scsi_ioctl.c). It has O_EXCL, as LTFS does, so that only one program at a
// time has the device: two that move the tape would read each other's blocks, and one of
// them could take a tape with data for a blank one. It has O_NONBLOCK because the call
// would otherwise wait for as long as another program has the device; with it, the call
// fails with EBUSY ([SG] sg.c, sg_open).
const openFlags = unix.O_RDWR | unix.O_EXCL | unix.O_NONBLOCK | unix.O_CLOEXEC

func openSG(path string) (Transport, error) {
	op := "open " + path
	// Look before opening: opening and closing /dev/st* rewinds the tape.
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return nil, openError(op, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || unix.Major(uint64(st.Rdev)) != sgMajor {
		return nil, &Error{Op: op, Kind: ErrNotSG}
	}
	for {
		fd, err := unix.Open(path, openFlags, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, openError(op, err)
		}
		return &sgTransport{fd: fd}, nil
	}
}

func openError(op string, err error) error {
	kind := ErrTransport
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ENXIO), errors.Is(err, unix.ENODEV):
		kind = ErrNoDevice
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
		kind = ErrPermission
	case errors.Is(err, unix.EBUSY):
		kind = ErrBusy
	}
	return &Error{Op: op, Kind: kind, Err: err}
}

func (t *sgTransport) Close() error { return unix.Close(t.fd) }

func (t *sgTransport) Do(r Request) (Response, error) {
	op := commandName(r.CDB)
	if len(r.CDB) == 0 || len(r.CDB) > maxCDBLength || r.In < 0 || r.In > maxTransferSize ||
		len(r.Out) > maxTransferSize || (r.In > 0 && len(r.Out) > 0) || r.Timeout < time.Millisecond {
		return Response{}, fmt.Errorf("%s: invalid request", op)
	}
	sense := make([]byte, maxSenseLength)
	data := r.Out
	hdr := &sgIOHdr{
		interfaceID:    sgInterfaceID,
		dxferDirection: sgDxferNone,
		cmdLen:         uint8(len(r.CDB)),
		mxSbLen:        maxSenseLength,
		timeout:        uint32(r.Timeout.Milliseconds()),
	}
	// The kernel follows the pointers in hdr, which the garbage collector does
	// not know about.
	var pin runtime.Pinner
	defer pin.Unpin()
	point := func(b []byte) unsafe.Pointer {
		p := unsafe.Pointer(&b[0])
		pin.Pin(p)
		return p
	}
	if r.In > 0 {
		data = make([]byte, r.In)
		hdr.dxferDirection = sgDxferFromDev
	} else if len(data) > 0 {
		hdr.dxferDirection = sgDxferToDev
	}
	if len(data) > 0 {
		hdr.dxferLen = uint32(len(data))
		hdr.dxferp = point(data)
	}
	hdr.cmdp = point(r.CDB)
	hdr.sbp = point(sense)

	var errno unix.Errno
	if err := withoutSignals(func() {
		_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(t.fd), sgIO, uintptr(unsafe.Pointer(hdr)))
	}); err != nil {
		return Response{}, &Error{Op: op, Kind: ErrTransport, Detail: "cannot block signals, command not sent", Err: err}
	}
	if errno != 0 {
		return Response{}, ioctlError(op, errno)
	}
	resp := Response{
		Status: hdr.status,
		Host:   hdr.hostStatus,
		Driver: hdr.driverStatus,
		Sense:  sense[:min(int(hdr.sbLenWr), len(sense))],
	}
	if r.In > 0 {
		resp.Data = data[:transferred(r.In, hdr.resid)]
	}
	return resp, nil
}

// transferred is the number of bytes that arrived. resid is the number of those
// that did not; host adapters are known to report nonsense in it.
func transferred(asked int, resid int32) int {
	return asked - min(max(int(resid), 0), asked)
}

func ioctlError(op string, errno unix.Errno) error {
	kind := ErrTransport
	switch errno {
	case unix.ENXIO, unix.ENODEV:
		kind = ErrNoDevice
	case unix.EPERM, unix.EACCES:
		kind = ErrPermission
	case unix.EBUSY, unix.EAGAIN, unix.EDOM: // EDOM: too many commands waiting
		kind = ErrBusy
	case unix.ENOTTY, unix.EINVAL:
		kind = ErrNotSG
	}
	return &Error{Op: op, Kind: kind, Err: errno}
}

// withoutSignals runs f on a thread that receives no signals. SG_IO waits
// interruptibly: a signal makes it return while the drive still works on the
// command, and because Go installs its handlers with SA_RESTART, the kernel
// then starts the ioctl again and the drive gets the command twice ([SG] sg.c,
// sg_ioctl_common). Go sends itself signals all the time. A second LOG SENSE
// would find the TapeAlert flags that the first one cleared.
func withoutSignals(f func()) error {
	runtime.LockOSThread()
	var all, old unix.Sigset_t
	for i := range all.Val {
		all.Val[i] = ^all.Val[i]
	}
	if err := unix.PthreadSigmask(unix.SIG_BLOCK, &all, &old); err != nil {
		runtime.UnlockOSThread()
		return err
	}
	f()
	if err := unix.PthreadSigmask(unix.SIG_SETMASK, &old, nil); err != nil {
		// The goroutine stays on this thread, so that no other one gets it.
		return nil
	}
	runtime.UnlockOSThread()
	return nil
}
