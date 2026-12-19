package fake

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/tapetest"
)

func TestConformance(t *testing.T) {
	tapetest.Run(t, func(t *testing.T) tapetest.Bench {
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		d, err := s.AddDrive(DriveOptions{Serial: "HU1", Generation: 5, Speed: Instant})
		if err != nil {
			t.Fatal(err)
		}
		blank, err := s.AddTape(TapeOptions{Generation: 5})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Insert(blank); err != nil {
			t.Fatal(err)
		}
		return tapetest.Bench{
			Drive: d,
			CutPower: func(*testing.T) {
				d.PowerOff()
				d.PowerOn()
			},
			FillTape: true,
		}
	})
}

var _ tape.Volume = (*volume)(nil)
