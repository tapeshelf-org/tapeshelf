package tape

import (
	"context"
	"errors"
)

// ChipWriter is a Drive that can write into the chip of a cartridge without a volume.
type ChipWriter interface {
	Drive

	// WriteChip changes the Label of the tape in the drive, cut by FitLabel, and nothing on the tape
	// itself. cartridge must be its Cartridge, as for Erase. It also tries that with a tape that is
	// write-protected or that the drive can only read, and then the cartridge or the drive may
	// refuse it. In contrast to Volume.SetLabel, it returns an error if the text is not there.
	// It fails with ErrNoEnd for a tape whose End is EndMissing.
	WriteChip(ctx context.Context, cartridge, text string) error
}

// WriteChip calls the method of ChipWriter. The error is errors.ErrUnsupported for a drive without it.
func WriteChip(ctx context.Context, d Drive, cartridge, text string) error {
	if c, ok := d.(ChipWriter); ok {
		return c.WriteChip(ctx, cartridge, text)
	}
	return errors.ErrUnsupported
}

// Booted is a Drive in another computer, which can be switched off while this one runs on.
type Booted interface {
	Drive

	// Boot is another text after each start of that computer, or "" if that is not known.
	Boot() string
}

// BootOf returns the Boot of d, or local for a drive in this computer: a text that stands for the
// time since the computer with the drive was switched on. A power cut changes it, a new start of a
// program does not.
func BootOf(d Drive, local string) string {
	if b, ok := d.(Booted); ok {
		if boot := b.Boot(); boot != "" {
			return boot
		}
	}
	return local
}
