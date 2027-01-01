package tape

import "errors"

var (
	// ErrDriveGone means that the drive does not answer: it is switched off,
	// disconnected or broken.
	ErrDriveGone = errors.New("the tape drive is gone")
	// ErrProgramEnded means that LTFS ended before it was done, although the drive may be there: it
	// has crashed, or something else has ended it. To a job, that is an ErrDriveGone, because it has
	// to do the same, and only the text for the user is another one.
	ErrProgramEnded error = programEnded{}
	// ErrNoTape means that no tape is loaded, or that the tape of a mounted volume
	// left the drive.
	ErrNoTape = errors.New("no tape in the drive")
	// ErrBusy means that something else uses the drive or the volume.
	ErrBusy = errors.New("the tape drive is busy")
	// ErrInUse means that a program which is not this one uses the drive. Nothing was done
	// with the tape. It is an ErrBusy, and a job waits until the drive is free.
	ErrInUse error = inUse{}

	// ErrGeneration means that the drive cannot read the tape, or cannot write it
	// when the operation writes.
	ErrGeneration     = errors.New("the drive cannot use this tape generation")
	ErrWriteProtected = errors.New("the tape is write-protected")
	ErrNotBlank       = errors.New("the tape is not blank")
	ErrNoVolume       = errors.New("there is no volume on the tape")
	// ErrWrongTape means that another tape than the expected one is in the drive.
	ErrWrongTape = errors.New("another tape is in the drive")
	// ErrNeedsRepair means that the volume was not unmounted properly and cannot
	// be read before a ReadWrite mount has repaired it.
	ErrNeedsRepair = errors.New("the volume was not unmounted properly and needs repair")
	// ErrNoEnd means that the tape has no end of data, as after a power cut during a write; see EndMissing.
	// It is no ErrNeedsRepair: nothing may repair such a tape or write to it.
	ErrNoEnd = errors.New("the tape has no end of data, so nothing is written to it")

	// ErrMedia means that a part of the tape cannot be written or read.
	ErrMedia = errors.New("the tape is damaged")
	// ErrNoSpace means that the end of the tape is reached. Files that were closed
	// before are not affected. No more files fit, even after Remove.
	ErrNoSpace = errors.New("no space left on the tape")

	ErrReadOnly    = errors.New("the volume is mounted read-only")
	ErrUnmounted   = errors.New("the volume is not mounted any more")
	ErrInvalidPath = errors.New("invalid path on tape")
)

// programEnded is a type of its own so that its text does not say that the drive is gone.
type programEnded struct{}

func (programEnded) Error() string { return "LTFS ended before it was done" }
func (programEnded) Unwrap() error { return ErrDriveGone }

// inUse is a type of its own so that its text says who has the drive.
type inUse struct{}

func (inUse) Error() string { return "another program uses the tape drive" }
func (inUse) Unwrap() error { return ErrBusy }

// IsFinal reports whether an error of reading concerns the whole volume. After any other
// one, such as ErrMedia, other files may still be readable.
func IsFinal(err error) bool {
	for _, final := range []error{ErrDriveGone, ErrNoTape, ErrUnmounted, ErrBusy} {
		if errors.Is(err, final) {
			return true
		}
	}
	return false
}
