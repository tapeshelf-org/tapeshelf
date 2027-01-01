package worktape

import (
	"context"
	"errors"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
)

// LeftFormatted says whether a job has formatted the tape in the drive and could not store that.
// Its number and its cartridge are in Own before the format.
func (o *Own) LeftFormatted(in *tape.Tape) bool {
	return in != nil && o.Cartridge != "" && in.Cartridge == o.Cartridge && in.Content == tape.ContentVolume && in.Volume.Barcode == o.Barcode
}

// Eject ejects a tape that the job must not format after all, and asks for another one. becomes
// is the number that the next blank tape gets, or "".
func (j *Job) Eject(why string, in *tape.Tape, becomes string) (job.Outcome, error) {
	return blanktape.Useless(j.Run, why, in, j.Number(in), becomes), j.Run.Drive().Eject()
}

// Format formats the blank tape that blank has found for the job. begun is the number that the
// tape has got, which must be stored by now: so no other tape ever gets it. done is false if the
// job has to wait for another tape.
func (j *Job) Format(ctx context.Context, blank *blanktape.Finder, in *tape.Tape, begun library.Tape, becomes string) (out job.Outcome, done bool, err error) {
	j.Run.Detail("Formatting the blank tape as " + begun.ID + ".")
	if err := j.Run.Log("Formatting the blank tape with the cartridge number %s as %s.", in.Cartridge, begun.ID); err != nil {
		return out, false, err
	}
	// Storing that took a moment, and somebody could have pressed the button of the drive.
	// So this is the check that counts. Format makes one more.
	again, out, err := blank.Find(ctx, j.Run, becomes)
	if again == nil {
		return out, false, err
	}
	if again.Cartridge != in.Cartridge {
		return blanktape.Wait(j.Run, "The tape was changed at this moment.", nil, becomes), false, nil
	}
	// This also writes the name into the chip of the cartridge.
	err = j.Run.Drive().Format(ctx, tape.FormatOptions{Name: begun.Name, Barcode: begun.Barcode})
	if errors.Is(err, tape.ErrNotBlank) || errors.Is(err, tape.ErrWriteProtected) {
		out, err := j.Eject("The drive has found data on the tape, or it is write-protected.", in, becomes)
		return out, false, err
	}
	return out, err == nil, err
}

// Formatted mounts the tape that the job has formatted, and makes sure that it is that one and
// has nothing on it. Unmount it. The error is a tape.ErrNoEnd if the tape has lost its end of data since.
func (j *Job) Formatted(ctx context.Context) (v tape.Volume, usage tape.Usage, err error) {
	drive := j.Run.Drive()
	in, err := tape.Inside(ctx, drive)
	if err != nil {
		return nil, usage, err
	}
	if in == nil || in.Cartridge != j.Own.Cartridge {
		return nil, usage, tape.ErrWrongTape
	}
	if in.End == tape.EndMissing {
		return nil, usage, tape.ErrNoEnd // the power was gone while the last call had it mounted
	}
	if v, err = drive.Mount(ctx, tape.ReadWrite); err != nil {
		return nil, usage, err
	}
	var files []tape.File
	if info := v.Info(); info.UUID == "" || info.Barcode != j.Own.Barcode {
		err = tape.ErrWrongTape
	} else if files, err = v.List(ctx); err == nil && len(files) > 0 {
		// The last call has formatted a tape with this number, but this is not that tape
		// any more. It is not in the registry, so nobody misses it there.
		err = failure("The tape has the number %s, but also files that this job has not written. tapeshelf has left it as it is.", j.Own.Tape)
	} else if err == nil {
		usage, err = v.Usage()
	}
	if err != nil {
		return nil, usage, errors.Join(err, v.Unmount())
	}
	return v, usage, nil
}

// OfTape says whether an error is one of the drive or of the tape.
func OfTape(err error) bool {
	for _, known := range []error{
		tape.ErrDriveGone, tape.ErrNoTape, tape.ErrBusy, tape.ErrWrongTape, tape.ErrMedia, tape.ErrNoSpace, tape.ErrReadOnly,
		tape.ErrUnmounted, tape.ErrWriteProtected, tape.ErrNoEnd,
	} {
		if errors.Is(err, known) {
			return true
		}
	}
	return false
}
