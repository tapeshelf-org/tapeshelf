package scsi

import (
	"errors"
	"sync"
	"time"
)

// Request is one SCSI command. At most one of In and Out is used.
type Request struct {
	CDB     []byte
	In      int           // how many bytes the drive may return
	Out     []byte        // the bytes to send to the drive
	Timeout time.Duration // 0 means commandTimeout, for a Device
}

// Response is what came back. Nothing in it has been checked.
type Response struct {
	Data   []byte // the bytes that the drive returned, at most Request.In
	Status byte   // SCSI status
	Host   uint16 // host_status of the sg driver
	Driver uint16 // driver_status of the sg driver
	Sense  []byte
}

// Transport carries one command to the drive. An error means that the command
// was not carried out or that its outcome is unknown; a drive that refuses a
// command answers with a Response.
type Transport interface {
	Do(Request) (Response, error)
	Close() error
}

// commandTimeout is the 60 seconds that [LTFS] gives the commands that do not move
// the tape (sg_tape.c). Shorter is worse than longer: see the package comment.
const commandTimeout = 60 * time.Second

// Device is one tape drive. Its methods can be called from several goroutines;
// the commands run one after another.
type Device struct {
	mu       sync.Mutex
	t        Transport
	writable bool
}

// New returns a Device that uses t. It cannot write; see NewWritable.
func New(t Transport) *Device { return &Device{t: t} }

// NewWritable is New for a Device whose WriteLabel works.
func NewWritable(t Transport) *Device { return &Device{t: t, writable: true} }

// Open opens a SCSI generic device such as /dev/sg1. It sends no command.
// WriteLabel returns ErrReadOnly on it.
func Open(path string) (*Device, error) {
	t, err := openSG(path)
	if err != nil {
		return nil, err
	}
	return New(t), nil
}

// OpenWritable is Open for a Device whose WriteLabel works. Only the code that
// labels tapes calls it.
func OpenWritable(path string) (*Device, error) {
	t, err := openSG(path)
	if err != nil {
		return nil, err
	}
	return NewWritable(t), nil
}

// Close closes the device. It also returns the first error of the recorder, if
// Record was called.
func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.t == nil {
		return nil
	}
	err := d.t.Close()
	d.t = nil
	return err
}

// do sends one command and turns everything but success into an *Error.
func (d *Device) do(r Request) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	op := commandName(r.CDB)
	if d.t == nil {
		return nil, &Error{Op: op, Kind: ErrNoDevice, Detail: "the device is closed"}
	}
	if r.Timeout == 0 {
		r.Timeout = commandTimeout
	}
	resp, err := d.t.Do(r)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, err
		}
		return nil, &Error{Op: op, Kind: ErrTransport, Err: err}
	}
	if err := check(op, resp); err != nil {
		return nil, err
	}
	return resp.Data[:min(len(resp.Data), r.In)], nil
}

// Operation codes ([HP5] "Commands", table of supported commands).
const (
	opTestUnitReady  = 0x00
	opRead6          = 0x08
	opInquiry        = 0x12
	opLoadUnload     = 0x1B
	opPreventAllow   = 0x1E
	opLogSense       = 0x4D
	opModeSense10    = 0x5A
	opReadAttribute  = 0x8C
	opWriteAttribute = 0x8D
	opLocate16       = 0x92
)

func commandName(cdb []byte) string {
	if len(cdb) == 0 {
		return "empty command"
	}
	switch cdb[0] {
	case opTestUnitReady:
		return "TEST UNIT READY"
	case opInquiry:
		return "INQUIRY"
	case opRead6:
		return "READ"
	case opLoadUnload:
		return "LOAD UNLOAD"
	case opPreventAllow:
		return "PREVENT ALLOW MEDIUM REMOVAL"
	case opLocate16:
		return "LOCATE"
	case opLogSense:
		return "LOG SENSE"
	case opModeSense10:
		return "MODE SENSE"
	case opReadAttribute:
		return "READ ATTRIBUTE"
	case opWriteAttribute:
		return "WRITE ATTRIBUTE"
	}
	return "unknown command"
}
