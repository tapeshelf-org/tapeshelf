package tape

import "errors"

var (
	// ErrDriveGone means that the drive does not answer: it is switched off,
	// disconnected or broken.
	ErrDriveGone = errors.New("the tape drive is gone")
	// ErrNoTape means that no tape is loaded, or that the tape of a mounted volume
	// left the drive.
	ErrNoTape = errors.New("no tape in the drive")
	// ErrBusy means that something else uses the drive or the volume.
	ErrBusy = errors.New("the tape drive is busy")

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

	// ErrMedia means that a part of the tape cannot be written or read.
	ErrMedia = errors.New("the tape is damaged")
	// ErrNoSpace means that the end of the tape is reached. Files that were closed
	// before are not affected. No more files fit, even after Remove.
	ErrNoSpace = errors.New("no space left on the tape")

	ErrReadOnly    = errors.New("the volume is mounted read-only")
	ErrUnmounted   = errors.New("the volume is not mounted any more")
	ErrInvalidPath = errors.New("invalid path on tape")
)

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
