package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/tapetest"
)

// A caller cannot tell that the drive is in another computer, with a spool and without one, and also
// behind a reverse proxy.
func TestConformance(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		way   way
		spool int64
	}{
		{"without a spool", direct, 0},
		{"with a spool", direct, 3e6},
		{"with a small spool", direct, 20e3},
		{"through a proxy", proxied, 0},
		{"through a proxy with a spool", proxied, 3e6},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tapetest.Run(t, func(t *testing.T) tapetest.Bench {
				var around func(tape.Drive) tape.Drive
				if tt.spool > 0 {
					around = withSpool(t, tt.spool)
				}
				r := newRig(t, quick, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 0, around)
				r.connect(tt.way)
				d := &lastVolume{Drive: r.drive()}
				return tapetest.Bench{
					Drive: d,
					CutPower: func(*testing.T) {
						r.real.PowerOff()
						r.real.PowerOn()
						// The other side hears of it soon after, as of everything that happens by itself.
						r.eventually("the volume is lost", func() bool {
							_, err := d.volume.Usage()
							return errors.Is(err, tape.ErrDriveGone)
						})
					},
					FillTape: true,
				}
			})
		})
	}
}

// lastVolume remembers what was mounted.
type lastVolume struct {
	tape.Drive
	volume tape.Volume
}

func (d *lastVolume) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	v, err := d.Drive.Mount(ctx, mode)
	if err == nil {
		d.volume = v
	}
	return v, err
}
