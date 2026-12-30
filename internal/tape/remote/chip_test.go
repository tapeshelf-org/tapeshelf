package remote

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// The chip of a cartridge, the start of the computer and the speed of its disk come over the
// connection too.
func TestWhatADriveTellsBesideItsTapes(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(d tape.Drive) tape.Drive { return measured{d} })
		r.connect(newLine().way)
		r.ready()
		d := r.drive()
		r.ok(tape.WriteChip(t.Context(), d, r.cartridge(), "T001 PS5 Vol. 1"))
		status, err := r.real.Status(t.Context())
		r.ok(err)
		if status.Tape.Label != "T001 PS5 Vol. 1" {
			t.Errorf("the chip has %q", status.Tape.Label)
		}
		r.is(tape.WriteChip(t.Context(), d, "another", "x"), tape.ErrWrongTape)
		if got := tape.BootOf(d, "here"); got != "the computer with the drive, one" {
			t.Errorf("BootOf = %q", got)
		}
		if o := r.conn.Offers()[0]; o.Disk == nil || *o.Disk != (DiskSpeed{Alone: 300e6, Both: 120e6}) {
			t.Errorf("the disk is %+v", o.Disk)
		}
		// The main program measures how fast files go to the Agent.
		v := r.mount()
		r.ok(put(t.Context(), v, "a", bytesOf("a", 300_000)))
		r.ok(v.Unmount())
		if sent, _ := r.conn.Sent(); sent != 300_000 {
			t.Errorf("%d bytes were sent", sent)
		}
	})
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(d tape.Drive) tape.Drive { return withoutChip{d} })
		r.connect(newLine().way)
		r.ready()
		if err := tape.WriteChip(t.Context(), r.drive(), r.cartridge(), "x"); !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("WriteChip = %v", err)
		}
		if o := r.conn.Offers()[0]; o.Disk != nil {
			t.Errorf("the disk is %+v", o.Disk)
		}
	})
}

// The main program asks for the temperature while a volume is mounted, and an Agent that is too old
// to know it does not name it.
func TestTemperatureOverTheConnection(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
		r.connect(newLine().way)
		r.ready()
		v := r.mount()
		d := r.drive()
		status, err := d.Status(t.Context())
		r.ok(err)
		if status.Temperature != nil {
			t.Errorf("a drive that says none: %+v", status.Temperature)
		}
		r.real.Warm(52)
		r.real.RaiseAlert(tape.AlertTemperature)
		status, err = d.Status(t.Context())
		r.ok(err)
		if got := status.Temperature; got == nil || got.Celsius != 52 || got.Limit != nil || !got.ReadAt.Equal(time.Now()) || !slices.Contains(status.Alerts, tape.AlertTemperature) {
			t.Errorf("temperature = %+v, alerts = %v", got, status.Alerts)
		}
		r.ok(v.Unmount())
	})
	var old tape.Status
	if err := decode([]byte(`{"State":2,"Alerts":null,"AlertsKnown":true}`), &old); err != nil || old.Temperature != nil {
		t.Errorf("the answer of an old Agent: %+v, %v", old, err)
	}
}

// measured is a drive with a spool whose disk was measured.
type measured struct{ tape.Drive }

func (d measured) WriteChip(ctx context.Context, cartridge, text string) error {
	return tape.WriteChip(ctx, d.Drive, cartridge, text)
}

func (measured) Speeds() (alone, both int64) { return 300e6, 120e6 }

// withoutChip hides WriteChip.
type withoutChip struct{ tape.Drive }
