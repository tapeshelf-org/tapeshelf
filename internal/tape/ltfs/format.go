package ltfs

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Existing says what is on the tape that Format gets.
type Existing int

const (
	// The zero value is invalid, so that nobody formats a tape by omission.
	_ Existing = iota
	// Blank promises that the caller has read the tape and found it blank. LTFS
	// checks only for an LTFS volume, and Format returns tape.ErrNotBlank for one.
	// It overwrites anything else.
	Blank
	// EraseEverything formats any tape, also one with an LTFS volume. Everything on
	// the tape is lost.
	EraseEverything
)

// FormatOptions says what the new volume is called.
type FormatOptions struct {
	// Name is the name of the volume. It may be empty.
	Name string
	// Serial is the first six characters of the barcode.
	Serial   string
	Existing Existing
}

var serial = regexp.MustCompile(`^[A-Z0-9]{6}$`)

// Format makes an empty LTFS volume and returns its UUID. All of the tape is
// used.
//
// An early interruption leaves the tape as it was. After a later one, or after an
// error, the old content is gone and there may be no volume, or an incomplete
// one, so the tape needs another Format with EraseEverything. Format returns the
// UUID and no error if the interruption came too late.
func (d *Device) Format(ctx context.Context, opts FormatOptions) (uuid string, err error) {
	if opts.Existing != Blank && opts.Existing != EraseEverything {
		return "", errors.New("format: the options do not say what is on the tape")
	}
	if !serial.MatchString(opts.Serial) {
		return "", fmt.Errorf("format: invalid tape serial %q", opts.Serial)
	}
	if !printable(opts.Name) {
		return "", fmt.Errorf("format: invalid volume name %q", opts.Name)
	}
	args := append(d.backendArgs(),
		"--device="+d.name,
		"--tape-serial="+opts.Serial,
		"--volume-name="+opts.Name)
	if opts.Existing == EraseEverything {
		args = append(args, "--force")
	}
	// 15010I comes before the tape is divided into partitions.
	p, err := d.run(ctx, "15010I", "mkltfs", args...)
	if err != nil {
		return "", err
	}
	messages := p.all()
	if p.status() == 0 && has(messages, "15024I") {
		for _, m := range messages {
			if m.ID == "15013I" {
				uuid = uuidPattern.FindString(m.Text)
			}
		}
		if uuid != "" {
			return uuid, nil
		}
	}
	if ctx.Err() != nil {
		return "", p.interrupted(ctx)
	}
	return "", p.failure(nil)
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

// run runs a program to its end, or until it has reacted to the end of ctx.
func (d *Device) run(ctx context.Context, touchesTape, program string, args ...string) (*process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lock, err := d.lock()
	if err != nil {
		return nil, err
	}
	p, err := d.start(lock, touchesTape, program, args...)
	if err != nil {
		return nil, err
	}
	p.finish(ctx)
	return p, nil
}

// field returns what stands after the colon in the message with this number, as
// in "LTFS16024I Volser (bar code) : T00001.".
func field(messages []Message, id string) string {
	for _, m := range messages {
		if m.ID == id {
			_, value, _ := strings.Cut(m.Text, ": ")
			return strings.TrimSuffix(strings.TrimSpace(value), ".")
		}
	}
	return ""
}
