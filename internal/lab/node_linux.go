package lab

import (
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

// From include/uapi/linux/mtio.h and major.h. golang.org/x/sys has neither.
const (
	mtIOCTop     = 0x40086d01 // _IOW('m', 1, struct mtop)
	mtWriteMarks = 5          // MTWEOF: waits until the data is on the tape
	mtRewind     = 6          // MTREW
	mtSetBlock   = 20         // MTSETBLK: 0 makes each write one block

	stMajor = 9
)

type mtOp struct {
	op    int16
	count int32
}

type stNode struct{ fd int }

func openTapeNode(path string, write bool) (tapeNode, error) {
	flags := unix.O_RDONLY
	if write {
		flags = unix.O_RDWR
	}
	fd, err := openNode(path, flags, stMajor)
	if err != nil {
		return nil, err
	}
	n := &stNode{fd}
	if err := n.do(mtSetBlock, 0); err != nil {
		return nil, errors.Join(fmt.Errorf("set the block size of %s: %w", path, err), n.close())
	}
	return n, nil
}

// openNode opens a character device with this major number, and nothing else.
func openNode(path string, flags int, major uint32) (int, error) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return -1, fmt.Errorf("%s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || major != 0 && unix.Major(uint64(st.Rdev)) != major {
		return -1, fmt.Errorf("%s is not a tape device", path)
	}
	// Without O_NONBLOCK the st driver refuses a drive that has no tape.
	for {
		fd, err := unix.Open(path, flags|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return -1, fmt.Errorf("open %s: %w", path, err)
		}
		return fd, nil
	}
}

func (n *stNode) do(op int16, count int32) error {
	arg := mtOp{op, count}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(n.fd), mtIOCTop, uintptr(unsafe.Pointer(&arg))); errno != 0 {
		return errno
	}
	return nil
}

func (n *stNode) read(size int) ([]byte, error) {
	b := make([]byte, size)
	got, err := unix.Read(n.fd, b)
	if err != nil {
		return nil, err
	}
	return b[:got], nil
}

func (n *stNode) write(p []byte) error {
	got, err := unix.Write(n.fd, p)
	if err == nil && got != len(p) {
		err = fmt.Errorf("only %d of %d bytes were written", got, len(p))
	}
	return err
}

func (n *stNode) writeMark() error { return n.do(mtWriteMarks, 1) }

func (n *stNode) rewind() error { return n.do(mtRewind, 1) }

func (n *stNode) close() error { return unix.Close(n.fd) }

// openRoute opens a drive for SCSI commands by a way that package scsi does not
// know: "bsg" or "nst".
func openRoute(route, path string) (*scsi.Device, error) {
	major := uint32(0) // bsg has no fixed number
	if route == "nst" {
		major = stMajor
	}
	fd, err := openNode(path, unix.O_RDWR, major)
	if err != nil {
		return nil, err
	}
	return scsi.New(&ioctlTransport{fd: fd, bsg: route == "bsg"}), nil
}

// ioctlTransport sends commands with the ioctl SG_IO. /dev/nst* takes the
// structure of the sg driver, and /dev/bsg/* a newer one.
type ioctlTransport struct {
	fd  int
	bsg bool
}

const (
	sgIO     = 0x2285
	senseMax = 252
)

// sgHeader is struct sg_io_hdr of scsi/sg.h.
type sgHeader struct {
	interfaceID    int32
	dxferDirection int32
	cmdLen         uint8
	mxSbLen        uint8
	iovecCount     uint16
	dxferLen       uint32
	dxferp         unsafe.Pointer
	cmdp           unsafe.Pointer
	sbp            unsafe.Pointer
	timeout        uint32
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

// bsgHeader is struct sg_io_v4 of linux/bsg.h. The kernel has numbers of 64 bits
// for the pointers, which are the same on the machines that the image runs on.
type bsgHeader struct {
	guard, protocol, subprotocol                   uint32
	requestLen                                     uint32
	request                                        unsafe.Pointer
	requestTag                                     uint64
	requestAttr, requestPriority, requestExtra     uint32
	maxResponseLen                                 uint32
	response                                       unsafe.Pointer
	doutIovecCount, doutLen, dinIovecCount, dinLen uint32
	doutp, dinp                                    unsafe.Pointer
	timeout, flags                                 uint32
	usrPtr                                         uint64
	spareIn                                        uint32
	driverStatus, transportStatus, deviceStatus    uint32
	retryDelay, info, duration, responseLen        uint32
	dinResid, doutResid                            int32
	generatedTag                                   uint64
	spareOut, padding                              uint32
}

func (t *ioctlTransport) Close() error { return unix.Close(t.fd) }

func (t *ioctlTransport) Do(r scsi.Request) (scsi.Response, error) {
	if len(r.CDB) == 0 || len(r.CDB) > 16 || len(r.Out) > 0 || r.In < 0 || r.In > 1<<20 {
		return scsi.Response{}, errors.New("this route only reads")
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	sense, data := make([]byte, senseMax), make([]byte, max(r.In, 1))
	pin.Pin(&sense[0])
	pin.Pin(&data[0])
	pin.Pin(&r.CDB[0])
	timeout := uint32(r.Timeout / time.Millisecond)

	if t.bsg {
		h := &bsgHeader{guard: 'Q', requestLen: uint32(len(r.CDB)), request: unsafe.Pointer(&r.CDB[0]),
			maxResponseLen: senseMax, response: unsafe.Pointer(&sense[0]), timeout: timeout}
		if r.In > 0 {
			h.dinLen, h.dinp = uint32(r.In), unsafe.Pointer(&data[0])
		}
		if err := t.ioctl(unsafe.Pointer(h)); err != nil {
			return scsi.Response{}, err
		}
		return scsi.Response{Data: data[:arrived(r.In, h.dinResid)], Status: byte(h.deviceStatus), Host: uint16(h.transportStatus),
			Driver: uint16(h.driverStatus), Sense: sense[:min(h.responseLen, senseMax)]}, nil
	}
	h := &sgHeader{interfaceID: 'S', dxferDirection: -1, cmdLen: uint8(len(r.CDB)), mxSbLen: senseMax,
		cmdp: unsafe.Pointer(&r.CDB[0]), sbp: unsafe.Pointer(&sense[0]), timeout: timeout}
	if r.In > 0 {
		h.dxferDirection, h.dxferLen, h.dxferp = -3, uint32(r.In), unsafe.Pointer(&data[0])
	}
	if err := t.ioctl(unsafe.Pointer(h)); err != nil {
		return scsi.Response{}, err
	}
	return scsi.Response{Data: data[:arrived(r.In, h.resid)], Status: h.status, Host: h.hostStatus,
		Driver: h.driverStatus, Sense: sense[:min(int(h.sbLenWr), senseMax)]}, nil
}

// ioctl blocks signals, because a signal would make the kernel send the command
// twice. withoutSignals in package scsi explains it.
func (t *ioctlTransport) ioctl(header unsafe.Pointer) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var all, old unix.Sigset_t
	for i := range all.Val {
		all.Val[i] = ^all.Val[i]
	}
	if err := unix.PthreadSigmask(unix.SIG_BLOCK, &all, &old); err != nil {
		return err
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(t.fd), sgIO, uintptr(header))
	if err := unix.PthreadSigmask(unix.SIG_SETMASK, &old, nil); err != nil {
		return err
	}
	if errno == unix.EPERM {
		return fmt.Errorf("the kernel refused the command; this route needs the capability SYS_RAWIO: %w", errno)
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func arrived(asked int, resid int32) int { return asked - min(max(int(resid), 0), asked) }

// getAttribute reads an extended attribute. LTFS has no more than 64 KiB for one,
// and it reads beyond a buffer that is too small for a log page.
func getAttribute(path, name string) ([]byte, error) {
	b := make([]byte, 64<<10)
	for {
		n, err := unix.Getxattr(path, name, b)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		return b[:n], nil
	}
}

func setAttribute(path, name, value string) error {
	return unix.Setxattr(path, name, []byte(value), 0)
}

// filesystem names the kinds of filesystems that matter here.
func filesystem(path string) string {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return ""
	}
	switch uint32(s.Type) {
	case unix.OVERLAYFS_SUPER_MAGIC:
		return "overlay"
	case unix.TMPFS_MAGIC:
		return "tmpfs"
	case unix.NFS_SUPER_MAGIC:
		return "nfs"
	case unix.SMB2_SUPER_MAGIC, unix.CIFS_SUPER_MAGIC:
		return "cifs"
	case unix.FUSE_SUPER_MAGIC:
		return "fuse"
	}
	return fmt.Sprintf("%#x", uint32(s.Type))
}

// dropFromCache makes the next read of an open file come from the disk or the
// network. The kernel may ignore it.
func dropFromCache(fd uintptr) { _ = unix.Fadvise(int(fd), 0, 0, unix.FADV_DONTNEED) }

func kernelRelease() string {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return ""
	}
	return unix.ByteSliceToString(u.Release[:])
}
